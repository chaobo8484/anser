package main

import (
	"html"
	"net/url"
	"strings"
)

// proxyHTMLTagRewriter incrementally rewrites absolute resource URLs in HTML
// start tags (<script src>, <link href>) so they go through the local proxy.
// Relative/root-relative URLs are left byte-for-byte untouched: they already
// resolve against the per-site proxy origin and rewriting them would break
// React SSR hydration. Raw text elements (script/style/textarea/title) are
// copied verbatim so JS strings containing tag-like text are never touched.
type proxyHTMLTagRewriter struct {
	upstream *url.URL
	buf      string
	rawTag   string
}

func newProxyHTMLTagRewriter(upstream *url.URL) *proxyHTMLTagRewriter {
	return &proxyHTMLTagRewriter{upstream: upstream}
}

func (r *proxyHTMLTagRewriter) Finish() string {
	tail := r.buf
	r.buf = ""
	return tail
}

func (r *proxyHTMLTagRewriter) Feed(chunk string) string {
	if chunk == "" {
		return ""
	}
	s := r.buf + chunk
	r.buf = ""
	var out strings.Builder
	out.Grow(len(s))
	i := 0
	for i < len(s) {
		if r.rawTag != "" {
			closeNeedle := "</" + r.rawTag
			idx := indexProxyCloseTag(s, i, r.rawTag)
			if idx < 0 {
				keep := len(closeNeedle) + 2
				if len(s)-i <= keep {
					r.buf = s[i:]
					return out.String()
				}
				cut := len(s) - keep
				out.WriteString(s[i:cut])
				r.buf = s[cut:]
				return out.String()
			}
			if idx > i {
				out.WriteString(s[i:idx])
			}
			i = idx
			r.rawTag = ""
			continue
		}

		lt := strings.IndexByte(s[i:], '<')
		if lt < 0 {
			out.WriteString(s[i:])
			return out.String()
		}
		if lt > 0 {
			out.WriteString(s[i : i+lt])
			i += lt
		}
		if strings.HasPrefix(s[i:], "<!--") {
			rel := strings.Index(s[i+4:], "-->")
			if rel < 0 {
				r.buf = s[i:]
				return out.String()
			}
			end := i + 4 + rel + 3
			out.WriteString(s[i:end])
			i = end
			continue
		}
		if i+1 >= len(s) {
			r.buf = s[i:]
			return out.String()
		}
		if s[i+1] == '!' || s[i+1] == '?' {
			end, ok := findProxyTagEnd(s, i)
			if !ok {
				r.buf = s[i:]
				return out.String()
			}
			out.WriteString(s[i:end])
			i = end
			continue
		}
		if s[i+1] == '/' {
			end, ok := findProxyTagEnd(s, i)
			if !ok {
				r.buf = s[i:]
				return out.String()
			}
			out.WriteString(s[i:end])
			i = end
			continue
		}
		end, ok := findProxyTagEnd(s, i)
		if !ok {
			r.buf = s[i:]
			return out.String()
		}
		tag := s[i:end]
		name := proxyTagName(tag)
		if name == "script" || name == "link" {
			tag = rewriteProxyResourceTag(tag, name, r.upstream)
		}
		out.WriteString(tag)
		i = end
		if name == "script" || name == "style" || name == "textarea" || name == "title" {
			trimmed := strings.TrimSpace(tag)
			if !strings.HasSuffix(trimmed, "/>") {
				r.rawTag = name
			}
		}
	}
	return out.String()
}

func findProxyTagEnd(s string, start int) (int, bool) {
	var quote byte
	for i := start; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '>':
			return i + 1, true
		}
	}
	return 0, false
}

