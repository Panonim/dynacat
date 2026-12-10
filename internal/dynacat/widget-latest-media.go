package dynacat

import (
	"context"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

var latestMediaWidgetTemplate = mustParseTemplate("latest-media.html", "widget-base.html")

type latestMediaWidget struct {
	widgetBase  `yaml:",inline"`
	Frameless   bool                    `yaml:"frameless"`
	Hosts       []latestMediaHostConfig `yaml:"hosts"`
	ItemCount   int                     `yaml:"item-count"`
	Columns     int                     `yaml:"columns"`
	SmallColumn bool                    `yaml:"small-column"`
	ShowOverlay *bool                   `yaml:"show-overlay"`

	ShowOverlayEnabled bool `yaml:"-"`
	EffectiveColumns   int  `yaml:"-"`

	mu                sync.RWMutex
	Items             []latestMediaItem
	hostAllowInsecure map[string]bool `yaml:"-"`
}

type latestMediaHostConfig struct {
	URL           string   `yaml:"url"`
	PublicURL     string   `yaml:"public-url"`
	Token         string   `yaml:"token"`
	AllowInsecure bool     `yaml:"allow-insecure"`
	Libraries     []string `yaml:"libraries"`
	ServerType    string   `yaml:"-"`
	BaseURL       string   `yaml:"-"`
	PublicBaseURL string   `yaml:"-"`
}

type latestMediaItem struct {
	ServerType   string
	ServerURL    string
	ID           string
	DOMID        string
	Title        string
	Year         int
	MediaType    string
	SeriesTitle  string
	AddedAt      time.Time
	Duration     int64
	CoverURL     string
	ThumbnailURL string
	LinkURL      string
	TimeAgo      string
	DurationStr  string
}

func (widget *latestMediaWidget) initialize() error {
	widget.withTitle("Latest Media")

	if widget.UpdateInterval == nil {
		interval := updateIntervalField(30 * time.Minute)
		widget.UpdateInterval = &interval
	}

	widget.withCacheDuration(time.Duration(*widget.UpdateInterval))

	if widget.ItemCount <= 0 {
		widget.ItemCount = 12
	}
	if widget.Columns <= 0 {
		widget.Columns = 6
	}

	t := true
	if widget.ShowOverlay == nil {
		widget.ShowOverlay = &t
	}
	widget.ShowOverlayEnabled = *widget.ShowOverlay

	widget.EffectiveColumns = widget.Columns
	if widget.SmallColumn && widget.EffectiveColumns > 1 {
		widget.EffectiveColumns = widget.EffectiveColumns / 2
	}

	if len(widget.Hosts) == 0 {
		return fmt.Errorf("at least one host must be specified")
	}

	widget.hostAllowInsecure = make(map[string]bool)

	for i := range widget.Hosts {
		host := &widget.Hosts[i]
		if host.URL == "" {
			return fmt.Errorf("host URL is required")
		}
		if host.Token == "" {
			return fmt.Errorf("host token is required")
		}

		serverType, baseURL, err := parseHostURL(host.URL)
		if err != nil {
			return fmt.Errorf("invalid host URL %s: %w", host.URL, err)
		}

		host.ServerType = serverType
		host.BaseURL = baseURL
		if serverType != "plex" && serverType != "jellyfin" && serverType != "emby" {
			return fmt.Errorf("unsupported host type for latest-media: %s", serverType)
		}
		if host.PublicURL != "" {
			host.PublicBaseURL = strings.TrimRight(host.PublicURL, "/")
		} else {
			host.PublicBaseURL = baseURL
		}
		widget.hostAllowInsecure[baseURL] = host.AllowInsecure
	}

	return nil
}

func (widget *latestMediaWidget) update(ctx context.Context) {
	type fetchResult struct {
		host  *latestMediaHostConfig
		items []latestMediaItem
		err   error
	}

	results := make(chan fetchResult, len(widget.Hosts))
	var wg sync.WaitGroup

	for i := range widget.Hosts {
		host := &widget.Hosts[i]
		wg.Add(1)
		go func(h *latestMediaHostConfig) {
			defer wg.Done()
			items, err := widget.fetchLatestItems(ctx, h)
			results <- fetchResult{host: h, items: items, err: err}
		}(host)
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	var allItems []latestMediaItem
	successCount := 0
	errorCount := 0

	for result := range results {
		if result.err != nil {
			errorCount++
			slog.Error(
				"failed to fetch latest media from server",
				"type", result.host.ServerType,
				"url", result.host.BaseURL,
				"error", result.err,
			)
			continue
		}
		successCount++
		allItems = append(allItems, result.items...)
	}

	sort.Slice(allItems, func(i, j int) bool {
		return allItems[i].AddedAt.After(allItems[j].AddedAt)
	})

	allItems = groupLatestMediaSeries(allItems)
	if len(allItems) > widget.ItemCount {
		allItems = allItems[:widget.ItemCount]
	}

	now := time.Now()
	for i := range allItems {
		allItems[i].TimeAgo = formatTimeAgo(allItems[i].AddedAt, now)
		allItems[i].DOMID = hashString(allItems[i].ServerURL + "|" + allItems[i].ID)[:12]
		if allItems[i].Duration > 0 {
			allItems[i].DurationStr = formatDuration(allItems[i].Duration)
		}
	}

	// Resolve image URLs before publishing so renders never see raw upstream URLs carrying tokens.
	widget.cacheImageURLs(allItems)

	widget.mu.Lock()
	widget.Items = allItems
	widget.mu.Unlock()

	var err error
	if successCount == 0 {
		err = errNoContent
	} else if errorCount > 0 {
		err = errPartialContent
	}

	if !widget.canContinueUpdateAfterHandlingErr(err) {
		return
	}
}

func (widget *latestMediaWidget) fetchLatestItems(ctx context.Context, host *latestMediaHostConfig) ([]latestMediaItem, error) {
	switch host.ServerType {
	case "plex":
		return widget.fetchPlexLatest(ctx, host)
	case "jellyfin":
		return widget.fetchJellyfinLatest(ctx, host)
	case "emby":
		return widget.fetchEmbyLatest(ctx, host)
	default:
		return nil, fmt.Errorf("unknown server type: %s", host.ServerType)
	}
}

// --- Plex ---

type plexIdentityResponse struct {
	MediaContainer struct {
		MachineIdentifier string `json:"machineIdentifier"`
	} `json:"MediaContainer"`
}

type plexSectionsResponse struct {
	MediaContainer struct {
		Directory []struct {
			Key   string `json:"key"`
			Title string `json:"title"`
			Type  string `json:"type"`
		} `json:"Directory"`
	} `json:"MediaContainer"`
}

type plexRecentlyAddedResponse struct {
	MediaContainer struct {
		Metadata []struct {
			Title            string `json:"title"`
			GrandparentTitle string `json:"grandparentTitle"`
			Type             string `json:"type"`
			Year             int    `json:"year"`
			Duration         int64  `json:"duration"`
			AddedAt          int64  `json:"addedAt"`
			Thumb            string `json:"thumb"`
			Art              string `json:"art"`
			GrandparentThumb string `json:"grandparentThumb"`
			GrandparentArt   string `json:"grandparentArt"`
			GrandparentKey   string `json:"grandparentKey"`
			Key              string `json:"key"`
		} `json:"Metadata"`
	} `json:"MediaContainer"`
}

const plexMaxRecentPages = 10

func (widget *latestMediaWidget) fetchPlexLatest(ctx context.Context, host *latestMediaHostConfig) ([]latestMediaItem, error) {
	client := ternary(host.AllowInsecure, defaultInsecureHTTPClient, defaultHTTPClient)
	baseURL := strings.TrimRight(host.BaseURL, "/")

	var machineID string
	identityURL := fmt.Sprintf("%s/identity", baseURL)
	identityReq, err := http.NewRequestWithContext(ctx, "GET", identityURL, nil)
	if err == nil {
		identityReq.Header.Set("X-Plex-Token", host.Token)
		identityReq.Header.Set("Accept", "application/json")
		identityResp, err := decodeJsonFromRequest[plexIdentityResponse](client, identityReq)
		if err == nil {
			machineID = identityResp.MediaContainer.MachineIdentifier
		} else {
			slog.Warn("failed to fetch plex machine identifier", "error", err)
		}
	}

	sectionsURL := fmt.Sprintf("%s/library/sections", baseURL)
	req, err := http.NewRequestWithContext(ctx, "GET", sectionsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Plex-Token", host.Token)
	req.Header.Set("Accept", "application/json")

	sectionsResp, err := decodeJsonFromRequest[plexSectionsResponse](client, req)
	if err != nil {
		return nil, fmt.Errorf("fetching plex sections: %w", err)
	}

	var items []latestMediaItem

	for _, section := range sectionsResp.MediaContainer.Directory {
		if strings.EqualFold(section.Type, "artist") || strings.EqualFold(section.Type, "photo") {
			continue
		}

		if len(host.Libraries) > 0 && !containsString(host.Libraries, section.Title) {
			continue
		}

		// Pages until the section yields item-count distinct cards, since episodes of one series collapse into one.
		pageSize := widget.ItemCount * 4
		distinct := make(map[string]bool)
		for start := 0; len(distinct) < widget.ItemCount && start < pageSize*plexMaxRecentPages; start += pageSize {
			recentURL := fmt.Sprintf("%s/library/sections/%s/recentlyAdded?X-Plex-Container-Start=%d&X-Plex-Container-Size=%d",
				baseURL, section.Key, start, pageSize)

			req, err := http.NewRequestWithContext(ctx, "GET", recentURL, nil)
			if err != nil {
				break
			}
			req.Header.Set("X-Plex-Token", host.Token)
			req.Header.Set("Accept", "application/json")

			resp, err := decodeJsonFromRequest[plexRecentlyAddedResponse](client, req)
			if err != nil {
				slog.Warn("failed to fetch plex recently added", "section", section.Title, "error", err)
				break
			}

			for _, meta := range resp.MediaContainer.Metadata {
				if strings.EqualFold(meta.Type, "photo") || strings.EqualFold(meta.Type, "photoalbum") {
					continue
				}

				item := latestMediaItem{
					ServerType: "plex",
					ServerURL:  host.BaseURL,
					Title:      meta.Title,
					Year:       meta.Year,
					MediaType:  meta.Type,
					Duration:   meta.Duration,
					AddedAt:    time.Unix(meta.AddedAt, 0),
					ID:         meta.Key,
				}

				linkKey := meta.Key
				if meta.Type == "episode" {
					item.SeriesTitle = meta.GrandparentTitle
					if meta.GrandparentKey != "" {
						item.ID = meta.GrandparentKey
						linkKey = meta.GrandparentKey
					}
				}

				thumbPath := meta.Thumb
				artPath := meta.Art
				if meta.Type == "episode" {
					if meta.GrandparentThumb != "" {
						thumbPath = meta.GrandparentThumb
					}
					if meta.GrandparentArt != "" {
						artPath = meta.GrandparentArt
					}
				}
				if thumbPath != "" {
					item.CoverURL = fmt.Sprintf("%s%s?X-Plex-Token=%s", baseURL, thumbPath, host.Token)
				}
				if artPath != "" {
					item.ThumbnailURL = fmt.Sprintf("%s%s?X-Plex-Token=%s", baseURL, artPath, host.Token)
				}

				if machineID != "" && linkKey != "" {
					item.LinkURL = fmt.Sprintf("%s/web/index.html#!/server/%s/details?key=%s",
						host.PublicBaseURL, machineID, url.QueryEscape(linkKey))
				} else {
					item.LinkURL = fmt.Sprintf("%s/web/index.html#!/server", host.PublicBaseURL)
				}

				distinct[item.ID] = true
				items = append(items, item)
			}

			if len(resp.MediaContainer.Metadata) < pageSize {
				break
			}
		}
	}

	return items, nil
}

// --- Jellyfin / Emby ---

type jellyfinLatestItem struct {
	Id             string `json:"Id"`
	Name           string `json:"Name"`
	Type           string `json:"Type"`
	ProductionYear int    `json:"ProductionYear"`
	DateCreated    string `json:"DateCreated"`
	RunTimeTicks   int64  `json:"RunTimeTicks"`
	SeriesName     string `json:"SeriesName"`
	SeriesId       string `json:"SeriesId"`
	AlbumArtist    string `json:"AlbumArtist"`
}

type jellyfinUserViewsResponse struct {
	Items []struct {
		Id   string `json:"Id"`
		Name string `json:"Name"`
	} `json:"Items"`
}

type jellyfinUsersResponse []struct {
	Id   string `json:"Id"`
	Name string `json:"Name"`
}

func (widget *latestMediaWidget) fetchJellyfinLatest(ctx context.Context, host *latestMediaHostConfig) ([]latestMediaItem, error) {
	return widget.fetchJellyfinEmbyLatest(ctx, host, "jellyfin")
}

func (widget *latestMediaWidget) fetchEmbyLatest(ctx context.Context, host *latestMediaHostConfig) ([]latestMediaItem, error) {
	return widget.fetchJellyfinEmbyLatest(ctx, host, "emby")
}

func (widget *latestMediaWidget) fetchJellyfinEmbyLatest(ctx context.Context, host *latestMediaHostConfig, serverType string) ([]latestMediaItem, error) {
	client := ternary(host.AllowInsecure, defaultInsecureHTTPClient, defaultHTTPClient)
	baseURL := strings.TrimRight(host.BaseURL, "/")

	usersURL := fmt.Sprintf("%s/Users", baseURL)
	req, err := http.NewRequestWithContext(ctx, "GET", usersURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", jellyfinAuthHeader(host.Token))

	users, err := decodeJsonFromRequest[jellyfinUsersResponse](client, req)
	if err != nil {
		return nil, fmt.Errorf("fetching users: %w", err)
	}
	if len(users) == 0 {
		return nil, fmt.Errorf("no users found")
	}
	userID := users[0].Id

	if len(host.Libraries) == 0 {
		return widget.fetchJellyfinEmbyLatestFromParent(ctx, client, host, serverType, baseURL, userID, "")
	}

	viewsURL := fmt.Sprintf("%s/UserViews?userId=%s", baseURL, userID)
	req, err = http.NewRequestWithContext(ctx, "GET", viewsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", jellyfinAuthHeader(host.Token))

	views, err := decodeJsonFromRequest[jellyfinUserViewsResponse](client, req)
	if err != nil {
		return nil, fmt.Errorf("fetching user views: %w", err)
	}

	var allItems []latestMediaItem
	for _, view := range views.Items {
		if !containsString(host.Libraries, view.Name) {
			continue
		}
		items, err := widget.fetchJellyfinEmbyLatestFromParent(ctx, client, host, serverType, baseURL, userID, view.Id)
		if err != nil {
			slog.Warn("failed to fetch latest from library", "library", view.Name, "error", err)
			continue
		}
		allItems = append(allItems, items...)
	}

	return allItems, nil
}

func (widget *latestMediaWidget) fetchJellyfinEmbyLatestFromParent(
	ctx context.Context,
	client requestDoer,
	host *latestMediaHostConfig,
	serverType string,
	baseURL string,
	userID string,
	parentID string,
) ([]latestMediaItem, error) {
	url := fmt.Sprintf("%s/Users/%s/Items/Latest?Limit=%d&Fields=DateCreated,RunTimeTicks,AlbumArtist",
		baseURL, userID, widget.ItemCount)
	if parentID != "" {
		url += "&ParentId=" + parentID
	}

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", jellyfinAuthHeader(host.Token))

	rawItems, err := decodeJsonFromRequest[[]jellyfinLatestItem](client, req)
	if err != nil {
		return nil, err
	}

	var items []latestMediaItem
	for _, raw := range rawItems {
		if isJellyfinEmbyMusicType(raw.Type) {
			continue
		}

		addedAt, _ := time.Parse(time.RFC3339, raw.DateCreated)
		if addedAt.IsZero() {
			addedAt, _ = time.Parse("2006-01-02T15:04:05.0000000Z", raw.DateCreated)
		}

		item := latestMediaItem{
			ServerType:  serverType,
			ServerURL:   host.BaseURL,
			Title:       raw.Name,
			Year:        raw.ProductionYear,
			MediaType:   strings.ToLower(raw.Type),
			Duration:    raw.RunTimeTicks / 10000,
			AddedAt:     addedAt,
			SeriesTitle: raw.SeriesName,
			ID:          raw.Id,
		}

		if raw.Id != "" {
			// Use the series' images for episodes so the poster shows instead of the episode still.
			imageID := raw.Id
			if strings.EqualFold(raw.Type, "episode") && raw.SeriesId != "" {
				imageID = raw.SeriesId
			}

			item.CoverURL = fmt.Sprintf("%s/Items/%s/Images/Art?api_key=%s", baseURL, imageID, host.Token)
			item.ThumbnailURL = fmt.Sprintf("%s/Items/%s/Images/Primary?api_key=%s", baseURL, imageID, host.Token)
			item.LinkURL = fmt.Sprintf("%s/web/index.html#!/details?id=%s", host.PublicBaseURL, raw.Id)
		}

		items = append(items, item)
	}

	return items, nil
}

// Keeps only the newest Plex episode per series, relying on items being sorted newest first.
func groupLatestMediaSeries(items []latestMediaItem) []latestMediaItem {
	seen := make(map[string]bool)
	grouped := items[:0]
	for _, item := range items {
		if item.ServerType == "plex" && item.MediaType == "episode" && item.ID != "" {
			key := item.ServerURL + "|" + item.ID
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		grouped = append(grouped, item)
	}
	return grouped
}

func containsString(slice []string, s string) bool {
	for _, v := range slice {
		if v == s {
			return true
		}
	}
	return false
}

func isJellyfinEmbyMusicType(mediaType string) bool {
	switch strings.ToLower(mediaType) {
	case "audio", "musicalbum", "musicartist":
		return true
	default:
		return false
	}
}

func formatTimeAgo(t time.Time, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	diff := now.Sub(t)
	switch {
	case diff < time.Minute:
		return "just now"
	case diff < time.Hour:
		m := int(diff.Minutes())
		if m == 1 {
			return "1m ago"
		}
		return fmt.Sprintf("%dm ago", m)
	case diff < 24*time.Hour:
		h := int(diff.Hours())
		if h == 1 {
			return "1h ago"
		}
		return fmt.Sprintf("%dh ago", h)
	case diff < 7*24*time.Hour:
		d := int(diff.Hours() / 24)
		if d == 1 {
			return "1d ago"
		}
		return fmt.Sprintf("%dd ago", d)
	case diff < 30*24*time.Hour:
		w := int(diff.Hours() / (24 * 7))
		if w == 1 {
			return "1w ago"
		}
		return fmt.Sprintf("%dw ago", w)
	default:
		mo := int(diff.Hours() / (24 * 30))
		if mo == 1 {
			return "1mo ago"
		}
		return fmt.Sprintf("%dmo ago", mo)
	}
}

func (widget *latestMediaWidget) setProviders(providers *widgetProviders) {
	widget.widgetBase.setProviders(providers)
	widget.mu.Lock()
	widget.cacheImageURLs(widget.Items)
	widget.mu.Unlock()
}

func (widget *latestMediaWidget) cacheImageURLs(items []latestMediaItem) {
	ctx := context.Background()
	for i := range items {
		item := &items[i]
		allowInsecure := widget.hostAllowInsecure[item.ServerURL]

		if item.CoverURL != "" {
			item.CoverURL = widget.resolveCachedImageURL(ctx, item.CoverURL, allowInsecure, "cover")
		}
		if item.ThumbnailURL != "" {
			item.ThumbnailURL = widget.resolveCachedImageURL(ctx, item.ThumbnailURL, allowInsecure, "thumbnail")
		}
	}
}

func (widget *latestMediaWidget) resolveCachedImageURL(ctx context.Context, originalURL string, allowInsecure bool, kind string) string {
	hash := hashString(originalURL)
	proxyURL := widget.GetBaseURL() + "/api/image-proxy/" + hash

	if widget.Providers != nil && widget.Providers.app != nil {
		widget.Providers.app.registerImageProxy(hash, originalURL, allowInsecure)
	}

	if widget.Providers == nil || widget.Providers.imageCache == nil {
		return proxyURL
	}

	cachedURL, err := widget.Providers.imageCache.CacheURLWithClient(ctx, originalURL, allowInsecure, true, 0, nil)
	if err == nil && cachedURL != "" {
		return cachedURL
	}

	if err != nil {
		slog.Debug(fmt.Sprintf("failed to cache %s image, using proxy", kind), "hash", hash, "error", redactedError(err))
	}
	return proxyURL
}

func (widget *latestMediaWidget) Render() template.HTML {
	widget.mu.RLock()
	defer widget.mu.RUnlock()
	return widget.renderTemplate(widget, latestMediaWidgetTemplate)
}
