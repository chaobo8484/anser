package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const webCookieFile = "web-cookies.json"

type storedWebCookie struct {
	Name     string     `json:"name"`
	Value    string     `json:"value"`
	Domain   string     `json:"domain"`
	Path     string     `json:"path"`
	HostOnly bool       `json:"hostOnly,omitempty"`
	Secure   bool       `json:"secure,omitempty"`
	HttpOnly bool       `json:"httpOnly,omitempty"`
	Expires  *time.Time `json:"expires,omitempty"`
}

type webCookieFileData struct {
	SchemaVersion int               `json:"schemaVersion,omitempty"`
	Cookies       []storedWebCookie `json:"cookies"`
}

// webCookieJar is a simple persistent cookie jar shared by the embedded web
// preview proxy. Cookies are keyed by domain/path/name and survive restarts so
// logins inside canvas web nodes keep working like a normal browser profile.
type webCookieJar struct {
	mu        sync.Mutex
	saveMu    sync.Mutex
	path      string
	cookies   map[string]storedWebCookie
	saveTimer *time.Timer
}

func newWebCookieJar(path string) *webCookieJar {
	j := &webCookieJar{
		path:    path,
		cookies: make(map[string]storedWebCookie),
	}
	j.load()
	return j
}

func webCookieJarPath() string {
	if override := strings.TrimSpace(os.Getenv("ANSER_WEB_COOKIES_PATH")); override != "" {
		return override
	}
	return filepath.Join(configDir(), webCookieFile)
}

func cookieKey(domain, path, name string) string {
	return domain + "\x00" + path + "\x00" + name
}

func (j *webCookieJar) load() {
	if j.path == "" {
		return
	}
	data, err := os.ReadFile(j.path)
	if err != nil {
		return
	}
	var file webCookieFileData
	if err := json.Unmarshal(data, &file); err != nil {
		quarantineCorruptFile(j.path)
		return
	}
	now := time.Now()
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, c := range file.Cookies {
		if c.Name == "" {
			continue
		}
		if c.Expires != nil && !c.Expires.After(now) {
			continue
		}
		c.Domain = strings.ToLower(strings.TrimPrefix(c.Domain, "."))
		if c.Path == "" || c.Path[0] != '/' {
			c.Path = "/"
		}
		j.cookies[cookieKey(c.Domain, c.Path, c.Name)] = c
	}
}

func (j *webCookieJar) scheduleSaveLocked() {
	if j.path == "" || j.saveTimer != nil {
		return
	}
	j.saveTimer = time.AfterFunc(200*time.Millisecond, func() {
		j.mu.Lock()
		j.saveTimer = nil
		list := make([]storedWebCookie, 0, len(j.cookies))
		for _, c := range j.cookies {
			list = append(list, c)
		}
		j.mu.Unlock()
		sort.Slice(list, func(a, b int) bool {
			if list[a].Domain != list[b].Domain {
				return list[a].Domain < list[b].Domain
			}
			if list[a].Path != list[b].Path {
				return list[a].Path < list[b].Path
			}
			return list[a].Name < list[b].Name
		})
		j.saveMu.Lock()
		_ = atomicWriteJSON(j.path, webCookieFileData{
			SchemaVersion: storageSchemaVersion,
			Cookies:       list,
		}, 0o600)
		j.saveMu.Unlock()
	})
}

func (j *webCookieJar) flush() {
	j.mu.Lock()
	if j.saveTimer != nil {
		j.saveTimer.Stop()
		j.saveTimer = nil
	}
	if j.path == "" {
		j.mu.Unlock()
		return
	}
	list := make([]storedWebCookie, 0, len(j.cookies))
	for _, c := range j.cookies {
		list = append(list, c)
	}
	j.mu.Unlock()
	sort.Slice(list, func(a, b int) bool {
		if list[a].Domain != list[b].Domain {
			return list[a].Domain < list[b].Domain
		}
		if list[a].Path != list[b].Path {
			return list[a].Path < list[b].Path
		}
		return list[a].Name < list[b].Name
	})
	j.saveMu.Lock()
	defer j.saveMu.Unlock()
	_ = atomicWriteJSON(j.path, webCookieFileData{
		SchemaVersion: storageSchemaVersion,
		Cookies:       list,
	}, 0o600)
}

