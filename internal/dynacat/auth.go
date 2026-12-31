package dynacat

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	mathrand "math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const AUTH_SESSION_COOKIE_NAME = "session_token"
const AUTH_RATE_LIMIT_WINDOW = 5 * time.Minute
const AUTH_RATE_LIMIT_MAX_ATTEMPTS = 5

const AUTH_TOKEN_SECRET_LENGTH = 32
const AUTH_USERNAME_HASH_LENGTH = 32
const AUTH_SECRET_KEY_LENGTH = AUTH_TOKEN_SECRET_LENGTH + AUTH_USERNAME_HASH_LENGTH
const AUTH_TIMESTAMP_LENGTH = 8
const AUTH_TOKEN_NONCE_LENGTH = 16
const AUTH_TOKEN_DATA_LENGTH = AUTH_USERNAME_HASH_LENGTH + AUTH_TIMESTAMP_LENGTH + AUTH_TOKEN_NONCE_LENGTH

const AUTH_TOKEN_VALID_PERIOD = 14 * 24 * time.Hour
const AUTH_TOKEN_REGEN_BEFORE = 7 * 24 * time.Hour

var loginPageTemplate = mustParseTemplate("login.html", "document.html", "footer.html")

type authenticatedUser struct {
	Username string
	Groups   []string
	IsOIDC   bool
}

type doWhenUnauthorized int

const (
	redirectToLogin doWhenUnauthorized = iota
	showUnauthorizedJSON
)

type failedAuthAttempt struct {
	attempts int
	first    time.Time
}

func generateSessionToken(usernameHash []byte, secret []byte, now time.Time) (string, error) {
	if len(secret) != AUTH_SECRET_KEY_LENGTH {
		return "", fmt.Errorf("secret key length is not %d bytes", AUTH_SECRET_KEY_LENGTH)
	}

	if len(usernameHash) != AUTH_USERNAME_HASH_LENGTH {
		return "", fmt.Errorf("username hash length is not %d bytes", AUTH_USERNAME_HASH_LENGTH)
	}

	data := make([]byte, AUTH_TOKEN_DATA_LENGTH)
	copy(data, usernameHash)
	expires := now.Add(AUTH_TOKEN_VALID_PERIOD).Unix()
	binary.LittleEndian.PutUint64(data[AUTH_USERNAME_HASH_LENGTH:], uint64(expires))
	// The nonce keeps a login in the same second as a logout from reissuing the revoked token.
	if _, err := rand.Read(data[AUTH_USERNAME_HASH_LENGTH+AUTH_TIMESTAMP_LENGTH:]); err != nil {
		return "", err
	}

	h := hmac.New(sha256.New, secret[0:AUTH_TOKEN_SECRET_LENGTH])
	h.Write(data)

	signature := h.Sum(nil)
	encodedToken := base64.StdEncoding.EncodeToString(append(data, signature...))

	return encodedToken, nil
}

// Mixing in the credential invalidates old tokens whenever the password changes.
func computeUsernameHash(username string, credential string, secret []byte) ([]byte, error) {
	if len(secret) != AUTH_SECRET_KEY_LENGTH {
		return nil, fmt.Errorf("secret key length is not %d bytes", AUTH_SECRET_KEY_LENGTH)
	}

	h := hmac.New(sha256.New, secret[AUTH_TOKEN_SECRET_LENGTH:])
	h.Write([]byte(username))
	h.Write([]byte{0})
	h.Write([]byte(credential))

	return h.Sum(nil), nil
}

