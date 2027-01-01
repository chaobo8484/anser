package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base32"
	"encoding/json"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type webProxyTransportPool struct {
	transports []*http.Transport
	next       atomic.Uint64
}

func (p *webProxyTransportPool) RoundTrip(req *http.Request) (*http.Response, error) {
	if len(p.transports) == 0 {
		return http.DefaultTransport.RoundTrip(req)
	}
	idx := int(p.next.Add(1)-1) % len(p.transports)
	return p.transports[idx].RoundTrip(req)
}

func applyProxyCORSHeaders(h http.Header, r *http.Request) {
	if h == nil {
		return
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" && origin != "null" {
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Allow-Credentials", "true")
		h.Add("Vary", "Origin")
	} else {
		h.Set("Access-Control-Allow-Origin", "*")
	}
	h.Set("Access-Control-Expose-Headers", "*")
}

func (p *webProxyTransportPool) CloseIdleConnections() {
	for _, t := range p.transports {
		t.CloseIdleConnections()
	}
}

// A small local reverse proxy that lets the canvas embed pages which forbid
// iframing (X-Frame-Options / CSP frame-ancestors). It runs on its own
// 127.0.0.1 port so proxied pages are a different origin from the app UI and
// cannot touch the Wails runtime or the rest of the canvas DOM.

var (
	webProxyOnce sync.Once
	webProxyBase string
	webProxyPort string
	webProxyErr  error

	webNetworkProxyActive atomic.Bool

	webProxyClient *http.Client

	proxyMetaCSRe    = regexp.MustCompile(`(?is)<meta[^>]*http-equiv\s*=\s*["']?Content-Security-Policy[^>]*>`)
	proxyCSSURLRe    = regexp.MustCompile(`(?i)url\(\s*(?:"([^"]*)"|'([^']*)'|([^'")]+?))\s*\)`)
	proxyCSSImportRe = regexp.MustCompile(`(?i)(@import\s+)(["'])([^"']+)(["'])`)
)

func ensureWebProxy() {
	webProxyOnce.Do(func() {
		jar := newWebCookieJar(webCookieJarPath())
		webProxyCookieJar = jar
		// Do not set an overall Client.Timeout: video/audio streams and long
		// downloads can stay open far longer than a normal page request. Use
		// transport-level timeouts for connecting/headers instead; the browser
		// request context still cancels upstream work when the user aborts.
		//
		// Use a small pool of independent transports (each opens its own HTTP/2
		// connection) instead of one shared connection. A single Go HTTP/2
		// connection serializes/head-of-line-blocks concurrent page scripts and
		// fonts badly against real CDNs, while multiple connections load like a
		// normal browser.
		const transportPoolSize = 6
		transports := make([]*http.Transport, 0, transportPoolSize)
		for i := 0; i < transportPoolSize; i++ {
			t := http.DefaultTransport.(*http.Transport).Clone()
			t.DialContext = (&net.Dialer{
				Timeout:   15 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext
			t.TLSHandshakeTimeout = 12 * time.Second
			t.ResponseHeaderTimeout = 30 * time.Second
			t.MaxIdleConns = 64
			t.MaxIdleConnsPerHost = 8
			transports = append(transports, t)
		}
		webProxyClient = &http.Client{
			Jar:       jar,
			Transport: &webProxyTransportPool{transports: transports},
			// Never follow redirects server-side. The browser must see the 3xx so
			// its URL updates (login redirects, / -> /home, CDN switches) and so
			// relative assets resolve against the final upstream path.
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			webProxyErr = err
			return
		}
		webProxyBase = "http://" + ln.Addr().String()
		if _, port, splitErr := net.SplitHostPort(ln.Addr().String()); splitErr == nil {
			webProxyPort = port
		}
		srv := &http.Server{Handler: http.HandlerFunc(handleWebProxy)}
		go func() {
			_ = srv.Serve(ln)
		}()
	})
}

// ProxyBase returns the local proxy origin (http://127.0.0.1:<port>).
// The frontend builds proxy URLs from this base for sites that refuse framing.
func (s *WebPreviewService) ProxyBase() string {
	ensureWebProxy()
	if webProxyErr != nil {
		return ""
	}
	if webNetworkProxyActive.Load() {
		return "mitm"
	}
	return webProxyBase
}

var proxyTokenEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func proxyOriginHost(upstreamOrigin string) string {
	encoded := strings.ToLower(proxyTokenEncoding.EncodeToString([]byte(upstreamOrigin)))
	labels := make([]string, 0, len(encoded)/60+1)
	for len(encoded) > 60 {
		labels = append(labels, encoded[:60])
		encoded = encoded[60:]
	}
	if encoded != "" {
		labels = append(labels, encoded)
	}
	if len(labels) == 0 {
		return "localhost"
	}
	return strings.Join(labels, ".") + ".localhost"
}

func proxyOriginForUpstream(u *url.URL) string {
	if u == nil || u.Host == "" {
		return ""
	}
	scheme := u.Scheme
	if scheme != "http" && scheme != "https" {
		scheme = "https"
	}
	host := proxyOriginHost(scheme + "://" + u.Host)
	if webProxyPort == "" {
		return "http://" + host
	}
	return "http://" + host + ":" + webProxyPort
}

// parseProxyHost decodes a per-site proxy host like <base32>.localhost into its
// upstream origin (scheme + host). The base32 labels may be split at 60 chars.
func parseProxyHost(hostport string) (*url.URL, bool) {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if !strings.HasSuffix(host, ".localhost") || host == "localhost" {
		return nil, false
	}
	token := strings.TrimSuffix(host, ".localhost")
	token = strings.ReplaceAll(token, ".", "")
	if token == "" {
		return nil, false
	}
	raw, err := proxyTokenEncoding.DecodeString(strings.ToUpper(token))
	if err != nil {
		return nil, false
	}
	origin, err := url.Parse(string(raw))
	if err != nil || origin == nil || origin.Host == "" || (origin.Scheme != "http" && origin.Scheme != "https") {
		return nil, false
	}
	return &url.URL{Scheme: origin.Scheme, Host: origin.Host}, true
}

func parseWebProxyTargetPrefix(path, rawQuery, prefix string) (*url.URL, bool) {
	if !strings.HasPrefix(path, prefix) {
		return nil, false
	}
	rest := strings.TrimPrefix(path, prefix)
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 3 {
		return nil, false
	}
	scheme, host := parts[0], parts[1]
	if scheme != "http" && scheme != "https" {
		return nil, false
	}
	if host == "" {
		return nil, false
	}
	escapedPath := "/" + parts[2]
	decodedPath, err := url.PathUnescape(escapedPath)
	if err != nil {
		decodedPath = escapedPath
	}
	u := &url.URL{
		Scheme:   scheme,
		Host:     host,
		Path:     decodedPath,
		RawQuery: rawQuery,
	}
	if escapedPath != decodedPath {
		u.RawPath = escapedPath
	}
	return u, true
}

// parseWebProxyTarget extracts the upstream URL from /p/<scheme>/<host>/<path>?<query>.
func parseWebProxyTarget(path, rawQuery string) (*url.URL, bool) {
	return parseWebProxyTargetPrefix(path, rawQuery, "/p/")
}

// toWebProxyURL converts an upstream URL to a per-site localhost URL whose path
// exactly mirrors the upstream path. This keeps location.pathname/Referer and
// root-relative assets working like a real browser (and keeps React SSR
// hydration in sync).
func toWebProxyURL(u *url.URL) string {
	if u == nil || u.Host == "" {
		return ""
	}
	base := proxyOriginForUpstream(u)
	if base == "" {
		return ""
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	s := base + path
	if u.RawQuery != "" {
		s += "?" + u.RawQuery
	}
	if frag := u.EscapedFragment(); frag != "" {
		s += "#" + frag
	}
	return s
}

// mapProxyURLToUpstream converts any local proxy URL (per-site localhost,
// /__anser/p/ cross-origin path, or legacy /p/ path) back to its upstream URL.
func mapProxyURLToUpstream(raw string) (*url.URL, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Host == "" {
		return nil, false
	}
	escapedPath := u.EscapedPath()
	if strings.HasPrefix(escapedPath, "/__anser/p/") {
		return parseWebProxyTargetPrefix(escapedPath, u.RawQuery, "/__anser/p/")
	}
	if strings.HasPrefix(escapedPath, "/p/") {
		return parseWebProxyTargetPrefix(escapedPath, u.RawQuery, "/p/")
	}
	if origin, ok := parseProxyHost(u.Host); ok {
		return &url.URL{
			Scheme:   origin.Scheme,
			Host:     origin.Host,
			Path:     u.Path,
			RawQuery: u.RawQuery,
		}, true
	}
	return nil, false
}

func sameUpstreamOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func isNavigationRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode")), "navigate") {
		return true
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html")
}

// isDocumentNavigationRequest reports whether this response body will be parsed
// as a top-level/iframe document. HTML fetched by fetch/XHR/htmx must keep its
// bytes untouched (no script injection), otherwise apps that consume HTML
// fragments or templates break.
func isDocumentNavigationRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode")))
	if mode != "" {
		if mode != "navigate" {
			return false
		}
		dest := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Dest")))
		switch dest {
		case "", "document", "iframe", "frame", "embed", "object", "fencedframe":
			return true
		default:
			return false
		}
	}
	return isNavigationRequest(r)
}

// isStylesheetRequest reports whether a CSS response is being used as a
// stylesheet (whose url()/import references should be proxied) rather than
// being fetched as text by application code.
func isStylesheetRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	dest := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Dest")))
	switch dest {
	case "", "style":
		return true
	default:
		return false
	}
}

// rewriteProxyLocation maps an upstream redirect Location back to the local
// proxy. Requests made through /__anser/p/ stay on that same-origin prefix so
// browser fetch/XHR redirects do not become cross-origin; top-level iframe
// navigations go to the target site's per-site localhost origin so the next
// HTML document gets the right upstream origin injected.
func rewriteProxyLocation(reqPath string, req *http.Request, upstream, resolved *url.URL) string {
	if resolved == nil || resolved.Host == "" || (resolved.Scheme != "http" && resolved.Scheme != "https") {
		return ""
	}
	if strings.HasPrefix(reqPath, "/__anser/p/") {
		return sameOriginProxyPath(resolved)
	}
	if sameUpstreamOrigin(upstream, resolved) {
		p := resolved.EscapedPath()
		if p == "" {
			p = "/"
		}
		if resolved.RawQuery != "" {
			p += "?" + resolved.RawQuery
		}
		if frag := resolved.EscapedFragment(); frag != "" {
			p += "#" + frag
		}
		return p
	}
	if isDocumentNavigationRequest(req) {
		return toWebProxyURL(resolved)
	}
	return sameOriginProxyPath(resolved)
}

