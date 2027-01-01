package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// webDevToolsPort is the loopback CDP port exposed by the WebView2 browser for
// the current process. It is used to attach the bundled Chromium DevTools
// front-end (rendered inside the canvas) to individual proxied web-node frames.
var webDevToolsPort int

var (
	webDevToolsLocalOnce   sync.Once
	webDevToolsLocalClient *http.Client
)

// webDevToolsBrowserArgs configures WebView2 so an in-canvas DevTools panel can
// attach to proxied page iframes. On Windows, Wails forwards these arguments to
// the shared WebView2 environment at startup.
func webDevToolsBrowserArgs() []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	port := 0
	if raw := strings.TrimSpace(os.Getenv("WAILS_DEBUG_PORT")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 65535 {
			port = parsed
		}
	}
	if port == 0 {
		port = allocateLoopbackPort()
	}
	if port <= 0 {
		return nil
	}
	webDevToolsPort = port

	// Make sure the local proxy origin is known so the DevTools front-end served
	// from it is allowed to open the CDP WebSocket on the debug port.
	ensureWebProxy()

	args := []string{
		"--remote-debugging-port=" + strconv.Itoa(port),
		// Keep cross-origin page iframes in their own renderer so each web node
		// is an individually inspectable iframe target in the CDP target list.
		"--site-per-process",
	}
	if webProxyPort != "" {
		args = append(args,
			"--remote-allow-origins=http://127.0.0.1:"+webProxyPort,
			// Route external browser traffic through the local HTTP/CONNECT
			// proxy so web nodes keep their real upstream origin (real cookies,
			// OAuth, service workers) instead of a *.localhost origin.
			"--proxy-server=http://127.0.0.1:"+webProxyPort,
			"--proxy-bypass-list=localhost;127.0.0.1;[::1];*.localhost;wails.localhost",
			// The local proxy terminates TLS with an ephemeral self-signed cert
			// and strips framing headers; WebView2 must accept that local cert.
			"--ignore-certificate-errors",
		)
		webNetworkProxyActive.Store(true)
	}
	return args
}

func allocateLoopbackPort() int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0
	}
	defer ln.Close()
	_, portText, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		return 0
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return 0
	}
	return port
}

func webDevToolsHTTPClient() *http.Client {
	webDevToolsLocalOnce.Do(func() {
		webDevToolsLocalClient = &http.Client{
			Transport: &http.Transport{
				Proxy:               nil,
				MaxIdleConnsPerHost: 8,
				IdleConnTimeout:     30 * time.Second,
			},
		}
	})
	return webDevToolsLocalClient
}

// handleWebDevToolsAsset serves the Chromium DevTools front-end files from the
// WebView2 remote-debugging endpoint through our own proxy origin. The debug
// endpoint sends X-Frame-Options: DENY / CSP frame-ancestors 'none', so it
// cannot be framed directly; stripping those headers lets the official,
// engine-matched DevTools UI live inside the canvas panel.
func handleWebDevToolsAsset(w http.ResponseWriter, r *http.Request) {
	port := webDevToolsPort
	if port <= 0 {
		http.Error(w, "devtools unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/__anser/devtools/")
	if rest == "" || rest == r.URL.Path {
		rest = "inspector.html"
	}
	clean := path.Clean("/devtools/" + rest)
	if !strings.HasPrefix(clean, "/devtools/") {
		http.NotFound(w, r)
		return
	}
	if clean == "/devtools/__anser_defaults.js" {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, webDevToolsDefaultsJS)
		}
		return
	}
	target := &url.URL{
		Scheme:   "http",
		Host:     "127.0.0.1:" + strconv.Itoa(port),
		Path:     clean,
		RawQuery: r.URL.RawQuery,
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), nil)
	if err != nil {
		http.Error(w, "bad devtools request", http.StatusBadRequest)
		return
	}
	req.Header.Set("Accept-Encoding", "identity")
	if accept := r.Header.Get("Accept"); accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := webDevToolsHTTPClient().Do(req)
	if err != nil {
		http.Error(w, "devtools resources unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	isHTML := r.Method == http.MethodGet &&
		strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/html")
	var htmlBody []byte
	if isHTML {
		htmlBody, err = io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			http.Error(w, "devtools resources unavailable", http.StatusBadGateway)
			return
		}
		htmlBody = injectWebDevToolsDefaults(htmlBody)
	}

	skipHeaders := map[string]bool{
		"x-frame-options":                     true,
		"content-security-policy":             true,
		"content-security-policy-report-only": true,
		"cross-origin-embedder-policy":        true,
		"cross-origin-opener-policy":          true,
		"cross-origin-resource-policy":        true,
		"set-cookie":                          true,
	}
	if isHTML {
		skipHeaders["content-length"] = true
	}
	dest := w.Header()
	for key, values := range resp.Header {
		if skipHeaders[strings.ToLower(key)] {
			continue
		}
		for _, value := range values {
			dest.Add(key, value)
		}
	}
	if isHTML {
		dest.Set("Content-Length", strconv.Itoa(len(htmlBody)))
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method == http.MethodHead {
		return
	}
	if isHTML {
		_, _ = w.Write(htmlBody)
		return
	}
	_, _ = io.Copy(w, resp.Body)
}

// injectWebDevToolsDefaults runs before the DevTools frontend boots and keeps
// the device toolbar (phone/tablet mode) collapsed by default. The hosted
// frontend persists this setting in localStorage under the proxy origin.
//
// The DevTools HTML ships a strict CSP without 'unsafe-inline', so this must be
// an external same-origin script rather than an inline one.
const webDevToolsDefaultsJS = `(function(){try{var keys=["emulation.showDeviceMode","__custom__emulation.showDeviceMode","__bundled__emulation.showDeviceMode"];for(var i=0;i<keys.length;i++){localStorage.setItem(keys[i],"false");}}catch(e){}})();`

const webDevToolsDefaultsTag = `<script src="/__anser/devtools/__anser_defaults.js"></script>`

func injectWebDevToolsDefaults(html []byte) []byte {
	text := string(html)
	lower := strings.ToLower(text)
	insertAt := -1
	if idx := strings.Index(lower, "<head"); idx >= 0 {
		if end := strings.IndexByte(text[idx:], '>'); end >= 0 {
			insertAt = idx + end + 1
		}
	}
	if insertAt < 0 {
		if idx := strings.Index(lower, "<meta charset"); idx >= 0 {
			if end := strings.IndexByte(text[idx:], '>'); end >= 0 {
				insertAt = idx + end + 1
			}
		}
	}
	if insertAt < 0 {
		if idx := strings.Index(lower, "<html"); idx >= 0 {
			if end := strings.IndexByte(text[idx:], '>'); end >= 0 {
				insertAt = idx + end + 1
			}
		}
	}
	if insertAt < 0 {
		if idx := strings.Index(lower, "<script"); idx >= 0 {
			insertAt = idx
		}
	}
	if insertAt < 0 {
		return []byte(webDevToolsDefaultsTag + text)
	}
	return []byte(text[:insertAt] + webDevToolsDefaultsTag + text[insertAt:])
}

type webDevToolsCDPTarget struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	URL   string `json:"url"`
	Title string `json:"title"`
}

