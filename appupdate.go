package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// updateFeedURL is the address used to fetch the latest version.
//
// Defaults to the GitHub Releases latest-release endpoint ({tag_name, html_url}),
// and also accepts a custom manifest: {"version":"0.2.0","url":"https://...","notes":"..."}.
// Can be overridden at build time with -ldflags "-X main.updateFeedURL=https://...",
// or at runtime with the ANSER_UPDATE_URL environment variable.
var updateFeedURL = "https://api.github.com/repos/chaobo8484/anser/releases/latest"

// AppUpdateInfo is the version check result.
type AppUpdateInfo struct {
	Available bool   `json:"available"`
	Current   string `json:"current"`
	Latest    string `json:"latest,omitempty"`
	URL       string `json:"url,omitempty"`
	Notes     string `json:"notes,omitempty"`
}

const (
	updateRequestTimeout = 5 * time.Second
	updateCacheTTL       = 10 * time.Minute
	updateFailureTTL     = time.Minute
)

var updateCache struct {
	sync.Mutex
	at   time.Time
	info AppUpdateInfo
	ttl  time.Duration
}

// AutoCheckUpdate returns whether to check for new versions automatically (on by default).
func (a *AppService) AutoCheckUpdate() bool {
	return loadGeneralSettings().autoCheckUpdateEnabled()
}

// SetAutoCheckUpdate turns automatic update checks on or off and persists immediately.
func (a *AppService) SetAutoCheckUpdate(enabled bool) {
	st := loadGeneralSettings()
	st.AutoCheckUpdate = &enabled
	saveGeneralSettings(st)
}

func updateSourceURL() string {
	if env := strings.TrimSpace(os.Getenv("ANSER_UPDATE_URL")); env != "" {
		return env
	}
	return strings.TrimSpace(updateFeedURL)
}

// CheckUpdate checks whether a release newer than the current version exists.
//
// When the network is unavailable, the address is not configured, or the response is invalid,
// returns Available=false without blocking the settings page and without showing the failure as an error.
func (a *AppService) CheckUpdate() AppUpdateInfo {
	current := strings.TrimSpace(appVersion)
	src := updateSourceURL()
	if src == "" {
		return AppUpdateInfo{Available: false, Current: current}
	}

	updateCache.Lock()
	if !updateCache.at.IsZero() &&
		time.Since(updateCache.at) < updateCache.ttl &&
		updateCache.info.Current == current {
		info := updateCache.info
		updateCache.Unlock()
		return info
	}
	updateCache.Unlock()

	info, err := fetchUpdateInfo(src, current)
	ttl := updateCacheTTL
	if err != nil {
		info = AppUpdateInfo{Available: false, Current: current}
		ttl = updateFailureTTL
	}
	updateCache.Lock()
	updateCache.at = time.Now()
	updateCache.info = info
	updateCache.ttl = ttl
	updateCache.Unlock()
	return info
}

func fetchUpdateInfo(src, current string) (AppUpdateInfo, error) {
	req, err := http.NewRequest(http.MethodGet, src, nil)
	if err != nil {
		return AppUpdateInfo{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Anser/"+current)

	client := &http.Client{Timeout: updateRequestTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return AppUpdateInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return AppUpdateInfo{}, fmt.Errorf("版本检查返回状态 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return AppUpdateInfo{}, err
	}

	var payload struct {
		// Custom manifest format
		Version string `json:"version"`
		URL     string `json:"url"`
		Notes   string `json:"notes"`
		// GitHub Releases API format
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
		Body    string `json:"body"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return AppUpdateInfo{}, err
	}
	latest := firstNonEmpty(payload.Version, payload.TagName)
	latest = strings.TrimPrefix(strings.TrimSpace(latest), "v")
	if latest == "" {
		return AppUpdateInfo{}, fmt.Errorf("版本清单缺少版本号")
	}
	if compareVersions(latest, current) <= 0 {
		return AppUpdateInfo{Available: false, Current: current}, nil
	}
	return AppUpdateInfo{
		Available: true,
		Current:   current,
		Latest:    latest,
		URL:       firstNonEmpty(payload.URL, payload.HTMLURL),
		Notes:     firstNonEmpty(payload.Notes, payload.Body),
	}, nil
}

func parseVersionParts(v string) []int {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	if idx := strings.IndexAny(v, "-+ "); idx >= 0 {
		v = v[:idx]
	}
	raw := strings.Split(v, ".")
	out := make([]int, len(raw))
	for i, part := range raw {
		n := 0
		for _, r := range part {
			if r < '0' || r > '9' {
				break
			}
			n = n*10 + int(r-'0')
		}
		out[i] = n
	}
	return out
}

func compareVersions(a, b string) int {
	ap, bp := parseVersionParts(a), parseVersionParts(b)
	n := len(ap)
	if len(bp) > n {
		n = len(bp)
	}
	for i := 0; i < n; i++ {
		var av, bv int
		if i < len(ap) {
			av = ap[i]
		}
		if i < len(bp) {
			bv = bp[i]
		}
		if av > bv {
			return 1
		}
		if av < bv {
			return -1
		}
	}
	return 0
}

// OpenURL opens a link in the system default browser (only http/https allowed).
func (a *AppService) OpenURL(url string) error {
	url = strings.TrimSpace(url)
	lower := strings.ToLower(url)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return fmt.Errorf("只允许打开 http/https 链接")
	}
	if appRef == nil || appRef.Browser == nil {
		return fmt.Errorf("当前环境无法打开浏览器")
	}
	return appRef.Browser.OpenURL(url)
}