func applyUpstreamRequestHeaders(req *http.Request, r *http.Request, upstream *url.URL) {
	// Forward browser headers (Range, If-Range, X-*, Authorization,
	// X-Requested-With, Sec-Fetch-*, Client Hints, etc.) while dropping
	// hop-by-hop / proxy-specific ones and ones that must be mapped.
	for k, vals := range r.Header {
		lower := strings.ToLower(k)
		switch lower {
		case "connection", "proxy-connection", "keep-alive", "transfer-encoding",
			"upgrade", "te", "trailer", "host", "cookie", "referer", "origin",
			"accept-encoding", "content-length", "user-agent", "accept-language":
			continue
		}
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("User-Agent", func() string {
		if ua := strings.TrimSpace(r.Header.Get("User-Agent")); ua != "" {
			return ua
		}
		return "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126 Safari/537.36 AnserPreview/1.0"
	}())
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	}
	acceptLang := strings.TrimSpace(r.Header.Get("Accept-Language"))
	if acceptLang == "" {
		acceptLang = "zh-CN,zh;q=0.9,en;q=0.8"
	}
	req.Header.Set("Accept-Language", acceptLang)
	// Only forward the Referer when the browser actually sent one mapped to an
	// upstream page. A missing Referer (no-referrer fetch, worker requests,
	// direct navigation) must stay missing; inventing the target host as
	// Referer breaks signed CDN/media endpoints with 403 checks.
	referer := ""
	if ref := r.Header.Get("Referer"); ref != "" {
		if refUp, ok := mapProxyURLToUpstream(ref); ok {
			referer = refUp.String()
		}
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	} else {
		req.Header.Del("Referer")
	}
	if originHeader := strings.TrimSpace(r.Header.Get("Origin")); originHeader != "" && originHeader != "null" {
		origin := ""
		if ou, err := url.Parse(originHeader); err == nil && ou.Host != "" {
			if mapped, ok := parseProxyHost(ou.Host); ok {
				origin = mapped.Scheme + "://" + mapped.Host
			}
		}
		if origin == "" && referer != "" {
			if refURL, err := url.Parse(referer); err == nil && refURL.Host != "" && (refURL.Scheme == "http" || refURL.Scheme == "https") {
				origin = refURL.Scheme + "://" + refURL.Host
			}
		}
		if origin == "" {
			origin = upstream.Scheme + "://" + upstream.Host
		}
		req.Header.Set("Origin", origin)
	}
	// Present proxied iframe navigations as top-level document navigations to
	// upstream instead of cross-site iframe loads: anti-bot/embedding logic on
	// sites such as YouTube reacts very differently to Sec-Fetch-Site: cross-site.
	fetchDest := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Dest")))
	fetchMode := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode")))
	if !strings.HasPrefix(r.URL.Path, "/__anser/p/") && fetchMode == "navigate" &&
		(fetchDest == "document" || fetchDest == "iframe" || fetchDest == "frame" || fetchDest == "embed" || fetchDest == "object") {
		req.Header.Set("Sec-Fetch-Site", "none")
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		req.Header.Set("Sec-Fetch-Dest", "document")
		if r.Header.Get("Sec-Fetch-User") != "" {
			req.Header.Set("Sec-Fetch-User", "?1")
		}
	} else if strings.HasPrefix(r.URL.Path, "/__anser/p/") &&
		strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "same-origin") {
		site := "cross-site"
		if referer != "" {
			if refURL, refErr := url.Parse(referer); refErr == nil && refURL.Hostname() != "" {
				refHost := strings.ToLower(refURL.Hostname())
				upHost := strings.ToLower(upstream.Hostname())
				if refHost == upHost {
					site = "same-origin"
				} else if sameSiteHostname(refHost, upHost) {
					site = "same-site"
				}
			}
		}
		req.Header.Set("Sec-Fetch-Site", site)
	}
}

// sameSiteHostname is a lightweight eTLD+1-ish comparison good enough for
// Sec-Fetch-Site (handles youtube.com vs googlevideo.com as cross-site).
func sameSiteHostname(a, b string) bool {
	if a == b {
		return true
	}
	partsA := strings.Split(a, ".")
	partsB := strings.Split(b, ".")
	if len(partsA) < 2 || len(partsB) < 2 {
		return false
	}
	take := 2
	if len(partsA[len(partsA)-1]) == 2 && len(partsA) >= 3 && len(partsB) >= 3 {
		take = 3
	}
	lastA := strings.Join(partsA[len(partsA)-take:], ".")
	lastB := strings.Join(partsB[len(partsB)-take:], ".")
	return lastA == lastB
}

func isWebSocketUpgrade(r *http.Request) bool {
	if r == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket")
}

func dialUpstreamRaw(ctx context.Context, upstream *url.URL) (net.Conn, error) {
	host := upstream.Hostname()
	port := upstream.Port()
	if port == "" {
		if strings.EqualFold(upstream.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(upstream.Scheme, "https") {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: host, NextProtos: []string{"http/1.1"}})
		hsCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		if err := tlsConn.HandshakeContext(hsCtx); err != nil {
			_ = conn.Close()
			return nil, err
		}
		return tlsConn, nil
	}
	return conn, nil
}

func writeWSResponseHead(conn net.Conn, resp *http.Response) error {
	status := resp.Status
	if status == "" {
		status = http.StatusText(resp.StatusCode)
	}
	var b strings.Builder
	b.WriteString("HTTP/1.1 ")
	b.WriteString(status)
	b.WriteString("\r\n")
	for k, vals := range resp.Header {
		lk := strings.ToLower(k)
		if lk == "set-cookie" || lk == "set-cookie2" || lk == "content-length" || lk == "transfer-encoding" {
			continue
		}
		for _, v := range vals {
			b.WriteString(k)
			b.WriteString(": ")
			b.WriteString(v)
			b.WriteString("\r\n")
		}
	}
	b.WriteString("\r\n")
	_, err := io.WriteString(conn, b.String())
	return err
}

func handleWebProxyWebSocket(w http.ResponseWriter, r *http.Request, upstream *url.URL) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, upstream.String(), nil)
	if err != nil {
		http.Error(w, "bad websocket request", http.StatusBadRequest)
		return
	}
	// WebSocket handshake needs Connection/Upgrade; Sec-WebSocket-* headers
	// are already forwarded below by applyUpstreamRequestHeaders.
	for k, vals := range r.Header {
		lower := strings.ToLower(k)
		switch lower {
		case "connection", "upgrade":
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
	}
	applyUpstreamRequestHeaders(req, r, upstream)
	if webProxyCookieJar != nil {
		if cookie := webProxyCookieJar.CookieHeader(upstream, false); cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
	}
	upConn, err := dialUpstreamRaw(r.Context(), upstream)
	if err != nil {
		http.Error(w, "upstream websocket failed", http.StatusBadGateway)
		return
	}
	if err := req.Write(upConn); err != nil {
		_ = upConn.Close()
		http.Error(w, "upstream websocket failed", http.StatusBadGateway)
		return
	}
	br := bufio.NewReader(upConn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		_ = upConn.Close()
		http.Error(w, "upstream websocket failed", http.StatusBadGateway)
		return
	}
	if webProxyCookieJar != nil && len(resp.Cookies()) > 0 {
		webProxyCookieJar.SetCookies(upstream, resp.Cookies())
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer upConn.Close()
		skip := map[string]bool{
			"connection": true, "keep-alive": true, "proxy-authenticate": true,
			"proxy-authorization": true, "te": true, "trailer": true,
			"transfer-encoding": true, "upgrade": true, "set-cookie": true,
			"set-cookie2": true, "location": true,
		}
		for k, vals := range resp.Header {
			if skip[strings.ToLower(k)] {
				continue
			}
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		if loc := resp.Header.Get("Location"); loc != "" {
			if lu, err := url.Parse(loc); err == nil {
				if rewritten := rewriteProxyLocation(r.URL.Path, r, upstream, upstream.ResolveReference(lu)); rewritten != "" {
					w.Header().Set("Location", rewritten)
				} else {
					w.Header().Set("Location", loc)
				}
			}
		}
		w.WriteHeader(resp.StatusCode)
		copyProxyBody(w, resp.Body)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = upConn.Close()
		http.Error(w, "websocket hijack unavailable", http.StatusInternalServerError)
		return
	}
	clientConn, clientRW, err := hj.Hijack()
	if err != nil {
		_ = upConn.Close()
		return
	}
	if err := writeWSResponseHead(clientConn, resp); err != nil {
		_ = clientConn.Close()
		_ = upConn.Close()
		return
	}
	_ = clientConn.SetDeadline(time.Time{})
	_ = upConn.SetDeadline(time.Time{})
	// Tunnel raw WebSocket frames (including permessage-deflate) untouched.
	// clientRW.Reader may already hold bytes sent eagerly after the handshake;
	// br may already hold early upstream frames.
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upConn, clientRW.Reader)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(clientConn, br)
		done <- struct{}{}
	}()
	<-done
	_ = clientConn.Close()
	_ = upConn.Close()
}

// sameOriginProxyPath routes a cross-origin upstream URL through the current
// per-site proxy origin under /__anser/p/<scheme>/<host>/<path>.
func sameOriginProxyPath(u *url.URL) string {
	if u == nil || u.Host == "" {
		return ""
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	s := "/__anser/p/" + u.Scheme + "/" + u.Host + path
	if u.RawQuery != "" {
		s += "?" + u.RawQuery
	}
	if frag := u.EscapedFragment(); frag != "" {
		s += "#" + frag
	}
	return s
}

// Rewrites CSS url(...) references (images, fonts, backgrounds) to go through
// the proxy so hotlink protection and CORS behave like the original page.
func proxyCSSRef(raw string, upstream *url.URL) (string, bool) {
	v := strings.TrimSpace(html.UnescapeString(raw))
	lower := strings.ToLower(v)
	if v == "" || strings.HasPrefix(v, "#") || strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "blob:") {
		return "", false
	}
	ref, err := url.Parse(v)
	if err != nil {
		return "", false
	}
	resolved := upstream.ResolveReference(ref)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return "", false
	}
	proxied := sameOriginProxyPath(resolved)
	if proxied == "" {
		return "", false
	}
	return proxied, true
}

func cssQuotedURL(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	v = strings.ReplaceAll(v, "\r", "")
	v = strings.ReplaceAll(v, "\n", "")
	return `"` + v + `"`
}

// Rewrites CSS url(...) references (images, fonts, backgrounds) to go through
// the proxy so hotlink protection and CORS behave like the original page.
// Keep the url(...) wrapper intact: dropping it turns every declaration that
// references an image/font into invalid CSS and silently loses the asset.
func rewriteProxyCSS(doc string, upstream *url.URL) string {
	doc = proxyCSSURLRe.ReplaceAllStringFunc(doc, func(m string) string {
		sm := proxyCSSURLRe.FindStringSubmatch(m)
		if len(sm) < 4 {
			return m
		}
		raw := sm[1]
		if raw == "" {
			raw = sm[2]
		}
		if raw == "" {
			raw = sm[3]
		}
		proxied, ok := proxyCSSRef(raw, upstream)
		if !ok {
			return m
		}
		return "url(" + cssQuotedURL(proxied) + ")"
	})
	doc = proxyCSSImportRe.ReplaceAllStringFunc(doc, func(m string) string {
		sm := proxyCSSImportRe.FindStringSubmatch(m)
		if len(sm) < 5 {
			return m
		}
		proxied, ok := proxyCSSRef(sm[3], upstream)
		if !ok {
			return m
		}
		return sm[1] + cssQuotedURL(proxied)
	})
	return doc
}