func defaultCookiePath(requestPath string) string {
	if requestPath == "" || requestPath[0] != '/' {
		return "/"
	}
	idx := strings.LastIndex(requestPath, "/")
	if idx <= 0 {
		return "/"
	}
	return requestPath[:idx]
}

func cookiePathMatches(requestPath, cookiePath string) bool {
	if requestPath == "" {
		requestPath = "/"
	}
	if cookiePath == "" {
		cookiePath = "/"
	}
	if requestPath == cookiePath {
		return true
	}
	if !strings.HasPrefix(requestPath, cookiePath) {
		return false
	}
	if strings.HasSuffix(cookiePath, "/") {
		return true
	}
	return len(requestPath) > len(cookiePath) && requestPath[len(cookiePath)] == '/'
}

func cookieDomainMatches(host, domain string, hostOnly bool) bool {
	host = strings.ToLower(host)
	domain = strings.ToLower(domain)
	if hostOnly {
		return host == domain
	}
	return host == domain || strings.HasSuffix(host, "."+domain)
}

// SetCookies implements http.CookieJar.
func (j *webCookieJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	if u == nil || len(cookies) == 0 {
		return
	}
	host := strings.ToLower(u.Hostname())
	now := time.Now()
	j.mu.Lock()
	changed := false
	for _, c := range cookies {
		if c == nil || c.Name == "" {
			continue
		}
		domain := strings.ToLower(strings.TrimPrefix(c.Domain, "."))
		hostOnly := false
		if domain == "" {
			domain = host
			hostOnly = true
		} else if !cookieDomainMatches(host, domain, false) {
			continue
		}
		path := c.Path
		if path == "" || path[0] != '/' {
			path = defaultCookiePath(u.Path)
		}
		key := cookieKey(domain, path, c.Name)
		expired := c.MaxAge < 0 || (!c.Expires.IsZero() && !c.Expires.After(now))
		if expired {
			if _, ok := j.cookies[key]; ok {
				delete(j.cookies, key)
				changed = true
			}
			continue
		}
		var expires *time.Time
		if c.MaxAge > 0 {
			t := now.Add(time.Duration(c.MaxAge) * time.Second)
			expires = &t
		} else if !c.Expires.IsZero() {
			t := c.Expires
			expires = &t
		}
		j.cookies[key] = storedWebCookie{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   domain,
			Path:     path,
			HostOnly: hostOnly,
			Secure:   c.Secure,
			HttpOnly: c.HttpOnly,
			Expires:  expires,
		}
		changed = true
	}
	if changed {
		j.scheduleSaveLocked()
	}
	j.mu.Unlock()
}

