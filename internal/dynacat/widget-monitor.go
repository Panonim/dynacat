package dynacat

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var allowedMonitorMethods = []string{http.MethodGet, http.MethodHead, http.MethodOptions}

var (
	monitorWidgetTemplate        = mustParseTemplate("monitor.html", "widget-base.html", "monitor-history.html")
	monitorWidgetCompactTemplate = mustParseTemplate("monitor-compact.html", "widget-base.html", "monitor-history.html")
)

const (
	monitorHistoryDefaultDuration = time.Hour
	monitorHistoryMaxTicks        = 20
)

type monitorWidget struct {
	widgetBase `yaml:",inline"`
	Frameless  bool `yaml:"frameless"`
	Sites      []struct {
		*SiteStatusRequest `yaml:",inline"`
		Status             *siteStatus           `yaml:"-"`
		URL                string                `yaml:"-"`
		ErrorURL           string                `yaml:"error-url"`
		Title              string                `yaml:"title"`
		Description        string                `yaml:"description"`
		Icon               customIconField       `yaml:"icon"`
		SameTab            bool                  `yaml:"same-tab"`
		Disabled           bool                  `yaml:"disabled"`
		StatusText         string                `yaml:"-"`
		StatusLabel        string                `yaml:"-"`
		StatusStyle        string                `yaml:"-"`
		AltStatusCodes     []int                 `yaml:"alt-status-codes"`
		History            []monitorHistoryPoint `yaml:"-"`
	} `yaml:"sites"`
	Style           string        `yaml:"style"`
	ShowFailingOnly bool          `yaml:"show-failing-only"`
	ShowHistory     bool          `yaml:"show-history"`
	HistoryDuration durationField `yaml:"history-duration"`
	HasFailing      bool          `yaml:"-"`
}

type monitorHistoryPoint struct {
	Time         time.Time
	Style        string
	Label        string
	ResponseTime time.Duration
}

func (widget *monitorWidget) initialize() error {
	widget.withTitle("Monitor").withCacheDuration(2 * time.Minute)

	if widget.HistoryDuration <= 0 {
		widget.HistoryDuration = durationField(monitorHistoryDefaultDuration)
	}

	if widget.UpdateInterval == nil {
		interval := updateIntervalField(2 * time.Minute)
		widget.UpdateInterval = &interval
	}

	if *widget.UpdateInterval <= 0 {
		return errors.New("update-interval must be greater than 0")
	}

	for i := range widget.Sites {
		site := &widget.Sites[i]
		if site.SiteStatusRequest == nil {
			site.SiteStatusRequest = &SiteStatusRequest{}
		}
		req := site.SiteStatusRequest
		if !site.Disabled && req.statusURL() == "" {
			return fmt.Errorf("site %q: url is required", site.Title)
		}
		if req.Method == "" {
			continue
		}
		method := strings.ToUpper(req.Method)
		if !slices.Contains(allowedMonitorMethods, method) {
			return fmt.Errorf("site %q: invalid method %q, must be one of %v", site.Title, req.Method, allowedMonitorMethods)
		}
		req.Method = method
	}

	return nil
}

func (widget *monitorWidget) setProviders(providers *widgetProviders) {
	widget.widgetBase.setProviders(providers)

	if widget.Providers == nil {
		return
	}

	for i := range widget.Sites {
		widget.Sites[i].Icon.prepare(widget.Providers)
	}

	widget.publishSearchTargets()
}

func (widget *monitorWidget) publishSearchTargets() {
	matches := make([]searchTargetMatch, 0, len(widget.Sites))

	for i := range widget.Sites {
		site := &widget.Sites[i]

		// URL is only filled in once the site has been checked at least once.
		url := site.URL
		if url == "" {
			url = site.DefaultURL
		}

		matches = appendSearchTarget(matches, "monitor", site.Title, url, site.SameTab, site.Icon)
	}

	publishSearchTargets(widget, widget.Providers, matches)
}

func (widget *monitorWidget) update(ctx context.Context) {
	enabledIndices := make([]int, 0, len(widget.Sites))
	requests := make([]*SiteStatusRequest, 0, len(widget.Sites))

	for i := range widget.Sites {
		site := &widget.Sites[i]

		if site.Disabled {
			site.Status = &siteStatus{}
			site.URL = site.DefaultURL
			site.StatusText = "Disabled"
			site.StatusLabel = "Disabled"
			site.StatusStyle = "disabled"
			site.History = nil
			continue
		}

		enabledIndices = append(enabledIndices, i)
		requests = append(requests, site.SiteStatusRequest)
	}

	statuses, err := fetchStatusForSites(requests)

	if !widget.canContinueUpdateAfterHandlingErr(err) {
		return
	}

	widget.HasFailing = false

	for j, i := range enabledIndices {
		site := &widget.Sites[i]
		status := &statuses[j]
		site.Status = status

		if !slices.Contains(site.AltStatusCodes, status.Code) && (status.Code >= 400 || status.Error != nil) {
			widget.HasFailing = true
		}

		if status.Error != nil && site.ErrorURL != "" {
			site.URL = site.ErrorURL
		} else {
			site.URL = site.DefaultURL
		}

		site.StatusText = statusCodeToText(status.Code, site.AltStatusCodes)
		site.StatusLabel = monitorStatusLabel(status, site.StatusText, site.AltStatusCodes)
		site.StatusStyle = statusCodeToStyle(status.Code, site.AltStatusCodes)

		if widget.ShowHistory {
			duration := time.Duration(widget.HistoryDuration)
			history := recordMonitorHistory(site.statusURL()+"|"+duration.String(), duration, monitorHistoryPoint{
				Time:         time.Now(),
				Style:        site.StatusStyle,
				Label:        site.StatusLabel,
				ResponseTime: status.ResponseTime,
			})
			site.History = bucketMonitorHistory(history, duration/(monitorHistoryMaxTicks-1))
		}
	}

	widget.publishSearchTargets()
}