// Runs before page scripts: routes cross-origin fetch/XHR calls through the
// local proxy as well, so proxied single-page apps (e.g. Bilibili) keep working.
const proxyHeadPatchScript = `<script>(function(){try{
var ORIGIN=typeof window.__anserOrigin==="string"?window.__anserOrigin:"";
var proxyOrigin=location.origin;
try{
  var ANSER_B32="abcdefghijklmnopqrstuvwxyz234567";
function anserBase32Decode(str){
  var clean=String(str||"").toLowerCase().replace(/[^a-z2-7]/g,"");
  var bits=0,val=0,out="";
  for(var i=0;i<clean.length;i++){
    var idx=ANSER_B32.indexOf(clean.charAt(i));if(idx<0)continue;
    val=(val<<5)|idx;bits+=5;
    if(bits>=8){out+=String.fromCharCode((val>>>(bits-8))&255);bits-=8}
  }
  return out;
}
function mapProxyReferrer(raw){
  try{
    if(!raw)return raw;
    var u=new URL(raw);
    var host=u.hostname.toLowerCase();
    if(host.slice(-10)===".localhost"&&host!=="localhost"){
      var origin=anserBase32Decode(host.slice(0,-10).replace(/\./g,""));
      if(/^https?:\/\/[^\/]+$/i.test(origin))return origin+u.pathname+u.search+u.hash;
    }
  }catch(e){}
  return raw;
}
var refDesc=Object.getOwnPropertyDescriptor(Document.prototype,"referrer");
  if(refDesc&&refDesc.get){
    Object.defineProperty(Document.prototype,"referrer",{configurable:true,enumerable:refDesc.enumerable,get:function(){
      var r=refDesc.get.call(this);
      return mapProxyReferrer(r);
    }});
  }
}catch(e){}
function pageUpstream(){try{return (ORIGIN||proxyOrigin)+location.pathname+location.search+location.hash}catch(e){return ORIGIN||proxyOrigin}}
function upstreamBase(){
  try{
    var b=document.baseURI||location.href;
    var bu=new URL(b);
    if(ORIGIN&&bu.origin===ORIGIN)return b;
    if(bu.hostname&&bu.hostname.toLowerCase().slice(-10)===".localhost"){
      return (ORIGIN||bu.origin)+bu.pathname+bu.search;
    }
    if(bu.origin===location.origin){
      return (ORIGIN||proxyOrigin)+bu.pathname+bu.search;
    }
    return b;
  }catch(e){return ORIGIN?(ORIGIN+location.pathname+location.search):location.href}
}
var ANSER_B32="abcdefghijklmnopqrstuvwxyz234567";
function anserBase32(str){
  var bytes;
  try{bytes=new TextEncoder().encode(str)}catch(e){
    str=unescape(encodeURIComponent(str));bytes=[];
    for(var bi=0;bi<str.length;bi++)bytes.push(str.charCodeAt(bi)&255);
  }
  var bits=0,val=0,out="";
  for(var i=0;i<bytes.length;i++){
    val=(val<<8)|bytes[i];bits+=8;
    while(bits>=5){out+=ANSER_B32[(val>>>(bits-5))&31];bits-=5}
  }
  if(bits>0)out+=ANSER_B32[(val<<(5-bits))&31];
  return out;
}
function anserProxyOriginOfHost(host){
  try{
    var h=String(host||"").toLowerCase().replace(/\.$/,"");
    if(h.length<=10||h.slice(-10)!==".localhost")return "";
    var clean=h.slice(0,-10).replace(/\./g,"").replace(/[^a-z2-7]/g,"");
    var bits=0,val=0,out="";
    for(var i=0;i<clean.length;i++){
      var idx=ANSER_B32.indexOf(clean.charAt(i));if(idx<0)continue;
      val=(val<<5)|idx;bits+=5;
      if(bits>=8){out+=String.fromCharCode((val>>>(bits-8))&255);bits-=8}
    }
    return /^https?:\/\/[^\/]+$/i.test(out)?out:"";
  }catch(e){return ""}
}
function anserUpstreamFromLocalProxyURL(u){
  try{
    var origin=anserProxyOriginOfHost(u.hostname);
    if(!origin)return null;
    return new URL(u.pathname+u.search+u.hash,origin);
  }catch(e){return null}
}
function siteProxyUrl(raw){
  try{
    if(raw===undefined||raw===null)return raw;
    var s=String(raw);
    if(!s||s.charAt(0)==="#")return raw;
    var lower=s.toLowerCase();
    if(lower.indexOf("data:")===0||lower.indexOf("blob:")===0||lower.indexOf("javascript:")===0||lower.indexOf("mailto:")===0||lower.indexOf("tel:")===0||lower.indexOf("about:")===0)return raw;
    if(s.indexOf("/__anser/")===0)return s;
    var u=new URL(s,upstreamBase());
    if(u.protocol!=="http:"&&u.protocol!=="https:")return raw;
    var decoded=anserUpstreamFromLocalProxyURL(u);
    if(decoded)u=decoded;
    var host=u.hostname.toLowerCase();
    if(host==="localhost"||host==="127.0.0.1"||host.slice(-10)===".localhost")return s;
    var token=anserBase32(u.protocol+"//"+u.host);
    var labels=[];for(var li=0;li<token.length;li+=60)labels.push(token.slice(li,li+60));
    var port=location.port?":"+location.port:"";
    return location.protocol+"//"+labels.join(".")+".localhost"+port+u.pathname+u.search+u.hash;
  }catch(e){return raw}
}
function toProxy(raw){
  try{
    if(raw===undefined||raw===null)return raw;
    var s=String(raw);
    if(s===""||s.charAt(0)==="#")return raw;
    if(s.indexOf("/__anser/")===0)return s;
    var lower=s.toLowerCase();
    if(lower.indexOf("data:")===0||lower.indexOf("blob:")===0||lower.indexOf("javascript:")===0||lower.indexOf("mailto:")===0||lower.indexOf("tel:")===0)return raw;
    if(s.indexOf(proxyOrigin+"/")===0)return s;
    var base=upstreamBase();
    var u=new URL(s,base);
    if(u.protocol!=="http:"&&u.protocol!=="https:")return raw;
    var decoded=anserUpstreamFromLocalProxyURL(u);
    if(decoded)u=decoded;
    if(ORIGIN&&u.origin===ORIGIN)return u.pathname+u.search+u.hash;
    if(u.origin===proxyOrigin)return s;
    return "/__anser/p/"+u.protocol.slice(0,-1)+"/"+u.host+u.pathname+u.search+u.hash;
  }catch(e){return raw}
}
(function(){
  // Capture the native fetch before page scripts (baxia, itrace, etc.) wrap it.
  var nativeFetch=typeof window.fetch==="function"?window.fetch.bind(window):null;
  var cookies={};
  var cookieSyncedAt=0;
  var cookieSyncPending=false;
  var cookieSeq=0;
  var cookieWriteSeq={};
  var cookieWriteAt={};
  var cookiePostChain=typeof Promise!=="undefined"?Promise.resolve():null;
  function parseCookies(str){var out={};String(str||"").split(";").forEach(function(part){var p=part.trim();if(!p)return;var eq=p.indexOf("=");if(eq>0)out[p.slice(0,eq).trim()]=p.slice(eq+1).trim();});return out;}
  cookies=parseCookies(typeof window.__anserCookieSeed==="string"?window.__anserCookieSeed:"");
  function postCookie(value){
    if(!nativeFetch)return;
    var payload=JSON.stringify({base:pageUpstream(),cookie:value});
    var send=function(){
      try{
        return nativeFetch("/__anser/cookie",{method:"POST",headers:{"Content-Type":"application/json"},body:payload,credentials:"same-origin",keepalive:true}).catch(function(){});
      }catch(e){return Promise.resolve()}
    };
    if(cookiePostChain){cookiePostChain=cookiePostChain.then(send,send)}else{send()}
  }
  function applyServerCookies(text,startSeq){
    var next=parseCookies(text);
    var now=Date.now();
    for(var k in next){
      if(!Object.prototype.hasOwnProperty.call(next,k))continue;
      if((cookieWriteSeq[k]||0)>startSeq)continue;
      cookies[k]=next[k];
    }
    for(var k2 in cookies){
      if(!Object.prototype.hasOwnProperty.call(cookies,k2))continue;
      if(Object.prototype.hasOwnProperty.call(next,k2))continue;
      if((cookieWriteSeq[k2]||0)>startSeq)continue;
      if(now-(cookieWriteAt[k2]||0)<3000)continue;
      delete cookies[k2];
    }
  }
  function requestCookieSync(){
    if(!nativeFetch||cookieSyncPending)return;
    var now=Date.now();
    if(now-cookieSyncedAt<1500)return;
    cookieSyncPending=true;
    var startSeq=cookieSeq;
    try{
      nativeFetch("/__anser/cookies?base="+encodeURIComponent(pageUpstream()),{credentials:"same-origin",cache:"no-store"})
        .then(function(res){return res&&res.ok?res.text():null})
        .then(function(text){
          cookieSyncPending=false;
          cookieSyncedAt=Date.now();
          if(typeof text==="string")applyServerCookies(text,startSeq);
        })
        .catch(function(){cookieSyncPending=false;});
    }catch(e){cookieSyncPending=false;}
  }
  function cookieGet(){
    requestCookieSync();
    var out=[];for(var k in cookies){if(Object.prototype.hasOwnProperty.call(cookies,k))out.push(k+"="+cookies[k]);}return out.join("; ");
  }
  function cookieSet(v){
    var s=String(v||"");
    var first=s.split(";")[0];
    var eq=first.indexOf("=");
    if(eq<=0)return;
    var name=first.slice(0,eq).trim();
    var val=first.slice(eq+1).trim();
    if(!name)return;
    var lower=s.toLowerCase();
    var del=false;
    var ma=/max-age\s*=\s*(-?\d+)/.exec(lower);
    if(ma&&Number(ma[1])<=0)del=true;
    var em=/expires\s*=\s*([^;]+)/.exec(s);
    if(em){try{var t=Date.parse(em[1]);if(!isNaN(t)&&t<=Date.now())del=true;}catch(e){}}
    if(del)delete cookies[name];else cookies[name]=val;
    cookieSeq++;
    cookieWriteSeq[name]=cookieSeq;
    cookieWriteAt[name]=Date.now();
    postCookie(s);
    cookieSyncedAt=Date.now();
  }
  try{Object.defineProperty(Document.prototype,"cookie",{configurable:true,enumerable:true,get:cookieGet,set:cookieSet});}catch(e){try{Object.defineProperty(document,"cookie",{configurable:true,get:cookieGet,set:cookieSet});}catch(e2){}}
})();
function rewriteSrcset(v){
  try{
    var s=String(v||"");
    var out=[];var i=0;var n=s.length;
    while(i<n){
      while(i<n&&(s.charAt(i)===" "||s.charAt(i)==="\t"||s.charAt(i)==="\r"||s.charAt(i)==="\n"||s.charAt(i)===","))i++;
      if(i>=n)break;
      var urlStart=i;
      var isData=s.slice(i,i+5).toLowerCase()==="data:";
      if(isData){
        while(i<n&&!/\s/.test(s.charAt(i)))i++;
      }else{
        while(i<n&&!/[\s,]/.test(s.charAt(i)))i++;
      }
      var url=s.slice(urlStart,i);
      var descStart=i;
      while(i<n&&s.charAt(i)!==",")i++;
      var desc=s.slice(descStart,i);
      out.push((isData?url:toProxy(url))+desc);
      if(i<n&&s.charAt(i)===",")i++;
    }
    return out.join(", ");
  }catch(e){return v}
}
function patchProp(proto,name,transform){try{if(typeof proto==="undefined"||!proto)return;var d=Object.getOwnPropertyDescriptor(proto,name);if(!d||!d.set)return;Object.defineProperty(proto,name,{configurable:true,enumerable:d.enumerable,get:d.get,set:function(v){try{v=transform?transform(v):toProxy(v)}catch(e){}return d.set.call(this,v)}})}catch(e){}}
function requestInitForUrl(input,body){var o={method:input.method||"GET",headers:input.headers};try{if(input.mode)o.mode=input.mode;if(input.credentials)o.credentials=input.credentials;if(input.cache)o.cache=input.cache;if(input.redirect)o.redirect=input.redirect;if(input.referrer&&input.referrer!=="about:client")o.referrer=input.referrer;if(input.referrerPolicy)o.referrerPolicy=input.referrerPolicy;if(input.integrity)o.integrity=input.integrity;if(input.keepalive)o.keepalive=true;if(input.signal)o.signal=input.signal}catch(e){}if(body!==undefined&&body!==null){o.body=body;o.duplex="half"}return o}
var of=window.fetch;if(of){window.fetch=function(input,init){try{if(typeof input==="string"||input instanceof URL){var t=toProxy(String(input));if(t!==String(input))input=t}else if(input&&typeof input.url==="string"){var nu=toProxy(input.url);if(nu!==input.url){var method=String(input.method||"GET").toUpperCase();if(method==="GET"||method==="HEAD"||!input.body||input.bodyUsed){input=new Request(nu,requestInitForUrl(input,undefined))}else{var base=this;var src=input;try{var bodyClone=src.clone();input=new Request(nu,requestInitForUrl(src,bodyClone.body))}catch(cloneErr){return src.clone().arrayBuffer().then(function(buf){var rebuilt=new Request(nu,requestInitForUrl(src,buf));return of.call(base,rebuilt,init)})}}}}}catch(e){}return of.call(this,input,init)}}
var xo=XMLHttpRequest.prototype.open;XMLHttpRequest.prototype.open=function(method,url){try{arguments[1]=toProxy(url)}catch(e){}return xo.apply(this,arguments)};
if(navigator.sendBeacon){var sb=navigator.sendBeacon.bind(navigator);navigator.sendBeacon=function(url,data){try{url=toProxy(url)}catch(e){}return sb(url,data)}}
function toSocketURL(raw){
  try{
    if(raw===undefined||raw===null)return raw;
    var s=String(raw);
    if(!s)return raw;
    if(s.indexOf("/__anser/")===0)return (location.protocol==="https:"?"wss:":"ws:")+"//"+location.host+s;
    var localScheme=location.protocol==="https:"?"wss:":"ws:";
    var base=upstreamBase();
    var u=new URL(s,base);
    var proto=u.protocol;
    if(proto==="ws:")proto="http:";
    else if(proto==="wss:")proto="https:";
    if(proto!=="http:"&&proto!=="https:")return raw;
    var host=u.host;
    var path=u.pathname+u.search+u.hash;
    var decodedOrigin=anserProxyOriginOfHost(u.hostname);
    if(decodedOrigin){
      try{
        var du=new URL(path,decodedOrigin);
        proto=du.protocol;
        host=du.host;
        path=du.pathname+du.search+du.hash;
      }catch(e){}
    }
    if(ORIGIN&&(proto+"//"+host)===ORIGIN)return localScheme+"//"+location.host+path;
    if(host===location.host)return localScheme+"//"+location.host+path;
    return localScheme+"//"+location.host+"/__anser/p/"+(proto==="https:"?"https":"http")+"/"+host+path;
  }catch(e){return raw}
}
try{
  var NativeWS=window.WebSocket;
  if(NativeWS){
    var AnserWS=function(url,protocols){var target=toSocketURL(url);if(protocols===undefined)return new NativeWS(target);return new NativeWS(target,protocols)};
    AnserWS.prototype=NativeWS.prototype;
    try{Object.setPrototypeOf(AnserWS,NativeWS)}catch(e){}
    try{AnserWS.CONNECTING=NativeWS.CONNECTING;AnserWS.OPEN=NativeWS.OPEN;AnserWS.CLOSING=NativeWS.CLOSING;AnserWS.CLOSED=NativeWS.CLOSED}catch(e){}
    window.WebSocket=AnserWS;
  }
}catch(e){}
try{
  var NativeES=window.EventSource;
  if(NativeES){
    var AnserES=function(url,opts){var target=toProxy(url);if(opts===undefined)return new NativeES(target);return new NativeES(target,opts)};
    AnserES.prototype=NativeES.prototype;
    try{Object.setPrototypeOf(AnserES,NativeES)}catch(e){}
    try{AnserES.CONNECTING=NativeES.CONNECTING;AnserES.OPEN=NativeES.OPEN;AnserES.CLOSED=NativeES.CLOSED}catch(e){}
    window.EventSource=AnserES;
  }
}catch(e){}
try{
  var NativeWorker=window.Worker;
  if(NativeWorker){
    var AnserWorker=function(url,opts){var target=toProxy(url);if(opts===undefined)return new NativeWorker(target);return new NativeWorker(target,opts)};
    AnserWorker.prototype=NativeWorker.prototype;
    try{Object.setPrototypeOf(AnserWorker,NativeWorker)}catch(e){}
    window.Worker=AnserWorker;
  }
}catch(e){}
try{
  var swc=navigator.serviceWorker;
  if(swc&&swc.register){
    var nativeRegister=swc.register.bind(swc);
    swc.register=function(url,opts){try{url=toProxy(url)}catch(e){}return nativeRegister(url,opts)};
  }
}catch(e){}
try{window.__anserSiteProxyURL=siteProxyUrl;window.__anserUpstreamBaseURL=upstreamBase;window.__anserToProxyURL=toProxy}catch(e){}
patchProp(window.HTMLImageElement&&HTMLImageElement.prototype,"src");
patchProp(window.HTMLImageElement&&HTMLImageElement.prototype,"srcset",rewriteSrcset);
patchProp(window.HTMLSourceElement&&HTMLSourceElement.prototype,"src");
patchProp(window.HTMLSourceElement&&HTMLSourceElement.prototype,"srcset",rewriteSrcset);
patchProp(window.HTMLMediaElement&&HTMLMediaElement.prototype,"src");
patchProp(window.HTMLVideoElement&&HTMLVideoElement.prototype,"poster");
patchProp(window.HTMLLinkElement&&HTMLLinkElement.prototype,"href");
patchProp(window.HTMLLinkElement&&HTMLLinkElement.prototype,"imageSrcset",rewriteSrcset);
patchProp(window.HTMLScriptElement&&HTMLScriptElement.prototype,"src");
patchProp(window.HTMLTrackElement&&HTMLTrackElement.prototype,"src");
patchProp(window.HTMLIFrameElement&&HTMLIFrameElement.prototype,"src",siteProxyUrl);
patchProp(window.HTMLFrameElement&&HTMLFrameElement.prototype,"src",siteProxyUrl);
patchProp(window.HTMLObjectElement&&HTMLObjectElement.prototype,"data",siteProxyUrl);
patchProp(window.HTMLEmbedElement&&HTMLEmbedElement.prototype,"src",siteProxyUrl);
var sa=Element.prototype.setAttribute;Element.prototype.setAttribute=function(name,value){try{var n=String(name).toLowerCase();if(n==="src"){var t=this.tagName;if(t==="IMG"||t==="SOURCE"||t==="VIDEO"||t==="AUDIO"||t==="SCRIPT"||t==="TRACK")value=toProxy(value);else if(t==="IFRAME"||t==="FRAME"||t==="EMBED")value=siteProxyUrl(value)}else if(n==="data"&&this.tagName==="OBJECT"){value=siteProxyUrl(value)}else if(n==="poster"&&this.tagName==="VIDEO"){value=toProxy(value)}else if((n==="srcset"||n==="imagesrcset")&&(this.tagName==="IMG"||this.tagName==="SOURCE"||this.tagName==="LINK")){value=rewriteSrcset(value)}else if(n==="href"&&this.tagName==="LINK"){value=toProxy(value)}}catch(e){}return sa.call(this,name,value)};
var frozen=false,rafQ=[],rafNext=0,origRaf=window.requestAnimationFrame.bind(window),origCaf=window.cancelAnimationFrame.bind(window);
window.requestAnimationFrame=function(cb){if(!frozen)return origRaf(cb);var id=-(++rafNext);rafQ.push({id:id,cb:cb});return id};
window.cancelAnimationFrame=function(id){if(id<0){rafQ=rafQ.filter(function(x){return x.id!==id});return}return origCaf(id)};
var origSetTimeout=window.setTimeout.bind(window),origClearTimeout=window.clearTimeout.bind(window),origSetInterval=window.setInterval.bind(window),origClearInterval=window.clearInterval.bind(window);
var timerSeq=0,timers={};
function callTimerFn(fn,args){try{if(typeof fn==="function")fn.apply(window,args||[]);else{var f=new Function(String(fn));f.call(window)}}catch(e){}}
function stopNativeTimer(e){if(!e||!e.native)return;try{if(e.nativeInterval)origClearInterval(e.native);else origClearTimeout(e.native)}catch(_e){}e.native=0;e.nativeInterval=false}
function armTimer(id,e){
  e.started=Date.now();
  if(e.repeat){
    e.nativeInterval=false;
    e.native=origSetTimeout(function(){
      var cur=timers[id];if(!cur)return;
      cur.started=Date.now();
      callTimerFn(cur.fn,cur.args);
      if(!timers[id])return;
      cur.nativeInterval=true;
      cur.started=Date.now();
      cur.native=origSetInterval(function(){var now=timers[id];if(!now)return;now.started=Date.now();callTimerFn(now.fn,now.args)},cur.period);
    },e.wait);
  } else {
    e.nativeInterval=false;
    e.native=origSetTimeout(function(){var cur=timers[id];if(!cur)return;delete timers[id];callTimerFn(cur.fn,cur.args)},e.wait);
  }
}
function addTimer(repeat,fn,delay,args){
  var id=++timerSeq;var d=Math.max(0,Number(delay)||0);
  var e={fn:fn,args:args||[],wait:d,period:d,repeat:repeat,started:Date.now(),native:0,nativeInterval:false};
  timers[id]=e;
  if(!frozen)armTimer(id,e);
  return id;
}
window.setTimeout=function(fn,delay){return addTimer(false,fn,delay,Array.prototype.slice.call(arguments,2))};
window.setInterval=function(fn,delay){return addTimer(true,fn,delay,Array.prototype.slice.call(arguments,2))};
window.clearTimeout=function(id){var e=timers[id];if(!e)return origClearTimeout(id);stopNativeTimer(e);delete timers[id];};
window.clearInterval=function(id){var e=timers[id];if(!e)return origClearInterval(id);stopNativeTimer(e);delete timers[id];};
function freezeTimers(){var now=Date.now();for(var id in timers){if(!Object.prototype.hasOwnProperty.call(timers,id))continue;var e=timers[id];if(!e.native)continue;var span=e.nativeInterval?e.period:e.wait;stopNativeTimer(e);e.wait=Math.max(0,span-(now-e.started));}}
function resumeTimers(){for(var id in timers){if(!Object.prototype.hasOwnProperty.call(timers,id))continue;var e=timers[id];if(e.native)continue;armTimer(id,e);}}
var ricQ=[],ricNext=0,origRIC=window.requestIdleCallback?window.requestIdleCallback.bind(window):null,origCIC=window.cancelIdleCallback?window.cancelIdleCallback.bind(window):null;
if(origRIC){
  window.requestIdleCallback=function(cb,opts){if(!frozen)return origRIC(cb,opts);var id=-(++ricNext);ricQ.push({id:id,cb:cb,opts:opts});return id};
  window.cancelIdleCallback=function(id){if(id<0){ricQ=ricQ.filter(function(x){return x.id!==id});return}if(origCIC)return origCIC(id)};
}
var pausedMedia=[],pausedAnimations=[],frozenStyle=document.createElement("style");frozenStyle.textContent="html.anser-web-frozen *,html.anser-web-frozen *::before,html.anser-web-frozen *::after{animation-play-state:paused!important;transition:none!important;scroll-behavior:auto!important}";try{(document.head||document.documentElement).appendChild(frozenStyle)}catch(e){}
var themeStyle=document.createElement("style");
themeStyle.textContent=[
"html.anser-theme{color-scheme:light}",
"html.anser-theme.anser-dark{color-scheme:dark}",
"html.anser-theme::-webkit-scrollbar,html.anser-theme *::-webkit-scrollbar{width:10px !important;height:10px !important}",
"html.anser-theme::-webkit-scrollbar-track,html.anser-theme *::-webkit-scrollbar-track{background-color:transparent !important}",
"html.anser-theme::-webkit-scrollbar-thumb,html.anser-theme *::-webkit-scrollbar-thumb{border:2px solid transparent !important;border-radius:999px !important;background-color:rgba(71,85,105,.38) !important;background-clip:content-box !important}",
"html.anser-theme::-webkit-scrollbar-thumb:hover,html.anser-theme *::-webkit-scrollbar-thumb:hover{background-color:rgba(71,85,105,.56) !important}",
"html.anser-theme::-webkit-scrollbar-thumb:active,html.anser-theme *::-webkit-scrollbar-thumb:active{background-color:rgba(71,85,105,.7) !important}",
"html.anser-theme::-webkit-scrollbar-track,html.anser-theme body::-webkit-scrollbar-track{background-color:#eef1f4 !important}",
"html.anser-theme::-webkit-scrollbar-corner,html.anser-theme *::-webkit-scrollbar-corner{background-color:transparent !important}",
"html.anser-theme::-webkit-scrollbar-corner,html.anser-theme body::-webkit-scrollbar-corner{background-color:#eef1f4 !important}",
"html.anser-theme.anser-dark::-webkit-scrollbar-track,html.anser-theme.anser-dark *::-webkit-scrollbar-track{background-color:transparent !important}",
"html.anser-theme.anser-dark::-webkit-scrollbar-thumb,html.anser-theme.anser-dark *::-webkit-scrollbar-thumb{background-color:rgba(203,213,225,.36) !important}",
"html.anser-theme.anser-dark::-webkit-scrollbar-thumb:hover,html.anser-theme.anser-dark *::-webkit-scrollbar-thumb:hover{background-color:rgba(203,213,225,.56) !important}",
"html.anser-theme.anser-dark::-webkit-scrollbar-thumb:active,html.anser-theme.anser-dark *::-webkit-scrollbar-thumb:active{background-color:rgba(203,213,225,.7) !important}",
"html.anser-theme.anser-dark::-webkit-scrollbar-corner,html.anser-theme.anser-dark body::-webkit-scrollbar-corner{background-color:#0b0d11 !important}"
].join("");
try{(document.head||document.documentElement).appendChild(themeStyle)}catch(e){}
function setTheme(d){try{var el=document.documentElement;el.classList.add("anser-theme");el.classList.toggle("anser-dark",!!d);el.style.colorScheme=d?"dark":"light"}catch(e){}}
function setFrozen(v){try{v=!!v;if(v===frozen)return;frozen=v;if(v){document.documentElement.classList.add("anser-web-frozen");freezeTimers();try{if(document.getAnimations){var an=document.getAnimations();for(var ai=0;ai<an.length;ai++){var a=an[ai];try{if(a.playState==="running"){pausedAnimations.push(a);a.pause()}}catch(e){}}}}catch(e){}var ms=document.querySelectorAll("video,audio");for(var i=0;i<ms.length;i++){var m=ms[i];try{if(!m.paused){pausedMedia.push(m);m.pause()}}catch(e){}}}else{document.documentElement.classList.remove("anser-web-frozen");resumeTimers();var pa=pausedAnimations;pausedAnimations=[];for(var pi=0;pi<pa.length;pi++){try{pa[pi].play()}catch(e){}}var pm=pausedMedia;pausedMedia=[];for(var j=0;j<pm.length;j++){try{pm[j].play().catch(function(){})}catch(e){}}var q=rafQ;rafQ=[];for(var k=0;k<q.length;k++){origRaf(q[k].cb)}var rq=ricQ;ricQ=[];for(var ri=0;ri<rq.length;ri++){if(origRIC)origRIC(rq[ri].cb,rq[ri].opts)}}}catch(e){}}
function forwardAnserMessage(d){try{var fs=document.querySelectorAll("iframe,frame");for(var i=0;i<fs.length;i++){try{var w=fs[i].contentWindow;if(w)w.postMessage(d,"*")}catch(e){}}}catch(e){}}
window.addEventListener("message",function(e){try{if(e.source!==window.parent||!e.data||typeof e.data!=="object")return;if(e.data.type==="anser-web-sleep"){setFrozen(e.data.frozen);forwardAnserMessage(e.data)}else if(e.data.type==="anser-web-theme"){setTheme(e.data.dark);forwardAnserMessage(e.data)}}catch(e){}});
try{Object.defineProperty(window,"__anserUpstreamBase",{configurable:true,get:function(){return upstreamBase()}})}catch(e){}
if(window.parent===window.top){try{window.parent.postMessage({type:"anser-web-bridge-ready"},"*")}catch(e){}}
}catch(e){}})();</script>`