// Cookies implements http.CookieJar.
func (j *webCookieJar) Cookies(u *url.URL) []*http.Cookie {
	if u == nil {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	requestPath := u.EscapedPath()
	if requestPath == "" {
		requestPath = "/"
	}
	secure := strings.EqualFold(u.Scheme, "https")
	now := time.Now()
	j.mu.Lock()
	out := make([]*http.Cookie, 0)
	changed := false
	for key, c := range j.cookies {
		if c.Expires != nil && !c.Expires.After(now) {
			delete(j.cookies, key)
			changed = true
			continue
		}
		if !cookieDomainMatches(host, c.Domain, c.HostOnly) {
			continue
		}
		if !cookiePathMatches(requestPath, c.Path) {
			continue
		}
		if c.Secure && !secure {
			continue
		}
		cookie := &http.Cookie{
			Name:     c.Name,
			Value:    c.Value,
			Path:     c.Path,
			Secure:   c.Secure,
			HttpOnly: c.HttpOnly,
		}
		if !c.HostOnly {
			cookie.Domain = c.Domain
		}
		if c.Expires != nil {
			cookie.Expires = *c.Expires
		}
		out = append(out, cookie)
	}
	if changed {
		j.scheduleSaveLocked()
	}
	j.mu.Unlock()
	sort.SliceStable(out, func(a, b int) bool {
		return len(out[a].Path) > len(out[b].Path)
	})
	return out
}

// CookieHeader returns a Cookie request header value for u. When visibleOnly
// is true, HttpOnly cookies are omitted (used for document.cookie seeding).
func (j *webCookieJar) CookieHeader(u *url.URL, visibleOnly bool) string {
	cookies := j.Cookies(u)
	if len(cookies) == 0 {
		return ""
	}
	parts := make([]string, 0, len(cookies))
	for _, c := range cookies {
		if visibleOnly && c.HttpOnly {
			continue
		}
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

// SetCookieLine parses a document.cookie setter value and stores it for base.
func normalizeScriptCookieDomain(domain string) string {
	d := strings.ToLower(strings.TrimSpace(domain))
	d = strings.TrimPrefix(d, ".")
	if d == "" {
		return ""
	}
	if d == "localhost" || strings.HasSuffix(d, ".localhost") {
		if origin, ok := parseProxyHost(d); ok {
			return strings.ToLower(origin.Hostname())
		}
		return ""
	}
	return d
}

func (j *webCookieJar) SetCookieLine(base *url.URL, raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	cookie, err := http.ParseSetCookie(raw)
	if err != nil || cookie == nil || cookie.Name == "" {
		// Fallback for simple name=value strings.
		first := raw
		if idx := strings.IndexByte(first, ';'); idx >= 0 {
			first = first[:idx]
		}
		eq := strings.IndexByte(first, '=')
		if eq <= 0 {
			return err
		}
		cookie = &http.Cookie{
			Name:  strings.TrimSpace(first[:eq]),
			Value: strings.TrimSpace(first[eq+1:]),
		}
	}
	if cookie.Domain != "" {
		cookie.Domain = normalizeScriptCookieDomain(cookie.Domain)
	}
	j.SetCookies(base, []*http.Cookie{cookie})
	return nil
}

func (j *webCookieJar) removeAll() {
	j.mu.Lock()
	j.cookies = make(map[string]storedWebCookie)
	j.scheduleSaveLocked()
	j.mu.Unlock()
}

func (j *webCookieJar) importStoredCookies(cookies []storedWebCookie) int {
	if len(cookies) == 0 {
		return 0
	}
	now := time.Now()
	count := 0
	j.mu.Lock()
	for _, c := range cookies {
		domain := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(c.Domain), "."))
		name := strings.TrimSpace(c.Name)
		if domain == "" || name == "" {
			continue
		}
		path := c.Path
		if path == "" || path[0] != '/' {
			path = "/"
		}
		if c.Expires != nil && !c.Expires.After(now) {
			continue
		}
		j.cookies[cookieKey(domain, path, name)] = storedWebCookie{
			Name:     name,
			Value:    c.Value,
			Domain:   domain,
			Path:     path,
			HostOnly: c.HostOnly,
			Secure:   c.Secure,
			HttpOnly: c.HttpOnly,
			Expires:  c.Expires,
		}
		count++
	}
	if count > 0 {
		j.scheduleSaveLocked()
	}
	j.mu.Unlock()
	if count > 0 {
		j.flush()
	}
	return count
}

func (j *webCookieJar) summary() WebCookieSummary {
	now := time.Now()
	j.mu.Lock()
	defer j.mu.Unlock()
	domains := make(map[string]struct{})
	total := 0
	for _, c := range j.cookies {
		if c.Expires != nil && !c.Expires.After(now) {
			continue
		}
		total++
		domains[c.Domain] = struct{}{}
	}
	return WebCookieSummary{Total: total, Domains: len(domains)}
}

func (j *webCookieJar) clear(domainFilter string) int {
	filters := parseChromeDomainFilter(domainFilter)
	removed := 0
	j.mu.Lock()
	if len(filters) == 0 {
		removed = len(j.cookies)
		j.cookies = make(map[string]storedWebCookie)
	} else {
		for key, c := range j.cookies {
			if matchChromeDomainFilter(c.Domain, filters) {
				delete(j.cookies, key)
				removed++
			}
		}
	}
	if removed > 0 {
		j.scheduleSaveLocked()
	}
	j.mu.Unlock()
	if removed > 0 {
		j.flush()
	}
	return removed
}

var webProxyCookieJar *webCookieJar

func flushWebCookies() {
	if webProxyCookieJar != nil {
		webProxyCookieJar.flush()
	}
}
