package kettubridge

import (
	"bytes"
	"container/list"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// MaxIconDataURLBytes caps the data URL returned by bridge.icon (512 KiB).
	MaxIconDataURLBytes = 512 * 1024
	// iconMaxBytes is the raw image cap that keeps base64 within the data URL
	// cap (384 KiB raw -> 512 KiB base64).
	iconMaxBytes      = MaxIconDataURLBytes * 3 / 4
	iconFetchTimeout  = 6 * time.Second
	iconMaxRedirects  = 3
	iconMaxHTMLBytes  = 64 * 1024
	iconFetchUserName = "Kettu-Gateway/3"
)

var (
	reLinkTag  = regexp.MustCompile(`(?is)<link\s[^>]*>`)
	reHTMLAttr = regexp.MustCompile(`(?is)([a-zA-Z_:][-a-zA-Z0-9_:.]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+))`)
	reSVGTag   = regexp.MustCompile(`(?is)<svg(?:[\s>]|$)`)
)

// multiPartTLDs covers common second-level public suffixes so subdomains like
// api.example.co.uk derive example.co.uk rather than co.uk.
var multiPartTLDs = map[string]bool{
	"co.uk": true, "org.uk": true, "ac.uk": true, "gov.uk": true,
	"com.cn": true, "net.cn": true, "org.cn": true, "gov.cn": true, "edu.cn": true,
	"com.hk": true, "com.tw": true, "com.sg": true, "com.au": true,
	"co.jp": true, "ne.jp": true, "or.jp": true, "co.kr": true,
	"com.br": true, "co.in": true, "co.nz": true, "com.mx": true,
}

// iconCache is a byte-bounded LRU of fetched icon data URLs.
type iconCache struct {
	mu       sync.Mutex
	cap      int
	ll       *list.List
	items    map[string]*list.Element
	bytes    int
	maxBytes int
}

type iconCacheEntry struct {
	key     string
	dataURL string
	bytes   int
}

func newIconCache(capacity int) *iconCache {
	if capacity <= 0 {
		capacity = 64
	}
	return &iconCache{
		cap:      capacity,
		ll:       list.New(),
		items:    make(map[string]*list.Element),
		maxBytes: 16 << 20,
	}
}

func (c *iconCache) get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.ll.MoveToFront(el)
		return el.Value.(*iconCacheEntry).dataURL, true
	}
	return "", false
}

func (c *iconCache) put(key, dataURL string) {
	if len(dataURL) > MaxIconDataURLBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		ent := el.Value.(*iconCacheEntry)
		c.bytes -= ent.bytes
		ent.dataURL = dataURL
		ent.bytes = len(dataURL)
		c.bytes += ent.bytes
		c.ll.MoveToFront(el)
	} else {
		el := c.ll.PushFront(&iconCacheEntry{key: key, dataURL: dataURL, bytes: len(dataURL)})
		c.items[key] = el
		c.bytes += len(dataURL)
	}
	for c.ll.Len() > c.cap || c.bytes > c.maxBytes {
		back := c.ll.Back()
		if back == nil {
			break
		}
		c.ll.Remove(back)
		ent := back.Value.(*iconCacheEntry)
		delete(c.items, ent.key)
		c.bytes -= ent.bytes
	}
}