func fetchWebDevToolsTargets(port int) ([]webDevToolsCDPTarget, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	endpoint := "http://127.0.0.1:" + strconv.Itoa(port) + "/json/list"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := webDevToolsHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var targets []webDevToolsCDPTarget
	if err := json.Unmarshal(body, &targets); err != nil {
		return nil, err
	}
	return targets, nil
}

func webDevToolsEffectivePort(u *url.URL) string {
	if u == nil {
		return ""
	}
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

func webDevToolsSameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		webDevToolsEffectivePort(a) == webDevToolsEffectivePort(b)
}

func webDevToolsTargetScore(target webDevToolsCDPTarget, wanted *url.URL) int {
	targetURL, err := url.Parse(strings.TrimSpace(target.URL))
	if err != nil || targetURL.Host == "" || !webDevToolsSameOrigin(targetURL, wanted) {
		return 0
	}
	score := 1
	switch target.Type {
	case "iframe":
		score += 50
	case "page":
		score += 5
	default:
		// Ignore workers and browser UI targets that share the origin.
		score -= 40
	}
	wantedPath := strings.TrimSuffix(wanted.EscapedPath(), "/")
	if wantedPath == "" {
		wantedPath = "/"
	}
	targetPath := strings.TrimSuffix(targetURL.EscapedPath(), "/")
	if targetPath == "" {
		targetPath = "/"
	}
	if wantedPath == targetPath {
		score += 100
	} else if strings.HasPrefix(targetPath, wantedPath) || strings.HasPrefix(wantedPath, targetPath) {
		score += 30
	}
	if wanted.RawQuery == targetURL.RawQuery {
		score += 20
	} else if wanted.RawQuery == "" {
		score += 5
	}
	return score
}

// WebDevToolsFrontendURL resolves the proxied page URL to a DevTools front-end
// URL that can be embedded in the canvas. It matches the page's out-of-process
// iframe target in the WebView2 CDP target list so Elements/Console/Network
// inspect only that page, not the Anser shell.
func (a *AppService) WebDevToolsFrontendURL(pageURL string) (string, error) {
	port := webDevToolsPort
	if port <= 0 {
		return "", errors.New("DevTools is unavailable on this platform")
	}
	raw := strings.TrimSpace(pageURL)
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("invalid page URL")
	}
	targets, err := fetchWebDevToolsTargets(port)
	if err != nil {
		return "", errors.New("DevTools endpoint is not ready")
	}
	var best *webDevToolsCDPTarget
	bestScore := 0
	for i := range targets {
		score := webDevToolsTargetScore(targets[i], u)
		if score > bestScore {
			bestScore = score
			best = &targets[i]
		}
	}
	if best == nil || best.ID == "" || bestScore <= 0 {
		return "", errors.New("page debugging target not found")
	}
	ensureWebProxy()
	if webProxyPort == "" {
		return "", errors.New("local proxy is not ready")
	}
	debugHost := "127.0.0.1:" + strconv.Itoa(port)
	frontendHost := "127.0.0.1:" + webProxyPort
	return "http://" + frontendHost + "/__anser/devtools/inspector.html?ws=" +
		debugHost + "/devtools/page/" + url.PathEscape(best.ID) + "&panel=elements", nil
}