func verifySessionToken(token string, secretBytes []byte, now time.Time) ([]byte, bool, error) {
	// Strict rejects non-zero padding bits, so a revoked token can't be re-encoded into a string the denylist doesn't know.
	tokenBytes, err := base64.StdEncoding.Strict().DecodeString(token)
	if err != nil {
		return nil, false, err
	}

	if len(tokenBytes) != AUTH_TOKEN_DATA_LENGTH+32 {
		return nil, false, fmt.Errorf("token length is invalid")
	}

	if len(secretBytes) != AUTH_SECRET_KEY_LENGTH {
		return nil, false, fmt.Errorf("secret key length is not %d bytes", AUTH_SECRET_KEY_LENGTH)
	}

	usernameHashBytes := tokenBytes[0:AUTH_USERNAME_HASH_LENGTH]
	timestampBytes := tokenBytes[AUTH_USERNAME_HASH_LENGTH : AUTH_USERNAME_HASH_LENGTH+AUTH_TIMESTAMP_LENGTH]
	providedSignatureBytes := tokenBytes[AUTH_TOKEN_DATA_LENGTH:]

	h := hmac.New(sha256.New, secretBytes[0:32])
	h.Write(tokenBytes[0:AUTH_TOKEN_DATA_LENGTH])
	expectedSignatureBytes := h.Sum(nil)

	if !hmac.Equal(expectedSignatureBytes, providedSignatureBytes) {
		return nil, false, fmt.Errorf("signature does not match")
	}

	expiresTimestamp := int64(binary.LittleEndian.Uint64(timestampBytes))
	if now.Unix() > expiresTimestamp {
		return nil, false, fmt.Errorf("token has expired")
	}

	return usernameHashBytes,
		time.Unix(expiresTimestamp, 0).Add(-AUTH_TOKEN_REGEN_BEFORE).Before(now),
		nil
}

func makeAuthSecretKey(length int) (string, error) {
	key := make([]byte, length)
	_, err := rand.Read(key)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(key), nil
}