func (c *iconCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

type iconResult struct {
	OK        bool   `json:"ok"`
	DataURL   string `json:"dataUrl"`
	SourceURL string `json:"sourceUrl,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

type iconParams struct {
	URL string `json:"url"`
}

func (b *Bridge) handleIcon(ctx context.Context, raw json.RawMessage) (iconResult, error) {
	var p iconParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return iconResult{}, invalidParams("params", "invalid bridge.icon params: "+err.Error())
	}
	rawURL := strings.TrimSpace(p.URL)
	if rawURL == "" {
		return iconResult{}, invalidParams("url", "url is required")
	}
	if strings.HasPrefix(rawURL, "data:image/") {
		if len(rawURL) > MaxIconDataURLBytes {
			return iconResult{OK: false, Detail: "icon data URL exceeds 512 KiB"}, nil
		}
		return iconResult{OK: true, DataURL: rawURL}, nil
	}
	if cached, ok := b.icons.get(rawURL); ok {
		return iconResult{OK: true, DataURL: cached, SourceURL: rawURL}, nil
	}
	res := fetchIcon(ctx, rawURL)
	if res.OK {
		b.icons.put(rawURL, res.DataURL)
	}
	return res, nil
}

func fetchIcon(ctx context.Context, rawURL string) iconResult {
	parsed, err := validateIconURL(rawURL)
	if err != nil {
		return iconResult{OK: false, Detail: err.Error()}
	}
	fetchCtx, cancel := context.WithTimeout(ctx, iconFetchTimeout)
	defer cancel()
	client := newIconHTTPClient()

	origins := []string{originOf(parsed)}
	if rootOrigin := deriveRootOrigin(parsed); rootOrigin != "" && rootOrigin != origins[0] {
		origins = append(origins, rootOrigin)
	}
	tried := make(map[string]bool)
	var lastDetail string

	directPaths := []string{"/favicon.ico", "/favicon.png", "/favicon.svg"}
	for _, p := range directPaths {
		if res, ok, detail := tryFetchIconCandidate(fetchCtx, client, origins[0]+p, tried); ok {
			return res
		} else if detail != "" {
			lastDetail = detail
		}
		if fetchCtx.Err() != nil {
			return iconResult{OK: false, Detail: "icon fetch timed out"}
		}
	}
	if res, ok, detail := tryDiscoverFromHTML(fetchCtx, client, origins[0]+"/", tried); ok {
		return res
	} else if detail != "" {
		lastDetail = detail
	}
	if fetchCtx.Err() != nil {
		return iconResult{OK: false, Detail: "icon fetch timed out"}
	}
	if len(origins) > 1 {
		rootOrigin := origins[1]
		for _, p := range directPaths {
			if res, ok, detail := tryFetchIconCandidate(fetchCtx, client, rootOrigin+p, tried); ok {
				return res
			} else if detail != "" {
				lastDetail = detail
			}
			if fetchCtx.Err() != nil {
				return iconResult{OK: false, Detail: "icon fetch timed out"}
			}
		}
		if res, ok, detail := tryDiscoverFromHTML(fetchCtx, client, rootOrigin+"/", tried); ok {
			return res
		} else if detail != "" {
			lastDetail = detail
		}
	}
	if fetchCtx.Err() != nil {
		return iconResult{OK: false, Detail: "icon fetch timed out"}
	}
	if lastDetail == "" {
		lastDetail = "no valid icon found"
	}
	return iconResult{OK: false, Detail: lastDetail}
}

func validateIconURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, errors.New("url must use http:// or https:// scheme")
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, errors.New("url must include a valid host")
	}
	u.Scheme = scheme
	return u, nil
}

func newIconHTTPClient() *http.Client {
	return &http.Client{
		Timeout: iconFetchTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= iconMaxRedirects {
				return fmt.Errorf("stopped after %d redirects", iconMaxRedirects)
			}
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			return nil
		},
	}
}

func originOf(u *url.URL) string { return u.Scheme + "://" + u.Host }

func deriveRootOrigin(u *url.URL) string {
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" || host == "localhost" || net.ParseIP(host) != nil {
		return ""
	}
	parts := strings.Split(host, ".")
	if len(parts) <= 2 {
		return ""
	}
	lastTwo := parts[len(parts)-2] + "." + parts[len(parts)-1]
	keep := 2
	if multiPartTLDs[lastTwo] {
		keep = 3
	}
	if len(parts) <= keep {
		return ""
	}
	rootHost := strings.Join(parts[len(parts)-keep:], ".")
	return u.Scheme + "://" + rootHost
}

func tryFetchIconCandidate(ctx context.Context, client *http.Client, candidateURL string, tried map[string]bool) (iconResult, bool, string) {
	if tried[candidateURL] {
		return iconResult{}, false, ""
	}
	tried[candidateURL] = true
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, candidateURL, nil)
	if err != nil {
		return iconResult{}, false, "invalid candidate url"
	}
	req.Header.Set("User-Agent", iconFetchUserName)
	req.Header.Set("Accept", "image/png,image/svg+xml,image/webp,image/x-icon,image/vnd.microsoft.icon,image/jpeg,image/*;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return iconResult{}, false, fmt.Sprintf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return iconResult{}, false, fmt.Sprintf("http %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, iconMaxBytes+1))
	if err != nil {
		return iconResult{}, false, fmt.Sprintf("read body: %v", err)
	}
	if len(data) == 0 {
		return iconResult{}, false, "empty icon response"
	}
	if len(data) > iconMaxBytes {
		return iconResult{}, false, fmt.Sprintf("icon exceeds %d byte limit", iconMaxBytes)
	}
	mimeType, ok := detectIconMIME(resp.Header.Get("Content-Type"), data)
	if !ok {
		return iconResult{}, false, "response is not a supported image"
	}
	encoded := base64.StdEncoding.EncodeToString(data)
	dataURL := "data:" + mimeType + ";base64," + encoded
	if len(dataURL) > MaxIconDataURLBytes {
		return iconResult{}, false, "icon data URL exceeds 512 KiB"
	}
	sourceURL := candidateURL
	if resp.Request != nil && resp.Request.URL != nil {
		sourceURL = resp.Request.URL.String()
	}
	return iconResult{OK: true, DataURL: dataURL, SourceURL: sourceURL}, true, ""
}

func tryDiscoverFromHTML(ctx context.Context, client *http.Client, pageURL string, tried map[string]bool) (iconResult, bool, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return iconResult{}, false, ""
	}
	req.Header.Set("User-Agent", iconFetchUserName)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1")
	resp, err := client.Do(req)
	if err != nil {
		return iconResult{}, false, fmt.Sprintf("html request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return iconResult{}, false, fmt.Sprintf("html http %d", resp.StatusCode)
	}
	htmlBytes, err := io.ReadAll(io.LimitReader(resp.Body, iconMaxHTMLBytes))
	if err != nil || len(htmlBytes) == 0 {
		return iconResult{}, false, ""
	}
	baseURL := resp.Request.URL
	if baseURL == nil {
		baseURL, _ = url.Parse(pageURL)
	}
	links := extractIconLinks(string(htmlBytes), baseURL)
	var lastDetail string
	for _, href := range links {
		if res, ok, detail := tryFetchIconCandidate(ctx, client, href, tried); ok {
			return res, true, ""
		} else if detail != "" {
			lastDetail = detail
		}
		if ctx.Err() != nil {
			return iconResult{}, false, "icon fetch timed out"
		}
	}
	return iconResult{}, false, lastDetail
}

type iconLinkCandidate struct {
	url      string
	priority int
	order    int
}

func extractIconLinks(html string, base *url.URL) []string {
	matches := reLinkTag.FindAllString(html, -1)
	if len(matches) == 0 {
		return nil
	}
	var candidates []iconLinkCandidate
	for idx, tag := range matches {
		attrs := parseHTMLAttrs(tag)
		rel := strings.ToLower(strings.TrimSpace(attrs["rel"]))
		href := strings.TrimSpace(attrs["href"])
		if rel == "" || href == "" {
			continue
		}
		prio := iconRelPriority(rel)
		if prio == 0 {
			continue
		}
		resolved := resolveIconHref(base, href)
		if resolved == "" {
			continue
		}
		candidates = append(candidates, iconLinkCandidate{url: resolved, priority: prio, order: idx})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].priority != candidates[j].priority {
			return candidates[i].priority < candidates[j].priority
		}
		return candidates[i].order < candidates[j].order
	})
	seen := make(map[string]bool, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		if !seen[c.url] {
			seen[c.url] = true
			out = append(out, c.url)
		}
	}
	return out
}

func parseHTMLAttrs(tag string) map[string]string {
	attrs := make(map[string]string)
	for _, m := range reHTMLAttr.FindAllStringSubmatch(tag, -1) {
		key := strings.ToLower(m[1])
		val := m[2]
		if val == "" {
			val = m[3]
		}
		if val == "" {
			val = m[4]
		}
		attrs[key] = val
	}
	return attrs
}

func iconRelPriority(rel string) int {
	tokens := strings.Fields(rel)
	hasIcon := false
	hasShortcut := false
	for _, tok := range tokens {
		switch tok {
		case "apple-touch-icon", "apple-touch-icon-precomposed":
			return 1
		case "shortcut":
			hasShortcut = true
		case "icon":
			hasIcon = true
		}
	}
	if hasIcon && hasShortcut {
		return 2
	}
	if hasIcon {
		return 3
	}
	return 0
}

func resolveIconHref(base *url.URL, href string) string {
	ref, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if base != nil {
		ref = base.ResolveReference(ref)
	}
	scheme := strings.ToLower(ref.Scheme)
	if (scheme != "http" && scheme != "https") || ref.Host == "" {
		return ""
	}
	return ref.String()
}

func detectIconMIME(contentType string, data []byte) (string, bool) {
	if looksLikeHTML(data) {
		return "", false
	}
	if mime := detectMagicMIME(data); mime != "" {
		return mime, true
	}
	if looksLikeSVG(data) {
		return "image/svg+xml", true
	}
	ct := normalizeContentType(contentType)
	if ct == "image/x-icon" || ct == "image/vnd.microsoft.icon" {
		if len(data) >= 4 && data[0] == 0x00 && data[1] == 0x00 && (data[2] == 0x01 || data[2] == 0x02) && data[3] == 0x00 {
			return ct, true
		}
	}
	return "", false
}

func detectMagicMIME(data []byte) string {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}) {
		return "image/png"
	}
	if len(data) >= 4 && data[0] == 0x00 && data[1] == 0x00 && data[2] == 0x01 && data[3] == 0x00 {
		return "image/x-icon"
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg"
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp"
	}
	return ""
}

func looksLikeSVG(data []byte) bool {
	prefix := data
	if len(prefix) > 1024 {
		prefix = prefix[:1024]
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(prefix, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 || trimmed[0] != '<' {
		return false
	}
	return reSVGTag.Match(trimmed)
}

func looksLikeHTML(data []byte) bool {
	prefix := data
	if len(prefix) > 512 {
		prefix = prefix[:512]
	}
	lower := strings.ToLower(strings.TrimSpace(string(bytes.TrimPrefix(prefix, []byte{0xEF, 0xBB, 0xBF}))))
	return strings.HasPrefix(lower, "<!doctype html") ||
		strings.HasPrefix(lower, "<html") ||
		strings.HasPrefix(lower, "<head") ||
		strings.HasPrefix(lower, "<body")
}

func normalizeContentType(ct string) string {
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = ct[:idx]
	}
	return strings.ToLower(strings.TrimSpace(ct))
}