func proxyTagName(tag string) string {
	if len(tag) < 2 || tag[0] != '<' {
		return ""
	}
	i := 1
	for i < len(tag) {
		c := tag[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '/' || c == '>' {
			break
		}
		i++
	}
	return asciiLower(tag[1:i])
}

func asciiLowerByte(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

// indexProxyCloseTag finds the start of a closing raw-text tag like
// </script ...> case-insensitively. It returns -1 when no complete closing
// tag is currently available.
func indexProxyCloseTag(s string, start int, tagName string) int {
	for i := start; i+2+len(tagName) < len(s); i++ {
		if s[i] != '<' || s[i+1] != '/' {
			continue
		}
		match := true
		for j := 0; j < len(tagName); j++ {
			if asciiLowerByte(s[i+2+j]) != tagName[j] {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		c := s[i+2+len(tagName)]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '/' || c == '>' {
			return i
		}
	}
	return -1
}

type proxyTagAttr struct {
	name     string
	start    int
	end      int
	valStart int
	valEnd   int
	hasValue bool
	value    string
}

func isProxyTagSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f'
}

func parseProxyTagAttrs(tag string, nameLen int) []proxyTagAttr {
	var attrs []proxyTagAttr
	n := len(tag)
	i := 1 + nameLen
	for i < n {
		for i < n && (isProxyTagSpace(tag[i]) || tag[i] == '/') {
			i++
		}
		if i >= n || tag[i] == '>' {
			break
		}
		start := i
		for i < n && !isProxyTagSpace(tag[i]) && tag[i] != '=' && tag[i] != '>' && tag[i] != '/' {
			i++
		}
		if i == start {
			i++
			continue
		}
		attr := proxyTagAttr{name: asciiLower(tag[start:i]), start: start, end: i}
		for i < n && isProxyTagSpace(tag[i]) {
			i++
		}
		if i < n && tag[i] == '=' {
			i++
			for i < n && isProxyTagSpace(tag[i]) {
				i++
			}
			if i < n && (tag[i] == '"' || tag[i] == '\'') {
				quote := tag[i]
				valStart := i + 1
				i++
				for i < n && tag[i] != quote {
					i++
				}
				valEnd := i
				if i < n {
					i++
				}
				attr.hasValue = true
				attr.valStart = valStart
				attr.valEnd = valEnd
				attr.value = html.UnescapeString(tag[valStart:valEnd])
				attr.end = i
			} else {
				valStart := i
				for i < n && !isProxyTagSpace(tag[i]) && tag[i] != '>' {
					i++
				}
				attr.hasValue = true
				attr.valStart = valStart
				attr.valEnd = i
				attr.value = html.UnescapeString(tag[valStart:i])
				attr.end = i
			}
		} else {
			attr.end = i
		}
		attrs = append(attrs, attr)
	}
	return attrs
}

// proxyAbsoluteResourceURL rewrites an absolute or protocol-relative URL to a
// same-origin proxy path. Relative/root-relative URLs are intentionally left
// alone so SSR hydration stays intact.
func proxyAbsoluteResourceURL(raw string, upstream *url.URL) (string, bool) {
	v := strings.TrimSpace(html.UnescapeString(raw))
	if v == "" {
		return raw, false
	}
	lower := strings.ToLower(v)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "//") {
		return raw, false
	}
	u, err := url.Parse(v)
	if err != nil || u == nil || u.Host == "" || u.User != nil {
		return raw, false
	}
	if u.Scheme == "" {
		scheme := "https"
		if upstream != nil && (upstream.Scheme == "http" || upstream.Scheme == "https") {
			scheme = upstream.Scheme
		}
		u.Scheme = scheme
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return raw, false
	}
	h := strings.ToLower(u.Hostname())
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return raw, false
	}
	proxied := toWebProxyURL(u)
	if proxied == "" {
		return raw, false
	}
	return proxied, true
}

func proxyLinkRelAllowsRewrite(rel, as string) bool {
	tokens := map[string]bool{}
	for _, field := range strings.Fields(asciiLower(rel)) {
		tokens[field] = true
	}
	if tokens["stylesheet"] || tokens["modulepreload"] || tokens["manifest"] {
		return true
	}
	if tokens["preload"] {
		switch asciiLower(strings.TrimSpace(as)) {
		case "script", "style", "worker", "sharedworker":
			return true
		}
	}
	return false
}

func rewriteProxyResourceTag(tag, tagName string, upstream *url.URL) string {
	nameLen := len(tagName)
	attrs := parseProxyTagAttrs(tag, nameLen)
	if len(attrs) == 0 {
		return tag
	}
	linkRelOK := false
	if tagName == "link" {
		relValue, asValue := "", ""
		for _, a := range attrs {
			if a.name == "rel" && a.hasValue {
				relValue = a.value
			} else if a.name == "as" && a.hasValue {
				asValue = a.value
			}
		}
		linkRelOK = proxyLinkRelAllowsRewrite(relValue, asValue)
		if !linkRelOK {
			return tag
		}
	}
	newValues := map[int]string{}
	removeAttrs := map[int]bool{}
	hrefRewritten := false
	for idx, a := range attrs {
		if !a.hasValue {
			continue
		}
		if tagName == "script" && a.name == "src" {
			if proxied, ok := proxyAbsoluteResourceURL(a.value, upstream); ok {
				newValues[idx] = html.EscapeString(proxied)
			}
		} else if tagName == "link" && a.name == "href" {
			if proxied, ok := proxyAbsoluteResourceURL(a.value, upstream); ok {
				newValues[idx] = html.EscapeString(proxied)
				hrefRewritten = true
			}
		}
	}
	if len(newValues) == 0 {
		return tag
	}
	if hrefRewritten {
		for idx, a := range attrs {
			if a.name == "integrity" {
				removeAttrs[idx] = true
			}
		}
	}
	var b strings.Builder
	b.Grow(len(tag) + 32)
	pos := 0
	for idx, a := range attrs {
		if removeAttrs[idx] {
			b.WriteString(tag[pos:a.start])
			pos = a.end
			continue
		}
		if replacement, ok := newValues[idx]; ok {
			b.WriteString(tag[pos:a.valStart])
			b.WriteString(replacement)
			pos = a.valEnd
		}
	}
	b.WriteString(tag[pos:])
	return b.String()
}