func (a *application) handleAuthenticationAttempt(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Content-Type") != "application/json" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	waitOnFailure := 1*time.Second - time.Duration(mathrand.IntN(500))*time.Millisecond

	ip := a.addressOfRequest(r)

	if exceededRateLimit, retryAfter := a.checkAuthRateLimit(ip); exceededRateLimit {
		time.Sleep(waitOnFailure)
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	var creds struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}

	err = json.Unmarshal(body, &creds)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	logAuthFailure := func() {
		slog.Warn("Failed login attempt", "username", strconv.Quote(creds.Username), "ip", ip)
	}

	if len(creds.Username) == 0 || len(creds.Password) == 0 {
		time.Sleep(waitOnFailure)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	if len(creds.Username) > 50 || len(creds.Password) > 100 {
		logAuthFailure()
		time.Sleep(waitOnFailure)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	u := a.userWithPassword(creds.Username, creds.Password)
	if u == nil {
		logAuthFailure()
		time.Sleep(waitOnFailure)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	token, err := generateSessionToken(u.usernameHash, a.authSecretKey, time.Now())
	if err != nil {
		slog.Error("Could not compute session token during login attempt", "error", err)
		time.Sleep(waitOnFailure)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	a.setAuthSessionCookie(w, r, token, time.Now().Add(AUTH_TOKEN_VALID_PERIOD))

	a.clearAuthRateLimit(ip)

	redirect := a.takeLoginRedirect(w, r)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"redirect": redirect})
}

// Counts a login attempt for the IP and reports whether it has run out of allowance.
// Also prunes attempts that have aged out of the window.
func (a *application) checkAuthRateLimit(ip string) (bool, int) {
	a.authAttemptsMu.Lock()
	defer a.authAttemptsMu.Unlock()

	attempt, exists := a.failedAuthAttempts[ip]
	if !exists {
		a.failedAuthAttempts[ip] = &failedAuthAttempt{attempts: 1, first: time.Now()}
		return false, 0
	}

	elapsed := time.Since(attempt.first)
	if elapsed < AUTH_RATE_LIMIT_WINDOW && attempt.attempts >= AUTH_RATE_LIMIT_MAX_ATTEMPTS {
		return true, max(1, int(AUTH_RATE_LIMIT_WINDOW.Seconds()-elapsed.Seconds()))
	}

	attempt.attempts++

	for ipOfAttempt := range a.failedAuthAttempts {
		if time.Since(a.failedAuthAttempts[ipOfAttempt].first) > AUTH_RATE_LIMIT_WINDOW {
			delete(a.failedAuthAttempts, ipOfAttempt)
		}
	}

	return false, 0
}

// Drops the IP's counter after a successful login so valid callers are never throttled.
func (a *application) clearAuthRateLimit(ip string) {
	a.authAttemptsMu.Lock()
	delete(a.failedAuthAttempts, ip)
	a.authAttemptsMu.Unlock()
}

// Verifies a username/password pair against the configured users. Password users have no
// groups, those only ever come from OIDC claims.
func (a *application) verifyUserPassword(username, password string) *authenticatedUser {
	if !a.PasswordEnabled || username == "" || password == "" {
		return nil
	}

	if len(username) > 50 || len(password) > 100 {
		return nil
	}

	if a.userWithPassword(username, password) == nil {
		return nil
	}

	return &authenticatedUser{Username: username}
}

// Unknown usernames still run bcrypt against a dummy hash so they take as long to reject as a wrong password.
func (a *application) userWithPassword(username, password string) *user {
	u, exists := a.Config.Auth.Users[username]
	hash := a.Config.Auth.dummyPasswordHash
	if exists {
		hash = u.PasswordHash
	}

	if bcrypt.CompareHashAndPassword(hash, []byte(password)) != nil || !exists {
		return nil
	}

	return u
}

// Logged-out password session tokens mapped to when they would expire anyway, shared across config reloads but not restarts.
var revokedSessionTokens sync.Map
var revokedSessionTokensPruned atomic.Int64

func revokeSessionToken(token string) {
	now := time.Now()
	// The swap lets a single logout per minute do the pruning.
	if last := revokedSessionTokensPruned.Load(); now.Unix()-last >= 60 && revokedSessionTokensPruned.CompareAndSwap(last, now.Unix()) {
		revokedSessionTokens.Range(func(k, expires any) bool {
			if now.After(expires.(time.Time)) {
				revokedSessionTokens.Delete(k)
			}
			return true
		})
	}
	revokedSessionTokens.Store(token, now.Add(AUTH_TOKEN_VALID_PERIOD))
}

func sessionTokenRevoked(token string) bool {
	_, revoked := revokedSessionTokens.Load(token)
	return revoked
}

func (a *application) getAuthenticatedUser(w http.ResponseWriter, r *http.Request) *authenticatedUser {
	if a.PasswordEnabled && len(a.Config.Auth.Users) > 0 {
		token, err := r.Cookie(AUTH_SESSION_COOKIE_NAME)
		if err == nil && token.Value != "" && !sessionTokenRevoked(token.Value) {
			usernameHash, shouldRegenerate, err := verifySessionToken(token.Value, a.authSecretKey, time.Now())
			if err == nil {
				username, exists := a.usernameHashToUsername[string(usernameHash)]
				if exists {
					if u, exists := a.Config.Auth.Users[username]; exists {
						if shouldRegenerate {
							newToken, err := generateSessionToken(u.usernameHash, a.authSecretKey, time.Now())
							if err != nil {
								slog.Error("Could not compute session token during regeneration", "error", err)
							} else {
								a.setAuthSessionCookie(w, r, newToken, time.Now().Add(AUTH_TOKEN_VALID_PERIOD))
							}
						}
						return &authenticatedUser{Username: username, IsOIDC: false}
					}
				}
			}
		}
	}

	if a.OIDCEnabled && a.oidcSessions != nil {
		sessionCookie, err := r.Cookie(OIDC_SESSION_COOKIE_NAME)
		if err == nil && sessionCookie.Value != "" {
			sess, ok := a.oidcSessions.get(sessionCookie.Value)
			if ok {
				if time.Since(sess.CreatedAt) < OIDC_SESSION_VALID_PERIOD && !a.oidcUsernameTaken(sess.Username) &&
					oidcUserAllowed(a.Config.Auth.OIDC, sess.Username, sess.Groups) {
					return &authenticatedUser{
						Username: sess.Username,
						Groups:   sess.Groups,
						IsOIDC:   true,
					}
				}
				a.oidcSessions.delete(sessionCookie.Value)
			}
		}
	}

	return nil
}

func (a *application) isAuthorized(w http.ResponseWriter, r *http.Request) bool {
	if !a.RequiresAuth {
		return true
	}
	return a.getAuthenticatedUser(w, r) != nil
}

func (a *application) isUserAllowedOnPage(user *authenticatedUser, p *page) bool {
	if len(p.AllowedUsers) == 0 && len(p.AllowedGroups) == 0 {
		return true
	}

	for _, u := range p.AllowedUsers {
		if u == user.Username {
			return true
		}
	}

	for _, g := range p.AllowedGroups {
		for _, ug := range user.Groups {
			if g == ug {
				return true
			}
		}
	}

	return false
}

func (a *application) canUserAccessPage(user *authenticatedUser, p *page) bool {
	pageHasRestrictions := len(p.AllowedUsers) > 0 || len(p.AllowedGroups) > 0

	if !pageHasRestrictions {
		if !a.RequiresAuth {
			return true
		}

		return user != nil
	}

	if user == nil {
		return false
	}

	return a.isUserAllowedOnPage(user, p)
}

func (a *application) handleAccessControl(w http.ResponseWriter, r *http.Request, p *page, fallback doWhenUnauthorized) bool {
	user := a.getAuthenticatedUser(w, r)

	if a.canUserAccessPage(user, p) {
		return false
	}

	if user != nil {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte("Forbidden"))
		return true
	}

	switch fallback {
	case redirectToLogin:
		a.redirectToLoginPage(w, r)
	case showUnauthorizedJSON:
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error": "Unauthorized"}`))
	}

	return true
}

func (a *application) handleUnauthorizedResponse(w http.ResponseWriter, r *http.Request, fallback doWhenUnauthorized) bool {
	if a.isAuthorized(w, r) {
		return false
	}

	switch fallback {
	case redirectToLogin:
		http.Redirect(w, r, a.Config.Server.BaseURL+"/login", http.StatusSeeOther)
	case showUnauthorizedJSON:
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error": "Unauthorized"}`))
	}

	return true
}

const AUTH_REDIRECT_COOKIE_NAME = "dynacat_redirect"

func isSafeLocalPath(target string) bool {
	return strings.HasPrefix(target, "/") &&
		!strings.HasPrefix(target, "//") &&
		!strings.HasPrefix(target, "/\\")
}

// Secure follows the request scheme because browsers drop Secure cookies set over plain HTTP.
func (a *application) setCookie(w http.ResponseWriter, r *http.Request, cookie *http.Cookie) {
	cookie.Secure = a.isRequestHTTPS(r)
	cookie.HttpOnly = true
	cookie.Path = a.Config.Server.BaseURL + "/"
	http.SetCookie(w, cookie)
}

func (a *application) clearCookie(w http.ResponseWriter, r *http.Request, name string) {
	a.setCookie(w, r, &http.Cookie{
		Name:     name,
		Value:    "",
		Expires:  time.Now().Add(-1 * time.Hour),
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *application) redirectToLoginPage(w http.ResponseWriter, r *http.Request) {
	if target := r.URL.RequestURI(); isSafeLocalPath(target) {
		a.setCookie(w, r, &http.Cookie{
			Name:     AUTH_REDIRECT_COOKIE_NAME,
			Value:    target,
			Expires:  time.Now().Add(OIDC_STATE_VALID_PERIOD),
			SameSite: http.SameSiteLaxMode,
		})
	}
	http.Redirect(w, r, a.Config.Server.BaseURL+"/login", http.StatusSeeOther)
}

func (a *application) takeLoginRedirect(w http.ResponseWriter, r *http.Request) string {
	target := a.Config.Server.BaseURL + "/"
	if c, err := r.Cookie(AUTH_REDIRECT_COOKIE_NAME); err == nil && isSafeLocalPath(c.Value) {
		target = c.Value
	}
	a.clearCookie(w, r, AUTH_REDIRECT_COOKIE_NAME)
	return target
}

func (a *application) AnyAuthEnabled() bool {
	return a.OIDCEnabled || a.PasswordEnabled
}

func (a *application) handleLogoutRequest(w http.ResponseWriter, r *http.Request) {
	// Only validly signed tokens are stored, so junk cookies can't grow the denylist.
	if token, err := r.Cookie(AUTH_SESSION_COOKIE_NAME); err == nil && token.Value != "" {
		if _, _, err := verifySessionToken(token.Value, a.authSecretKey, time.Now()); err == nil {
			revokeSessionToken(token.Value)
		}
	}
	a.setAuthSessionCookie(w, r, "", time.Now().Add(-1*time.Hour))

	var session *oidcSession

	if a.OIDCEnabled && a.oidcSessions != nil {
		sessionCookie, err := r.Cookie(OIDC_SESSION_COOKIE_NAME)
		if err == nil && sessionCookie.Value != "" {
			session, _ = a.oidcSessions.get(sessionCookie.Value)
			a.oidcSessions.delete(sessionCookie.Value)
		}
	}

	a.clearCookie(w, r, OIDC_SESSION_COOKIE_NAME)

	if !a.Config.Auth.AutoRedirectOIDC || !a.OIDCEnabled {
		http.Redirect(w, r, a.Config.Server.BaseURL+"/login", http.StatusSeeOther)
		return
	}

	loggedOutURL := a.Config.Server.BaseURL + "/login?logged-out=1"
	http.Redirect(w, r, orDefault(a.oidcProviderLogoutURL(session, loggedOutURL), loggedOutURL), http.StatusSeeOther)
}

// Ends the session at the provider too, otherwise auto-redirect-oidc would sign the user straight back in.
func (a *application) oidcProviderLogoutURL(session *oidcSession, loggedOutPath string) string {
	var discovery struct {
		EndSessionEndpoint string `json:"end_session_endpoint"`
	}

	if err := a.oidcProvider.Claims(&discovery); err != nil || discovery.EndSessionEndpoint == "" {
		slog.Warn("OIDC provider does not advertise end_session_endpoint, skipping provider logout", "error", err)
		return ""
	}

	endSessionURL, err := url.Parse(discovery.EndSessionEndpoint)
	if err != nil {
		slog.Warn("OIDC end_session_endpoint is not a valid URL, skipping provider logout", "error", err)
		return ""
	}

	redirectURL, err := url.Parse(a.Config.Auth.OIDC.RedirectURL)
	if err != nil {
		slog.Warn("OIDC redirect-url is not a valid URL, skipping provider logout", "error", err)
		return ""
	}

	query := endSessionURL.Query()
	query.Set("client_id", a.Config.Auth.OIDC.ClientID)
	query.Set("post_logout_redirect_uri", redirectURL.Scheme+"://"+redirectURL.Host+loggedOutPath)

	// The session is gone after a restart, so the hint is optional and logout still reaches the provider.
	if session != nil && session.Token != nil {
		if idToken, ok := session.Token.Extra("id_token").(string); ok && idToken != "" {
			query.Set("id_token_hint", idToken)
		}
	}

	endSessionURL.RawQuery = query.Encode()
	return endSessionURL.String()
}

func (a *application) setAuthSessionCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	a.setCookie(w, r, &http.Cookie{
		Name:     AUTH_SESSION_COOKIE_NAME,
		Value:    token,
		Expires:  expires,
		SameSite: http.SameSiteStrictMode,
	})
}

func (a *application) handleLoginPageRequest(w http.ResponseWriter, r *http.Request) {
	if a.getAuthenticatedUser(w, r) != nil {
		http.Redirect(w, r, a.Config.Server.BaseURL+"/", http.StatusSeeOther)
		return
	}

	oidcError := r.URL.Query().Get("error")

	// Show the page on OIDC errors so a failing provider can't cause a redirect loop.
	if a.Config.Auth.AutoRedirectOIDC && a.OIDCEnabled && oidcError == "" && !r.URL.Query().Has("logged-out") {
		http.Redirect(w, r, a.Config.Server.BaseURL+"/api/oidc/login", http.StatusSeeOther)
		return
	}

	data := &templateData{
		App:       a,
		OIDCError: oidcError,
	}
	a.populateTemplateRequestData(&data.Request, r)

	var responseBytes bytes.Buffer
	err := loginPageTemplate.Execute(&responseBytes, data)
	if err != nil {
		slog.Error("Rendering login page failed", "error", err)
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("internal server error"))
		return
	}

	w.Write(responseBytes.Bytes())
}