// Canvas nodes live inside a CSS-transformed stage (translate + scale). Chromium
// miscalculates the position of native <select> popups inside transformed
// iframes, so the dropdown appears offset from the select. This injected patch
// replaces the native popup with an iframe-local menu whose fixed coordinates
// scale and move with the page.
const proxySelectPatchScript = `<script>(function(){
function parseRGB(s){
  var m=/rgba?\(\s*([\d.]+)[,\s]+([\d.]+)[,\s]+([\d.]+)(?:[,\s/]+([\d.]+))?\s*\)/.exec(String(s||""));
  if(!m)return null;
  return {r:+m[1],g:+m[2],b:+m[3],a:m[4]===undefined?1:+m[4]};
}
function cssLum(p){return 0.299*p.r+0.587*p.g+0.114*p.b;}
var selMenu=null,selAnchor=null,selEntries=[],selActive=-1,selStyleDone=false,selType="",selTypeAt=0;
function ensureSelStyle(){
  if(selStyleDone)return;
  selStyleDone=true;
  try{
    var cs=document.createElement("style");
    cs.textContent=".anser-select-menu{position:fixed;z-index:2147483647;box-sizing:border-box;min-width:80px;max-width:calc(100vw - 16px);max-height:min(320px,calc(100vh - 16px));overflow-y:auto;overflow-x:hidden;margin:0;padding:4px;border-radius:8px;border:1px solid var(--anser-select-border,rgba(0,0,0,.14));background:var(--anser-select-bg,#fff);color:var(--anser-select-fg,#111);box-shadow:0 8px 24px rgba(0,0,0,.22),0 2px 6px rgba(0,0,0,.12);text-align:left;line-height:1.35;cursor:default;user-select:none;-webkit-user-select:none;scrollbar-width:thin}.anser-select-menu__group{padding:5px 8px 3px;font-size:11px;font-weight:600;opacity:.55;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}.anser-select-menu__opt{padding:6px 10px;border-radius:5px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;cursor:pointer}.anser-select-menu__opt[data-active='true']{background:var(--anser-select-hover,rgba(0,0,0,.06))}.anser-select-menu__opt[data-selected='true']{background:var(--anser-select-selected,rgba(56,189,248,.14));font-weight:600}.anser-select-menu__opt[data-selected='true'][data-active='true']{background:var(--anser-select-selected-active,rgba(56,189,248,.24))}.anser-select-menu__opt[aria-disabled='true']{opacity:.45;cursor:default}";
    (document.head||document.documentElement).appendChild(cs);
  }catch(e){}
}
function closeSelectMenu(){
  try{if(selMenu&&selMenu.parentNode)selMenu.parentNode.removeChild(selMenu)}catch(e){}
  selMenu=null;selAnchor=null;selEntries=[];selActive=-1;selType="";
}
function setSelectActive(pos,scroll){
  if(!selMenu||pos<0||pos>=selEntries.length)return;
  selActive=pos;
  for(var i=0;i<selEntries.length;i++){
    if(i===pos)selEntries[i].row.setAttribute("data-active","true");
    else selEntries[i].row.removeAttribute("data-active");
  }
  if(scroll){
    var row=selEntries[pos].row,mr=selMenu.getBoundingClientRect(),rr=row.getBoundingClientRect();
    if(rr.top<mr.top+4)selMenu.scrollTop-=(mr.top+4-rr.top);
    else if(rr.bottom>mr.bottom-4)selMenu.scrollTop+=(rr.bottom-(mr.bottom-4));
  }
}
function moveSelectActive(delta){
  if(!selMenu||!selEntries.length)return;
  var n=selEntries.length,pos=selActive;
  if(pos<0)pos=delta>0?-1:n;
  for(var c=0;c<n;c++){
    pos=(pos+delta)%n;
    if(pos<0)pos+=n;
    if(!selEntries[pos].disabled){setSelectActive(pos,true);return}
  }
}
function jumpSelectActive(end){
  if(!selMenu||!selEntries.length)return;
  var n=selEntries.length;
  if(end){for(var i=n-1;i>=0;i--)if(!selEntries[i].disabled){setSelectActive(i,true);return}}
  else{for(var j=0;j<n;j++)if(!selEntries[j].disabled){setSelectActive(j,true);return}}
}
function chooseSelectEntry(pos){
  if(!selAnchor||pos<0||pos>=selEntries.length)return;
  var entry=selEntries[pos];
  if(entry.disabled)return;
  var sel=selAnchor;
  var changed=sel.selectedIndex!==entry.index;
  sel.selectedIndex=entry.index;
  if(changed){
    try{sel.dispatchEvent(new Event("input",{bubbles:true}))}catch(e){}
    try{sel.dispatchEvent(new Event("change",{bubbles:true}))}catch(e){}
  }
  closeSelectMenu();
  try{sel.focus({preventScroll:true})}catch(e){}
}
function placeSelectMenu(){
  if(!selMenu||!selAnchor)return;
  if(!selAnchor.isConnected){closeSelectMenu();return}
  var r=selAnchor.getBoundingClientRect();
  var vw=window.innerWidth||document.documentElement.clientWidth||800;
  var vh=window.innerHeight||document.documentElement.clientHeight||600;
  selMenu.style.minWidth=Math.max(72,r.width)+"px";
  selMenu.style.maxWidth=Math.max(120,vw-16)+"px";
  var mw=selMenu.offsetWidth,mh=selMenu.offsetHeight;
  var left=Math.min(Math.max(8,r.left),Math.max(8,vw-mw-8));
  var top=r.bottom+4;
  if(top+mh>vh-8&&r.top-mh-4>=8)top=r.top-mh-4;
  top=Math.max(8,Math.min(top,vh-mh-8));
  selMenu.style.left=left+"px";
  selMenu.style.top=top+"px";
}
function openSelectMenu(sel,viaKey){
  closeSelectMenu();
  ensureSelStyle();
  var cs=getComputedStyle(sel);
  var fg=cs.color||"#111";
  var bg="";
  var pel=sel;
  while(pel&&pel.nodeType===1){
    var bc=getComputedStyle(pel).backgroundColor;
    var bp=parseRGB(bc);
    if(bp&&bp.a>=0.85){bg=bc;break}
    pel=pel.parentElement;
  }
  var fp=parseRGB(fg);
  var dark=false;
  if(fp&&fp.a>0.2)dark=cssLum(fp)<128;
  else if(bg){var bpc=parseRGB(bg);dark=!!bpc&&cssLum(bpc)<128}
  else dark=document.documentElement.classList.contains("anser-dark")||/dark/i.test(getComputedStyle(document.documentElement).colorScheme||"");
  if(!bg)bg=dark?"#161b22":"#ffffff";
  if(!fg||fg==="rgba(0, 0, 0, 0)")fg=dark?"#e6edf3":"#111827";
  var menu=document.createElement("div");
  menu.className="anser-select-menu";
  menu.setAttribute("role","listbox");
  menu.style.position="fixed";
  menu.style.zIndex="2147483647";
  menu.style.visibility="hidden";
  menu.style.setProperty("--anser-select-bg",bg);
  menu.style.setProperty("--anser-select-fg",fg);
  menu.style.setProperty("--anser-select-border",dark?"rgba(255,255,255,.22)":"rgba(0,0,0,.14)");
  menu.style.setProperty("--anser-select-hover",dark?"rgba(255,255,255,.12)":"rgba(0,0,0,.06)");
  menu.style.setProperty("--anser-select-selected",dark?"rgba(56,189,248,.22)":"rgba(56,189,248,.14)");
  menu.style.setProperty("--anser-select-selected-active",dark?"rgba(56,189,248,.34)":"rgba(56,189,248,.24)");
  menu.style.fontFamily=cs.fontFamily;
  menu.style.fontSize=cs.fontSize;
  menu.style.fontWeight=cs.fontWeight;
  menu.style.direction=cs.direction;
  menu.style.textAlign=cs.textAlign==="right"?"right":"left";
  var entries=[];
  var groupLabel=null;
  var active=-1;
  for(var i=0;i<sel.options.length;i++){
    var opt=sel.options[i];
    if(opt.hidden)continue;
    var parent=opt.parentNode;
    if(parent&&parent.tagName==="OPTGROUP"){
      if(parent.hidden)continue;
      var gl=parent.label||"";
      if(gl&&gl!==groupLabel){
        groupLabel=gl;
        var gh=document.createElement("div");
        gh.className="anser-select-menu__group";
        gh.setAttribute("role","presentation");
        gh.textContent=gl;
        menu.appendChild(gh);
      }
    }
    var row=document.createElement("div");
    var pos=entries.length;
    row.className="anser-select-menu__opt";
    row.setAttribute("role","option");
    row.setAttribute("data-pos",String(pos));
    row.textContent=opt.label||opt.textContent||opt.value||"";
    if(opt.disabled)row.setAttribute("aria-disabled","true");
    if(i===sel.selectedIndex)row.setAttribute("data-selected","true");
    row.addEventListener("pointerenter",function(){
      var p=Number(this.getAttribute("data-pos"));
      if(selEntries[p]&&!selEntries[p].disabled)setSelectActive(p,false);
    });
    row.addEventListener("mousedown",function(ev){ev.preventDefault();ev.stopPropagation()});
    row.addEventListener("click",function(ev){
      ev.preventDefault();ev.stopPropagation();
      chooseSelectEntry(Number(this.getAttribute("data-pos")));
    });
    menu.appendChild(row);
    entries.push({row:row,index:i,disabled:!!opt.disabled});
    if(i===sel.selectedIndex&&active<0)active=pos;
  }
  if(active<0){
    for(var a=0;a<entries.length;a++)if(!entries[a].disabled){active=a;break}
  }
  if(active<0){closeSelectMenu();try{sel.focus({preventScroll:true})}catch(e){}return}
  document.documentElement.appendChild(menu);
  selMenu=menu;selAnchor=sel;selEntries=entries;selActive=-1;
  placeSelectMenu();
  menu.style.visibility="visible";
  setSelectActive(active,true);
  if(!viaKey){try{sel.focus({preventScroll:true})}catch(e){}}
}
document.addEventListener("mousedown",function(ev){
  try{
    var t=ev.target;
    if(selMenu&&t&&selMenu.contains(t))return;
    if(ev.button!==0){if(selMenu)closeSelectMenu();return}
    var sel=t&&t.closest?t.closest("select"):null;
    if(sel&&sel.tagName==="SELECT"&&!sel.disabled&&!sel.multiple&&sel.size<=1){
      ev.preventDefault();
      if(selMenu&&selAnchor===sel){closeSelectMenu();return}
      openSelectMenu(sel,false);
      return;
    }
    if(selMenu)closeSelectMenu();
  }catch(e){}
},true);
document.addEventListener("keydown",function(ev){
  try{
    var k=ev.key;
    if(selMenu){
      if(k==="Escape"){
        ev.preventDefault();closeSelectMenu();
        try{if(selAnchor)selAnchor.focus({preventScroll:true})}catch(e){}
        return;
      }
      if(k==="Tab"){closeSelectMenu();return}
      if(k==="ArrowDown"||k==="ArrowUp"||k==="Home"||k==="End"||k==="Enter"||k===" "){
        ev.preventDefault();
        if(k==="ArrowDown")moveSelectActive(1);
        else if(k==="ArrowUp")moveSelectActive(-1);
        else if(k==="Home")jumpSelectActive(false);
        else if(k==="End")jumpSelectActive(true);
        else chooseSelectEntry(selActive);
        return;
      }
      if(k&&k.length===1&&!ev.ctrlKey&&!ev.metaKey&&!ev.altKey){
        ev.preventDefault();
        var now=Date.now();
        if(now-selTypeAt>700)selType="";
        selTypeAt=now;selType+=k.toLowerCase();
        for(var i=0;i<selEntries.length;i++){
          var e=selEntries[i];
          if(!e.disabled&&String(e.row.textContent||"").toLowerCase().indexOf(selType)===0){setSelectActive(i,true);break}
        }
      }
      return;
    }
    var t=ev.target;
    if(t&&t.tagName==="SELECT"&&!t.disabled&&!t.multiple&&t.size<=1){
      if(k===" "||k==="Enter"||k==="ArrowDown"||k==="ArrowUp"||(ev.altKey&&k==="ArrowDown")){
        ev.preventDefault();openSelectMenu(t,true);
      }
    }
  }catch(e){}
},true);
window.addEventListener("scroll",function(){
  try{if(selMenu){if(selAnchor&&selAnchor.isConnected)placeSelectMenu();else closeSelectMenu()}}catch(e){}
},true);
window.addEventListener("resize",function(){
  try{if(selMenu){if(selAnchor&&selAnchor.isConnected)placeSelectMenu();else closeSelectMenu()}}catch(e){}
},true);
window.addEventListener("blur",function(){try{closeSelectMenu()}catch(e){}});
})();</script>`

