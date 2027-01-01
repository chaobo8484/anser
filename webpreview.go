package main

import (
	"context"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// WebPreviewService fetches OpenGraph / HTML metadata for a URL so the canvas
// can show a Notion-style bookmark preview card without browser CORS limits.
type WebPreviewService struct{}

// WebPreview is the metadata shown on a canvas web-preview card.
type WebPreview struct {
	URL         string `json:"url"`
	Title       string `json:"title"`
	Description string `json:"description"`
	SiteName    string `json:"siteName"`
	Favicon     string `json:"favicon"`
	Image       string `json:"image"`
	// Embeddable is false when the site forbids iframe embedding
	// (X-Frame-Options / CSP frame-ancestors), so the canvas shows a bookmark card instead.
	Embeddable bool `json:"embeddable"`
}

func isEmbeddable(h http.Header) bool {
	for _, v := range h.Values("X-Frame-Options") {
		u := strings.ToUpper(strings.TrimSpace(v))
		if strings.Contains(u, "DENY") || strings.Contains(u, "SAMEORIGIN") || strings.Contains(u, "ALLOW-FROM") {
			return false
		}
	}
	for _, v := range h.Values("Content-Security-Policy") {
		for _, part := range strings.Split(v, ";") {
			p := strings.ToLower(strings.TrimSpace(part))
			if strings.HasPrefix(p, "frame-ancestors") {
				rest := strings.TrimSpace(strings.TrimPrefix(p, "frame-ancestors"))
				if rest != "*" {
					return false
				}
			}
		}
	}
	return true
}

var (
	webTitleRe  = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	webMetaRe   = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
	webLinkRe   = regexp.MustCompile(`(?is)<link\b[^>]*>`)
	webAttrRe   = regexp.MustCompile(`(?is)([a-zA-Z_:][-a-zA-Z0-9_:.]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+))`)
	webSpaceRe  = regexp.MustCompile(`\s+`)
	webSchemeRe = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://`)
)

func normalizeWebURL(raw string) (*url.URL, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("请输入网址")
	}
	if !webSchemeRe.MatchString(s) {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, errors.New("网址格式不正确")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("只支持 http/https 网址")
	}
	if u.Host == "" {
		return nil, errors.New("网址格式不正确")
	}
	return u, nil
}

func parseWebAttrs(tag string) map[string]string {
	out := map[string]string{}
	for _, m := range webAttrRe.FindAllStringSubmatch(tag, -1) {
		if len(m) < 5 {
			continue
		}
		key := strings.ToLower(m[1])
		val := m[2]
		if val == "" {
			val = m[3]
		}
		if val == "" {
			val = m[4]
		}
		if _, exists := out[key]; !exists {
			out[key] = html.UnescapeString(val)
		}
	}
	return out
}

func cleanWebText(s string) string {
	return strings.TrimSpace(webSpaceRe.ReplaceAllString(html.UnescapeString(s), " "))
}

func resolveWebAsset(base *url.URL, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return base.ResolveReference(ref).String()
}

func truncateWebRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// Fetch downloads the page and extracts preview metadata (title / description /
// site name / favicon / OpenGraph image). Network access happens in Go so the
// WebView is not blocked by CORS.
func (s *WebPreviewService) Fetch(rawURL string) (*WebPreview, error) {
	u, err := normalizeWebURL(rawURL)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("无法创建请求")
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126 Safari/537.36 AnserPreview/1.0")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	client := &http.Client{Timeout: 12 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("无法访问该网页，请检查网络或网址")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, errors.New("网页返回错误状态：" + resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, errors.New("读取网页内容失败")
	}
	doc := string(body)
	base := resp.Request.URL
	if base == nil {
		base = u
	}

	preview := &WebPreview{URL: u.String()}
	metaByKey := map[string]string{}
	image := ""
	for _, tag := range webMetaRe.FindAllString(doc, -1) {
		attrs := parseWebAttrs(tag)
		key := strings.ToLower(attrs["property"])
		if key == "" {
			key = strings.ToLower(attrs["name"])
		}
		if key == "" {
			key = strings.ToLower(attrs["itemprop"])
		}
		content := strings.TrimSpace(attrs["content"])
		if key != "" && content != "" {
			if _, ok := metaByKey[key]; !ok {
				metaByKey[key] = content
			}
		}
	}

	title := metaByKey["og:title"]
	if title == "" {
		title = metaByKey["twitter:title"]
	}
	if title == "" {
		if m := webTitleRe.FindStringSubmatch(doc); len(m) == 2 {
			title = cleanWebText(m[1])
		}
	}
	preview.Title = strings.TrimSpace(cleanWebText(title))

	desc := metaByKey["og:description"]
	if desc == "" {
		desc = metaByKey["twitter:description"]
	}
	if desc == "" {
		desc = metaByKey["description"]
	}
	preview.Description = truncateWebRunes(strings.TrimSpace(cleanWebText(desc)), 220)

	preview.SiteName = strings.TrimSpace(cleanWebText(metaByKey["og:site_name"]))
	if preview.SiteName == "" {
		preview.SiteName = strings.TrimSpace(cleanWebText(metaByKey["application-name"]))
	}
	if preview.SiteName == "" {
		preview.SiteName = strings.TrimPrefix(base.Hostname(), "www.")
	}
	if preview.Title == "" {
		preview.Title = preview.SiteName
	}

	image = metaByKey["og:image"]
	if image == "" {
		image = metaByKey["og:image:url"]
	}
	if image == "" {
		image = metaByKey["twitter:image"]
	}
	if image == "" {
		image = metaByKey["image"]
	}
	preview.Image = resolveWebAsset(base, image)

	favicon := ""
	for _, tag := range webLinkRe.FindAllString(doc, -1) {
		attrs := parseWebAttrs(tag)
		rel := strings.ToLower(attrs["rel"])
		href := strings.TrimSpace(attrs["href"])
		if href == "" || !strings.Contains(rel, "icon") {
			continue
		}
		resolved := resolveWebAsset(base, href)
		if resolved == "" {
			continue
		}
		if strings.Contains(rel, "apple-touch-icon") {
			if favicon == "" {
				favicon = resolved
			}
			continue
		}
		favicon = resolved
		break
	}
	if favicon == "" {
		fallback := *base
		fallback.Path = "/favicon.ico"
		fallback.RawQuery = ""
		fallback.Fragment = ""
		favicon = fallback.String()
	}
	preview.Favicon = favicon
	preview.Embeddable = isEmbeddable(resp.Header)
	return preview, nil
}
