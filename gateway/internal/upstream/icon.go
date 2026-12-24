package upstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

const (
	iconFetchTimeout  = 5 * time.Second
	iconMaxRedirects  = 3
	iconMaxHTMLBytes  = 64 * 1024
	iconFetchUserName = "Kettu-Gateway/0.2"
)

var (
	reLinkTag  = regexp.MustCompile(`(?is)<link\s[^>]*>`)
	reHTMLAttr = regexp.MustCompile(`(?is)([a-zA-Z_:][-a-zA-Z0-9_:.]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+))`)
	reSVGTag   = regexp.MustCompile(`(?is)<svg(?:[\s>]|$)`)
)

// multiPartTLDs covers common second-level public suffixes so subdomains like
// "api.example.co.uk" or "api.foo.com.cn" derive "example.co.uk" / "foo.com.cn"
// rather than "co.uk" / "com.cn".
var multiPartTLDs = map[string]bool{
	"co.uk": true, "org.uk": true, "ac.uk": true, "gov.uk": true,
	"com.cn": true, "net.cn": true, "org.cn": true, "gov.cn": true, "edu.cn": true,
	"com.hk": true, "com.tw": true, "com.sg": true, "com.au": true,
	"co.jp": true, "ne.jp": true, "or.jp": true, "co.kr": true,
	"com.br": true, "co.in": true, "co.nz": true, "com.mx": true,
}

// FetchIcon automatically fetches a website's favicon/icon for rawURL (an API baseUrl or
// homepage URL) and returns it encoded as a base64 data: URL.
//
// It never writes to disk and never forwards credentials. All network/parsing failures return
// FetchIconResult{OK: false, Detail: "..."} so callers can gracefully fall back to a monogram badge.
func FetchIcon(ctx context.Context, client *http.Client, rawURL string) types.FetchIconResult {
	parsed, err := ValidateIconURL(rawURL)
	if err != nil {
		return types.FetchIconResult{OK: false, Detail: err.Error()}
	}

	fetchCtx, cancel := context.WithTimeout(ctx, iconFetchTimeout)
	defer cancel()

	httpClient := newIconHTTPClient(client)

	origins := []string{originOf(parsed)}
	if rootOrigin := deriveRootOrigin(parsed); rootOrigin != "" && rootOrigin != origins[0] {
		origins = append(origins, rootOrigin)
	}

	tried := make(map[string]bool)
	var lastDetail string

	// 1. Direct icon paths on the given origin.
	directPaths := []string{"/favicon.ico", "/favicon.png", "/favicon.svg"}
	for _, p := range directPaths {
		candidate := origins[0] + p
		if res, ok, detail := tryFetchIconCandidate(fetchCtx, httpClient, candidate, tried); ok {
			return res
		} else if detail != "" {
			lastDetail = detail
		}
		if fetchCtx.Err() != nil {
			return types.FetchIconResult{OK: false, Detail: "icon fetch timed out"}
		}
	}

	// 2. Discover <link rel="...icon..."> from the given origin's homepage HTML.
	if res, ok, detail := tryDiscoverFromHTML(fetchCtx, httpClient, origins[0]+"/", tried); ok {
		return res
	} else if detail != "" {
		lastDetail = detail
	}
	if fetchCtx.Err() != nil {
		return types.FetchIconResult{OK: false, Detail: "icon fetch timed out"}
	}

	// 3. Subdomain fallback: try root domain's favicon paths and homepage HTML <link rel="icon">.
	if len(origins) > 1 {
		rootOrigin := origins[1]
		for _, p := range directPaths {
			candidate := rootOrigin + p
			if res, ok, detail := tryFetchIconCandidate(fetchCtx, httpClient, candidate, tried); ok {
				return res
			} else if detail != "" {
				lastDetail = detail
			}
			if fetchCtx.Err() != nil {
				return types.FetchIconResult{OK: false, Detail: "icon fetch timed out"}
			}
		}
		if res, ok, detail := tryDiscoverFromHTML(fetchCtx, httpClient, rootOrigin+"/", tried); ok {
			return res
		} else if detail != "" {
			lastDetail = detail
		}
	}

	if fetchCtx.Err() != nil {
		return types.FetchIconResult{OK: false, Detail: "icon fetch timed out"}
	}
	if lastDetail == "" {
		lastDetail = "no valid icon found"
	}
	return types.FetchIconResult{OK: false, Detail: lastDetail}
}

// ValidateIconURL checks that rawURL is a valid http:// or https:// URL with a non-empty host.
func ValidateIconURL(rawURL string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, errors.New("url is required")
	}
	u, err := url.Parse(trimmed)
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

// newIconHTTPClient creates a lightweight shallow copy of base that shares its Transport
// (connection pool) while enforcing the 3-redirect limit and stripping credentials on redirect.
func newIconHTTPClient(base *http.Client) *http.Client {
	c := &http.Client{
		Timeout: iconFetchTimeout,
	}
	if base != nil {
		c.Transport = base.Transport
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= iconMaxRedirects {
			return fmt.Errorf("stopped after %d redirects", iconMaxRedirects)
		}
		// Never leak credentials or cookies across redirects.
		req.Header.Del("Authorization")
		req.Header.Del("Cookie")
		return nil
	}
	return c
}

func originOf(u *url.URL) string {
	return u.Scheme + "://" + u.Host
}