// Injected into proxied pages so the canvas can follow navigations (links,
// forms, location changes) inside the iframe and route target=_blank / window.open
// to tabs in the web group instead of native popup windows.
const proxyBridgeScript = `<script>(function(){
var ORIGIN=typeof window.__anserOrigin==="string"?window.__anserOrigin:"";
var proxyOrigin=location.origin;
function currentUpstream(){try{return (ORIGIN||proxyOrigin)+location.pathname+location.search+location.hash}catch(e){return ORIGIN||location.href}}
function bridgeBase(){
  try{
    if(typeof window.__anserUpstreamBaseURL==="function")return window.__anserUpstreamBaseURL();
    var b=document.baseURI||location.href;
    var bu=new URL(b);
    if(ORIGIN&&bu.origin===ORIGIN)return b;
    if(bu.hostname&&bu.hostname.toLowerCase().slice(-10)===".localhost")return (ORIGIN||bu.origin)+bu.pathname+bu.search;
    if(bu.origin===location.origin)return (ORIGIN||proxyOrigin)+bu.pathname+bu.search;
    return b;
  }catch(e){return currentUpstream()}
}
function resolveHref(raw){try{
  var s=String(raw||"");if(!s)return null;
  var base=bridgeBase();
  if(s.indexOf("//")===0){var o=new URL(base);s=o.protocol+s}
  return new URL(s,base);
}catch(e){return null}}
function upstreamOf(u){try{
  if(!u||(u.protocol!=="http:"&&u.protocol!=="https:"))return "";
  if(ORIGIN&&u.origin===ORIGIN)return u.href;
  if(u.origin===location.origin){
    var p=u.pathname;
    if(p.indexOf("/__anser/p/")===0){
      var rest=p.slice(11);var i=rest.indexOf("/");if(i<0)return "";
      var scheme=rest.slice(0,i);rest=rest.slice(i+1);
      var j=rest.indexOf("/");var host=j<0?rest:rest.slice(0,j);var path=j<0?"/":rest.slice(j);
      if(scheme!=="http"&&scheme!=="https")return "";
      return scheme+"://"+host+path+u.search+u.hash;
    }
    return (ORIGIN||proxyOrigin)+p+u.search+u.hash;
  }
  return u.href;
}catch(e){return ""}}
function anserPost(msg){try{if(window.parent===window.top)window.parent.postMessage(msg,"*")}catch(e){}}
function openTab(url){try{anserPost({type:"anser-web-open-tab",url:url})}catch(e){}}
function go(url){try{anserPost({type:"anser-web-navigate",url:url})}catch(e){}}
function currentFavicon(){try{var l=document.querySelector('link[rel~="icon"][href],link[rel="shortcut icon"][href],link[rel="apple-touch-icon"][href]');if(!l)return "";var href=l.getAttribute("href");if(!href)return "";return new URL(href,bridgeBase()).href}catch(e){return ""}}
function report(){try{var url=currentUpstream();if(!url)return;anserPost({type:"anser-web-navigate",url:url,title:document.title||"",favicon:currentFavicon(),loaded:true})}catch(e){}}
function sameSiteUpstream(up){try{return new URL(up).origin===(ORIGIN||proxyOrigin)}catch(e){return false}}
function findAnchor(ev){try{
  var path=ev&&ev.composedPath?ev.composedPath():null;
  if(path){for(var i=0;i<path.length;i++){var n=path[i];if(n&&n.tagName&&String(n.tagName).toUpperCase()==="A"&&(n.getAttribute&&n.getAttribute("href")||n.href))return n;}}
  var t=ev&&ev.target;return t&&t.closest?t.closest("a[href]"):null;
}catch(e){return null}}
function anchorTarget(a){try{return String((a&&(a.getAttribute("target")||a.target))||"").toLowerCase()}catch(e){return ""}}
function handleEscapeClick(ev,aux){try{
  if(ev.defaultPrevented)return false;
  var a=findAnchor(ev);if(!a||a.hasAttribute("download"))return false;
  var href=a.getAttribute("href")||"";if(!href||/^(javascript|mailto|tel):/i.test(href))return false;
  var u=resolveHref(href);if(!u)return false;
  var up=upstreamOf(u);if(!up)return false;
  var target=anchorTarget(a);
  if(aux||target==="_blank"){ev.preventDefault();ev.stopPropagation();openTab(up);return true}
  if(target==="_top"||target==="_parent"){ev.preventDefault();ev.stopPropagation();go(up);return true}
  if(!sameSiteUpstream(up)){ev.preventDefault();ev.stopPropagation();go(up);return true}
  return false;
}catch(e){return false}}
function handleLink(ev,aux){try{
  if(ev.defaultPrevented)return;
  var a=findAnchor(ev);
  if(!a||a.hasAttribute("download"))return;
  var href=a.getAttribute("href")||"";
  if(!href||/^(javascript|mailto|tel):/i.test(href))return;
  var u=resolveHref(href);if(!u)return;
  var up=upstreamOf(u);if(!up)return;
  var target=anchorTarget(a);
  if(aux||target==="_blank"){ev.preventDefault();openTab(up);return}
  if(target==="_top"||target==="_parent"){ev.preventDefault();go(up);return}
  if(sameSiteUpstream(up)){
    var cur=currentUpstream();
    if(up.split("#")[0]===cur.split("#")[0]&&u.hash)return;
    if(u.origin===ORIGIN){ev.preventDefault();try{location.assign(u.pathname+u.search+u.hash)}catch(e){}}
    return;
  }
  ev.preventDefault();go(up);
}catch(e){}}
// Capture-phase interception keeps target=_blank / cross-site links inside the
// web card even when the page stops event propagation in its own click handlers.
window.addEventListener("click",function(ev){if(ev.button===0||ev.button===undefined)handleEscapeClick(ev,false)},true);
window.addEventListener("auxclick",function(ev){if(ev.button===1)handleEscapeClick(ev,true)},true);
document.addEventListener("click",function(ev){handleLink(ev,false)},false);
document.addEventListener("auxclick",function(ev){if(ev.button===1)handleLink(ev,true)},false);
window.open=function(url,name){try{if(url){var u=resolveHref(url);var up=u?upstreamOf(u):"";if(up){var target=String(name||"").toLowerCase();if(target==="_self"||target==="_top"||target==="_parent")go(up);else openTab(up)}}}catch(e){}return null};
document.addEventListener("submit",function(ev){try{
  if(ev.defaultPrevented)return;
  var f=ev.target;if(!f||String(f.tagName).toUpperCase()!=="FORM")return;
  var sub=ev.submitter;
  var rawAction=(sub&&sub.getAttribute&&sub.getAttribute("formaction"))||f.getAttribute("action")||"";
  var method=String((sub&&sub.getAttribute&&sub.getAttribute("formmethod"))||f.getAttribute("method")||"GET").toUpperCase();
  if(method!=="GET"&&method!=="POST")method="GET";
  var target=String((sub&&sub.getAttribute&&sub.getAttribute("formtarget"))||f.getAttribute("target")||"").toLowerCase();
  var u=resolveHref(rawAction||currentUpstream());if(!u)return;
  var up=upstreamOf(u);if(!up)return;
  if(target&&target!=="_self"){
    if(method==="GET"&&(target==="_blank"||target==="_top"||target==="_parent")){
      ev.preventDefault();
      var parts=[];try{new FormData(f).forEach(function(v,k){parts.push(encodeURIComponent(k)+"="+encodeURIComponent(typeof v==="string"?v:String(v)))})}catch(e){}
      var base=up.split("#")[0].split("?")[0];
      var dest=base+(parts.length?"?"+parts.join("&"):"");
      if(target==="_blank")openTab(dest);else go(dest);
      return;
    }
    if(target==="_blank"){ev.preventDefault();openTab(up);return}
    if(target==="_top"||target==="_parent"){ev.preventDefault();go(up);return}
  }
  if(sameSiteUpstream(up)){
    var rel="";
    if(ORIGIN&&u.origin===ORIGIN)rel=u.pathname+u.search+u.hash;
    else rel=(ORIGIN||proxyOrigin)&&up.indexOf(ORIGIN||proxyOrigin)===0?up.slice((ORIGIN||proxyOrigin).length):"";
    if(rel.indexOf("/")!==0)return;
    if(sub&&sub.hasAttribute&&sub.hasAttribute("formaction"))sub.setAttribute("formaction",rel);
    else f.setAttribute("action",rel);
    return;
  }
  var proxyUp=(typeof window.__anserSiteProxyURL==="function")?window.__anserSiteProxyURL(up):"";
  if(proxyUp){
    if(sub&&sub.hasAttribute&&sub.hasAttribute("formaction"))sub.setAttribute("formaction",proxyUp);
    else f.setAttribute("action",proxyUp);
    return;
  }
  ev.preventDefault();go(up);
}catch(e){}},false);
report();
window.addEventListener("load",report);
window.addEventListener("hashchange",report);
window.addEventListener("pageshow",report);
window.addEventListener("popstate",report);
function proxyHistoryUrl(url){
  try{
    if(url===undefined||url===null||url==="")return url;
    var u=new URL(String(url),location.href);
    if(ORIGIN&&u.origin===ORIGIN)return u.pathname+u.search+u.hash;
  }catch(e){}
  return url;
}
try{var hp=history.pushState;history.pushState=function(state,title,url){var r=hp.call(this,state,title,proxyHistoryUrl(url));try{report()}catch(e){}return r}}catch(e){}
try{var hr=history.replaceState;history.replaceState=function(state,title,url){var r=hr.call(this,state,title,proxyHistoryUrl(url));try{report()}catch(e){}return r}}catch(e){}
try{var td=Object.getOwnPropertyDescriptor(Document.prototype,"title");if(td&&td.set){Object.defineProperty(Document.prototype,"title",{configurable:true,enumerable:td.enumerable,get:td.get,set:function(v){td.set.call(this,v);try{var url=currentUpstream();if(url)anserPost({type:"anser-web-meta",url:url,title:document.title||"",favicon:currentFavicon()})}catch(e){}}})}}catch(e){}
window.addEventListener("message",function(e){try{if(e.source!==window.parent||!e.data||typeof e.data!=="object")return;if(e.data.type!=="anser-web-cmd")return;var cmd=e.data.cmd;if(cmd==="back")history.back();else if(cmd==="forward")history.forward();else if(cmd==="reload")location.reload();else if(cmd==="stop")window.stop();}catch(e){}});
try{document.addEventListener("keydown",function(ev){try{if(ev.key==="F12"||ev.code==="F12"){ev.preventDefault();anserPost({type:"anser-web-hotkey",action:"open-devtools"});return}if((ev.ctrlKey||ev.metaKey)&&!ev.altKey&&!ev.shiftKey&&String(ev.key||"").toLowerCase()==="d"){ev.preventDefault();anserPost({type:"anser-web-hotkey",action:"delete-node"})}}catch(e){}},true)}catch(e){}
})();</script>`