// Kept outside of the widgets so that the history survives a config reload, which
// discards and recreates every widget
var monitorHistoryStore = struct {
	mu      sync.Mutex
	perSite map[string]monitorSiteHistory
}{perSite: make(map[string]monitorSiteHistory)}

type monitorSiteHistory struct {
	points   []monitorHistoryPoint
	duration time.Duration
}

func recordMonitorHistory(key string, duration time.Duration, point monitorHistoryPoint) []monitorHistoryPoint {
	monitorHistoryStore.mu.Lock()
	defer monitorHistoryStore.mu.Unlock()

	for site, history := range monitorHistoryStore.perSite {
		if point.Time.Sub(history.points[len(history.points)-1].Time) > history.duration {
			delete(monitorHistoryStore.perSite, site)
		}
	}

	points := appendMonitorHistory(monitorHistoryStore.perSite[key].points, duration, point)
	monitorHistoryStore.perSite[key] = monitorSiteHistory{points, duration}

	return slices.Clone(points)
}

// Merges points sharing a time slot so long durations fit the strip, keeping failures visible.
func bucketMonitorHistory(history []monitorHistoryPoint, width time.Duration) []monitorHistoryPoint {
	buckets := history[:0]
	for _, point := range history {
		last := len(buckets) - 1
		if last < 0 || !buckets[last].Time.Truncate(width).Equal(point.Time.Truncate(width)) {
			buckets = append(buckets, point)
		} else if point.Style == "error" || buckets[last].Style != "error" {
			buckets[last] = point
		}
	}

	return buckets
}

func appendMonitorHistory(history []monitorHistoryPoint, duration time.Duration, point monitorHistoryPoint) []monitorHistoryPoint {
	history = append(history, point)

	cutoff := point.Time.Add(-duration)
	expired := 0
	for expired < len(history) && history[expired].Time.Before(cutoff) {
		expired++
	}

	return history[expired:]
}

func (widget *monitorWidget) Render() template.HTML {
	if widget.Style == "compact" {
		return widget.renderTemplate(widget, monitorWidgetCompactTemplate)
	}

	return widget.renderTemplate(widget, monitorWidgetTemplate)
}

func statusCodeToText(status int, altStatusCodes []int) string {
	if status == 200 || slices.Contains(altStatusCodes, status) {
		return "OK"
	}
	if status == 404 {
		return "Not Found"
	}
	if status == 403 {
		return "Forbidden"
	}
	if status == 401 {
		return "Unauthorized"
	}
	if status >= 500 {
		return "Server Error"
	}
	if status >= 400 {
		return "Client Error"
	}

	return strconv.Itoa(status)
}

func statusCodeToStyle(status int, altStatusCodes []int) string {
	if status == 200 || slices.Contains(altStatusCodes, status) {
		return "ok"
	}

	return "error"
}

func monitorStatusLabel(status *siteStatus, statusText string, altStatusCodes []int) string {
	if status.Error != nil {
		if status.TimedOut {
			return "Timed Out"
		}

		return "ERROR"
	}

	if status.Code == 200 || slices.Contains(altStatusCodes, status.Code) {
		return strconv.Itoa(status.Code) + " OK"
	}

	return strconv.Itoa(status.Code) + " " + statusText
}

type SiteStatusRequest struct {
	DefaultURL    string        `yaml:"url"`
	CheckURL      string        `yaml:"check-url"`
	Method        string        `yaml:"method"`
	AllowInsecure bool          `yaml:"allow-insecure"`
	Timeout       durationField `yaml:"timeout"`
	BasicAuth     struct {
		Username string `yaml:"username"`
		Password string `yaml:"password"`
	} `yaml:"basic-auth"`
}

func (statusRequest *SiteStatusRequest) statusURL() string {
	if statusRequest.CheckURL != "" {
		return statusRequest.CheckURL
	}

	return statusRequest.DefaultURL
}

type siteStatus struct {
	Code         int
	TimedOut     bool
	ResponseTime time.Duration
	Error        error
}

func fetchSiteStatusTask(statusRequest *SiteStatusRequest) (siteStatus, error) {
	url := statusRequest.statusURL()

	timeout := ternary(statusRequest.Timeout > 0, time.Duration(statusRequest.Timeout), 3*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	method := statusRequest.Method
	if method == "" {
		method = http.MethodGet
	}

	request, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return siteStatus{
			Error: err,
		}, nil
	}

	if statusRequest.BasicAuth.Username != "" || statusRequest.BasicAuth.Password != "" {
		request.SetBasicAuth(statusRequest.BasicAuth.Username, statusRequest.BasicAuth.Password)
	}

	requestSentAt := time.Now()
	var response *http.Response

	if !statusRequest.AllowInsecure {
		response, err = defaultHTTPClient.Do(request)
	} else {
		response, err = defaultInsecureHTTPClient.Do(request)
	}

	status := siteStatus{ResponseTime: time.Since(requestSentAt)}

	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			status.TimedOut = true
		}

		status.Error = err
		return status, nil
	}

	defer response.Body.Close()

	status.Code = response.StatusCode

	return status, nil
}

func fetchStatusForSites(requests []*SiteStatusRequest) ([]siteStatus, error) {
	job := newJob(fetchSiteStatusTask, requests).withWorkers(20)
	results, _, err := workerPoolDo(job)
	if err != nil {
		return nil, err
	}

	return results, nil
}