// deriveRootOrigin extracts the registrable root domain origin when u.Hostname() is a subdomain
// (e.g. "https://api.deepseek.com/v1" -> "https://deepseek.com",
// "https://ark.cn-beijing.volces.com" -> "https://volces.com").
// Returns "" for IPs, localhost, single-label hosts, or hosts that are already at the root domain.
func deriveRootOrigin(u *url.URL) string {
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" || host == "localhost" || net.ParseIP(host) != nil {
		return ""
	}
	parts := strings.Split(host, ".")
	if len(parts) <= 2 {
		return ""
	}

	// Handle common 2-part public suffixes like co.uk / com.cn.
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

func tryFetchIconCandidate(
	ctx context.Context,
	client *http.Client,
	candidateURL string,
	tried map[string]bool,
) (types.FetchIconResult, bool, string) {
	if tried[candidateURL] {
		return types.FetchIconResult{}, false, ""
	}
	tried[candidateURL] = true

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, candidateURL, nil)
	if err != nil {
		return types.FetchIconResult{}, false, "invalid candidate url"
	}
	req.Header.Set("User-Agent", iconFetchUserName)
	req.Header.Set("Accept", "image/png,image/svg+xml,image/webp,image/x-icon,image/vnd.microsoft.icon,image/jpeg,image/*;q=0.8")

	resp, err := client.Do(req)
	if err != nil {
		return types.FetchIconResult{}, false, fmt.Sprintf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return types.FetchIconResult{}, false, fmt.Sprintf("http %d", resp.StatusCode)
	}

	// Read at most MaxIconBytes + 1 to detect oversized responses without buffering unbounded data.
	data, err := io.ReadAll(io.LimitReader(resp.Body, types.MaxIconBytes+1))
	if err != nil {
		return types.FetchIconResult{}, false, fmt.Sprintf("read body: %v", err)
	}
	if len(data) == 0 {
		return types.FetchIconResult{}, false, "empty icon response"
	}
	if len(data) > types.MaxIconBytes {
		return types.FetchIconResult{}, false, fmt.Sprintf("icon exceeds %d byte limit", types.MaxIconBytes)
	}

	mimeType, ok := detectIconMIME(resp.Header.Get("Content-Type"), data)
	if !ok {
		return types.FetchIconResult{}, false, "response is not a supported image"
	}

	encoded := base64.StdEncoding.EncodeToString(data)
	sourceURL := candidateURL
	if resp.Request != nil && resp.Request.URL != nil {
		sourceURL = resp.Request.URL.String()
	}

	return types.FetchIconResult{
		OK:          true,
		IconDataURL: "data:" + mimeType + ";base64," + encoded,
		SourceURL:   sourceURL,
	}, true, ""
}

func tryDiscoverFromHTML(
	ctx context.Context,
	client *http.Client,
	pageURL string,
	tried map[string]bool,
) (types.FetchIconResult, bool, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return types.FetchIconResult{}, false, ""
	}
	req.Header.Set("User-Agent", iconFetchUserName)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1")

	resp, err := client.Do(req)
	if err != nil {
		return types.FetchIconResult{}, false, fmt.Sprintf("html request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return types.FetchIconResult{}, false, fmt.Sprintf("html http %d", resp.StatusCode)
	}

	htmlBytes, err := io.ReadAll(io.LimitReader(resp.Body, iconMaxHTMLBytes))
	if err != nil || len(htmlBytes) == 0 {
		return types.FetchIconResult{}, false, ""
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
			return types.FetchIconResult{}, false, "icon fetch timed out"
		}
	}
	return types.FetchIconResult{}, false, lastDetail
}

type iconLinkCandidate struct {
	url      string
	priority int
	order    int
}

// extractIconLinks scans HTML for <link ... rel="...icon..." href="..."> tags and returns
// resolved http(s) URLs ordered by priority: apple-touch-icon > shortcut icon > icon.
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
		candidates = append(candidates, iconLinkCandidate{
			url:      resolved,
			priority: prio,
			order:    idx,
		})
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

// iconRelPriority returns 1 for apple-touch-icon, 2 for shortcut icon, 3 for icon, 0 for non-icon.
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
	// Reject data:, javascript:, etc. — we only fetch http(s) icon URLs.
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

// detectIconMIME validates the response body against supported image magic bytes (or SVG markup)
// and Content-Type, rejecting HTML error pages disguised as 200 OK.
func detectIconMIME(contentType string, data []byte) (string, bool) {
	// Always reject obvious HTML documents even if Content-Type claims otherwise.
	if looksLikeHTML(data) {
		return "", false
	}

	// 1. Magic-byte detection takes precedence for binary image formats.
	if mime := detectMagicMIME(data); mime != "" {
		return mime, true
	}

	// 2. SVG markup detection.
	if looksLikeSVG(data) {
		return "image/svg+xml", true
	}

	// 3. Fallback to explicit supported image Content-Type for ICO/CUR variants.
	ct := normalizeContentType(contentType)
	if ct == "image/x-icon" || ct == "image/vnd.microsoft.icon" {
		if len(data) >= 4 && data[0] == 0x00 && data[1] == 0x00 && (data[2] == 0x01 || data[2] == 0x02) && data[3] == 0x00 {
			return ct, true
		}
	}

	return "", false
}

func detectMagicMIME(data []byte) string {
	// PNG: 89 50 4E 47 0D 0A 1A 0A
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}) {
		return "image/png"
	}
	// ICO: 00 00 01 00
	if len(data) >= 4 && data[0] == 0x00 && data[1] == 0x00 && data[2] == 0x01 && data[3] == 0x00 {
		return "image/x-icon"
	}
	// JPEG: FF D8 FF
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg"
	}
	// WebP: RIFF....WEBP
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