func handleWebCookieBridge(w http.ResponseWriter, r *http.Request) {
	if webProxyCookieJar == nil {
		http.Error(w, "cookie jar unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload struct {
		Base   string `json:"base"`
		Cookie string `json:"cookie"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&payload); err != nil {
		http.Error(w, "bad cookie payload", http.StatusBadRequest)
		return
	}
	base, err := url.Parse(strings.TrimSpace(payload.Base))
	if err != nil || base == nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") {
		http.Error(w, "bad cookie base", http.StatusBadRequest)
		return
	}
	_ = webProxyCookieJar.SetCookieLine(base, payload.Cookie)
	w.WriteHeader(http.StatusNoContent)
}

func handleWebCookiesList(w http.ResponseWriter, r *http.Request) {
	if webProxyCookieJar == nil {
		http.Error(w, "cookie jar unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	base, err := url.Parse(strings.TrimSpace(r.URL.Query().Get("base")))
	if err != nil || base == nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") {
		http.Error(w, "bad cookie base", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = io.WriteString(w, webProxyCookieJar.CookieHeader(base, true))
}

// asciiLower lowercases only ASCII letters. Unlike strings.ToLower it keeps
// the byte length identical, so indices found in the lowered copy stay valid
// when slicing the original HTML (which may contain non-ASCII text).
func asciiLower(s string) string {
	out := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return string(out)
}

// jsASCIIString returns a double-quoted JS string literal that only contains
// ASCII bytes. Injected proxy scripts must stay ASCII-only so they cannot
// corrupt pages that rely on a non-UTF-8 meta charset declaration.
func jsASCIIString(s string) string {
	q := strconv.QuoteToASCII(s)
	q = strings.ReplaceAll(q, "<", `\u003c`)
	q = strings.ReplaceAll(q, ">", `\u003e`)
	q = strings.ReplaceAll(q, "&", `\u0026`)
	return q
}

func proxyHeadTagEnd(lower string, start, limit int) int {
	if start < 0 {
		start = 0
	}
	if limit > len(lower) {
		limit = len(lower)
	}
	if start >= limit {
		return -1
	}
	rel := strings.IndexByte(lower[start:limit], '>')
	if rel < 0 {
		return -1
	}
	return start + rel + 1
}

// proxyCharsetMetaEnd returns the index just after a charset meta tag (or -1).
// Inserting our scripts after it keeps the declaration inside the browser's
// encoding-sniffing window instead of pushing it past 1024 bytes.
func proxyCharsetMetaEnd(lower string, start, limit int) int {
	if start < 0 {
		start = 0
	}
	if limit > len(lower) || limit <= 0 {
		limit = len(lower)
	}
	for i := start; i < limit; {
		rel := strings.IndexByte(lower[i:limit], '<')
		if rel < 0 {
			return -1
		}
		tagStart := i + rel
		if strings.HasPrefix(lower[tagStart:limit], "<!--") {
			closeRel := strings.Index(lower[tagStart+4:limit], "-->")
			if closeRel < 0 {
				return -1
			}
			i = tagStart + 4 + closeRel + 3
			continue
		}
		tagEnd := proxyHeadTagEnd(lower, tagStart+1, limit)
		if tagEnd < 0 {
			return -1
		}
		tag := lower[tagStart:tagEnd]
		if strings.HasPrefix(tag, "<script") || strings.HasPrefix(tag, "<style") || strings.HasPrefix(tag, "<noscript") {
			closeName := "</script"
			if strings.HasPrefix(tag, "<style") {
				closeName = "</style"
			} else if strings.HasPrefix(tag, "<noscript") {
				closeName = "</noscript"
			}
			closeRel := strings.Index(lower[tagEnd:limit], closeName)
			if closeRel < 0 {
				return -1
			}
			closeEnd := proxyHeadTagEnd(lower, tagEnd+closeRel+len(closeName), limit)
			if closeEnd < 0 {
				return -1
			}
			i = closeEnd
			continue
		}
		if strings.HasPrefix(tag, "<meta") {
			if strings.Contains(tag, "charset") || (strings.Contains(tag, "http-equiv") && strings.Contains(tag, "content-type")) {
				return tagEnd
			}
		}
		i = tagEnd
	}
	return -1
}

func proxyHeadScripts(upstream *url.URL, cookieSeed string) string {
	origin := ""
	if upstream != nil {
		origin = upstream.Scheme + "://" + upstream.Host
	}
	seedScript := `<script>window.__anserCookieSeed=` + jsASCIIString(cookieSeed) + `;window.__anserOrigin=` + jsASCIIString(origin) + `;</script>`
	return seedScript + proxyHeadPatchScript + proxySelectPatchScript + proxyBridgeScript
}

func injectProxyHTMLHead(doc string, upstream *url.URL, cookieSeed string) string {
	doc = proxyMetaCSRe.ReplaceAllString(doc, "")
	// Deliberately keep upstream HTML attributes byte-for-byte intact. Rewriting
	// href/src values on the server breaks React SSR hydration (for example
	// Douyin throws hydration errors #418/#422 and renders an empty feed).
	// Root-relative loads are handled by the proxy's per-site origin/path mirror
	// plus the injected fetch/XHR/location patches instead.
	insert := proxyHeadScripts(upstream, cookieSeed)
	lower := asciiLower(doc)
	insertAt := 0
	headFound := false
	for off := 0; off < len(lower); {
		idx := strings.Index(lower[off:], "<head")
		if idx < 0 {
			break
		}
		p := off + idx + 5
		if p < len(lower) && (lower[p] == '>' || lower[p] == ' ' || lower[p] == '\t' || lower[p] == '\r' || lower[p] == '\n' || lower[p] == '/') {
			if tagEnd := proxyHeadTagEnd(lower, p, len(lower)); tagEnd > 0 {
				insertAt = tagEnd
				headFound = true
				break
			}
		}
		off = p
	}
	if !headFound {
		// No explicit <head>: insert right after <html ...> if possible so we
		// never put scripts before <!doctype html> (which triggers quirks mode).
		if htmlAt := strings.Index(lower, "<html"); htmlAt >= 0 {
			p := htmlAt + 5
			if p < len(lower) && (lower[p] == '>' || lower[p] == ' ' || lower[p] == '\t' || lower[p] == '\r' || lower[p] == '\n') {
				if tagEnd := proxyHeadTagEnd(lower, p, len(lower)); tagEnd > 0 {
					insertAt = tagEnd
					headFound = true
				}
			}
		}
	}
	headLimit := len(lower)
	if bodyRel := strings.Index(lower[insertAt:], "<body"); bodyRel >= 0 {
		headLimit = insertAt + bodyRel
	}
	if headFound {
		if closeRel := strings.Index(lower[insertAt:headLimit], "</head>"); closeRel >= 0 {
			headLimit = insertAt + closeRel
		}
	}
	if metaEnd := proxyCharsetMetaEnd(lower, insertAt, headLimit); metaEnd > insertAt {
		insertAt = metaEnd
	}
	return doc[:insertAt] + insert + doc[insertAt:]
}

func rewriteProxyHTML(doc string, upstream *url.URL, cookieSeed string) string {
	rw := newProxyHTMLTagRewriter(upstream)
	doc = rw.Feed(doc) + rw.Finish()
	return injectProxyHTMLHead(doc, upstream, cookieSeed)
}

// streamProxyHTML rewrites only the initial <head> chunk (where our scripts
// and charset meta live) and streams the rest of the document immediately.
// This preserves streaming SSR / progressive rendering and avoids buffering
// large pages or stalled HTML streams. Absolute script/stylesheet references
// are rewritten on the fly while the body streams past.
func streamProxyHTML(w http.ResponseWriter, body io.Reader, upstream *url.URL, cookieSeed string, status int) {
	if status == http.StatusNoContent || status == http.StatusResetContent || status == http.StatusNotModified {
		w.WriteHeader(status)
		return
	}
	const headLimit = 512 << 10
	var head strings.Builder
	buf := make([]byte, 32<<10)
	eof := false
	leftover := ""
	for head.Len() < headLimit {
		n, err := body.Read(buf)
		if n > 0 {
			head.Write(buf[:n])
			headStr := head.String()
			lower := asciiLower(headStr)
			if idx := strings.Index(lower, "</head"); idx >= 0 {
				if gt := strings.IndexByte(headStr[idx:], '>'); gt >= 0 {
					cut := idx + gt + 1
					leftover = headStr[cut:]
					head.Reset()
					head.WriteString(headStr[:cut])
					break
				}
			}
		}
		if err != nil {
			eof = true
			break
		}
		if n == 0 {
			continue
		}
	}
	headRW := newProxyHTMLTagRewriter(upstream)
	processed := injectProxyHTMLHead(headRW.Feed(head.String())+headRW.Finish(), upstream, cookieSeed)
	w.WriteHeader(status)
	flusher, _ := w.(http.Flusher)
	if _, err := io.WriteString(w, processed); err != nil {
		return
	}
	if flusher != nil {
		flusher.Flush()
	}
	if eof {
		return
	}
	rw := newProxyHTMLTagRewriter(upstream)
	writeOut := func(out string) bool {
		if out == "" {
			return true
		}
		if _, err := io.WriteString(w, out); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}
	if leftover != "" {
		if !writeOut(rw.Feed(leftover)) {
			return
		}
	}
	streamBuf := make([]byte, 64<<10)
	for {
		n, err := body.Read(streamBuf)
		if n > 0 {
			if !writeOut(rw.Feed(string(streamBuf[:n]))) {
				return
			}
		}
		if err != nil {
			break
		}
	}
	_ = writeOut(rw.Finish())
}

func writeProxyErrorPage(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light dark"><title>无法打开页面</title><style>html,body{height:100%;margin:0}body{display:grid;place-items:center;background:#f5f7fa;color:#111827;font:14px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif}.card{max-width:340px;padding:24px;text-align:center}.title{font-size:15px;font-weight:600;margin:0 0 6px}.desc{margin:0 0 16px;color:#6b7280;word-break:break-word}button{appearance:none;border:1px solid rgba(15,23,42,.14);border-radius:8px;background:#fff;color:inherit;padding:7px 16px;font:inherit;font-weight:500;cursor:pointer}button:hover{background:#eef1f4}@media (prefers-color-scheme:dark){body{background:#0f1216;color:#e6edf3}.desc{color:#9aa4b2}button{background:#171c23;border-color:rgba(255,255,255,.14)}button:hover{background:#202733}}</style></head><body><div class="card"><div class="title">页面暂时无法打开</div><div class="desc">`+html.EscapeString(detail)+`</div><button type="button" onclick="location.reload()">重试</button></div></body></html>`)
}

func handleWebProxy(w http.ResponseWriter, r *http.Request) {
	ensureWebProxy()
	if webProxyClient == nil {
		http.Error(w, "proxy unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodConnect {
		handleWebMitmConnect(w, r)
		return
	}
	if r.URL.IsAbs() && (r.URL.Scheme == "http" || r.URL.Scheme == "https") &&
		r.URL.Host != "" && !isLocalProxyHostname(r.URL.Hostname()) {
		handleWebMitmAbsoluteProxy(w, r)
		return
	}
	if r.URL.Path == "/__anser/devtools" || strings.HasPrefix(r.URL.Path, "/__anser/devtools/") {
		handleWebDevToolsAsset(w, r)
		return
	}
	if r.URL.Path == "/__anser/cookie" {
		handleWebCookieBridge(w, r)
		return
	}
	if r.URL.Path == "/__anser/cookies" {
		handleWebCookiesList(w, r)
		return
	}
	if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
		applyProxyCORSHeaders(w.Header(), r)
		if reqHeaders := r.Header.Get("Access-Control-Request-Headers"); reqHeaders != "" {
			w.Header().Set("Access-Control-Allow-Headers", reqHeaders)
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, HEAD, OPTIONS")
		w.Header().Set("Access-Control-Max-Age", "600")
		w.WriteHeader(http.StatusNoContent)
		return
	}

	var upstream *url.URL
	if strings.HasPrefix(r.URL.EscapedPath(), "/__anser/p/") {
		if u, ok := parseWebProxyTargetPrefix(r.URL.EscapedPath(), r.URL.RawQuery, "/__anser/p/"); ok {
			upstream = u
		}
	} else if strings.HasPrefix(r.URL.EscapedPath(), "/p/") {
		if u, ok := parseWebProxyTarget(r.URL.EscapedPath(), r.URL.RawQuery); ok {
			// Legacy path-style proxy URL: send the iframe to its canonical
			// per-site localhost origin so paths and origins match upstream.
			http.Redirect(w, r, toWebProxyURL(u), http.StatusFound)
			return
		}
	} else if origin, ok := parseProxyHost(r.Host); ok {
		upstream = &url.URL{
			Scheme:   origin.Scheme,
			Host:     origin.Host,
			Path:     r.URL.Path,
			RawPath:  r.URL.RawPath,
			RawQuery: r.URL.RawQuery,
		}
	}
	if upstream == nil {
		// Root-relative subresource or navigation on the legacy 127.0.0.1
		// origin: infer the upstream host from the same-origin Referer and
		// redirect to the canonical per-site URL.
		if ref := r.Header.Get("Referer"); ref != "" {
			if base, found := mapProxyURLToUpstream(ref); found {
				target := &url.URL{
					Scheme:   base.Scheme,
					Host:     base.Host,
					Path:     r.URL.Path,
					RawQuery: r.URL.RawQuery,
				}
				if r.Method == http.MethodGet || r.Method == http.MethodHead {
					http.Redirect(w, r, toWebProxyURL(target), http.StatusFound)
					return
				}
				upstream = target
			}
		}
	}
	if upstream == nil {
		http.Error(w, "not a proxied URL", http.StatusNotFound)
		return
	}
	if isWebSocketUpgrade(r) {
		handleWebProxyWebSocket(w, r, upstream)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), r.Method, upstream.String(), r.Body)
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if r.ContentLength >= 0 {
		req.ContentLength = r.ContentLength
	}
	applyUpstreamRequestHeaders(req, r, upstream)

	resp, err := webProxyClient.Do(req)
	if err != nil {
		if isDocumentNavigationRequest(r) {
			writeProxyErrorPage(w, http.StatusBadGateway, "上游网站无法访问，可能是网络连接超时或被目标站拒绝。请稍后重试。")
		} else {
			http.Error(w, "upstream request failed", http.StatusBadGateway)
		}
		return
	}
	defer resp.Body.Close()

	// The browser follows redirects itself (CheckRedirect disabled) so its
	// URL and relative asset base stay in sync with upstream paths.
	finalURL := resp.Request.URL
	if finalURL == nil {
		finalURL = upstream
	}

	skipHeaders := map[string]bool{
		"connection":                          true,
		"keep-alive":                          true,
		"proxy-authenticate":                  true,
		"proxy-authorization":                 true,
		"te":                                  true,
		"trailer":                             true,
		"transfer-encoding":                   true,
		"upgrade":                             true,
		"x-frame-options":                     true,
		"content-security-policy":             true,
		"content-security-policy-report-only": true,
		"referrer-policy":                     true,
		"cross-origin-embedder-policy":        true,
		"cross-origin-opener-policy":          true,
		"cross-origin-resource-policy":        true,
		"permissions-policy":                  true,
		"alt-svc":                             true,
		"content-encoding":                    true,
		"content-length":                      true,
		"set-cookie":                          true,
		"set-cookie2":                         true,
		"location":                            true,
	}
	dest := w.Header()
	for k, vals := range resp.Header {
		if skipHeaders[strings.ToLower(k)] {
			continue
		}
		for _, v := range vals {
			dest.Add(k, v)
		}
	}
	applyProxyCORSHeaders(dest, r)
	if loc := resp.Header.Get("Location"); loc != "" {
		if lu, err := url.Parse(loc); err == nil {
			resolved := finalURL.ResolveReference(lu)
			if rewritten := rewriteProxyLocation(r.URL.EscapedPath(), r, upstream, resolved); rewritten != "" {
				dest.Set("Location", rewritten)
			} else {
				dest.Set("Location", loc)
			}
		}
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		w.WriteHeader(resp.StatusCode)
		copyProxyBody(w, resp.Body)
		return
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(contentType, "text/html") && r.Method != http.MethodHead && isDocumentNavigationRequest(r) {
		seed := ""
		if webProxyCookieJar != nil {
			seed = webProxyCookieJar.CookieHeader(finalURL, true)
		}
		streamProxyHTML(w, resp.Body, finalURL, seed, resp.StatusCode)
		return
	}
	if strings.Contains(contentType, "text/css") && r.Method != http.MethodHead && isStylesheetRequest(r) {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		if err != nil {
			http.Error(w, "failed to read upstream stylesheet", http.StatusBadGateway)
			return
		}
		rewritten := rewriteProxyCSS(string(body), finalURL)
		w.WriteHeader(resp.StatusCode)
		_, _ = io.WriteString(w, rewritten)
		return
	}

	// Preserve Content-Length for non-rewritten streams (video/audio/files) so
	// players that inspect range/content sizes behave like a direct connection.
	if cl := resp.Header.Get("Content-Length"); cl != "" && !resp.Uncompressed {
		dest.Set("Content-Length", cl)
	}
	w.WriteHeader(resp.StatusCode)
	copyProxyBody(w, resp.Body)
}

func copyProxyBody(w http.ResponseWriter, body io.Reader) {
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 64*1024)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}
