package dashboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"9router/proxy/internal/config"
	"9router/proxy/internal/db"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/netguard"
	"9router/proxy/internal/proxy"
	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"
)

const (
	providerIconsDirName   = "provider-icons"
	providerIconMaxBytes   = 2 << 20
	providerHTMLMaxBytes   = 512 << 10
	providerManifestMaxB   = 128 << 10
	providerIconReqTimeout = 4 * time.Second
	providerIconJobTimeout = 10 * time.Second
	providerIconMaxProbes  = 10
	providerIconUA         = "Mozilla/5.0 (compatible; 9router/1.0)"
)

var providerIconMediaTypes = map[string]string{
	".png":  "image/png",
	".svg":  "image/svg+xml",
	".webp": "image/webp",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".ico":  "image/x-icon",
	".gif":  "image/gif",
}

// catalogDomainIcons maps well-known provider domains to bundled HD assets under web/public/providers/.
var catalogDomainIcons = []struct {
	suffix string
	asset  string
}{
	{"api.openai.com", "/providers/openai.png"},
	{"openai.com", "/providers/openai.png"},
	{"api.anthropic.com", "/providers/anthropic.png"},
	{"anthropic.com", "/providers/anthropic.png"},
	{"deepseek.com", "/providers/deepseek.png"},
	{"openrouter.ai", "/providers/openrouter.png"},
	{"groq.com", "/providers/groq.png"},
	{"together.xyz", "/providers/together.png"},
	{"together.ai", "/providers/together.png"},
	{"fireworks.ai", "/providers/fireworks.png"},
	{"mistral.ai", "/providers/mistral.png"},
	{"cohere.com", "/providers/cohere.png"},
	{"cohere.ai", "/providers/cohere.png"},
	{"nvidia.com", "/providers/nvidia.png"},
	{"x.ai", "/providers/xai.png"},
	{"generativelanguage.googleapis.com", "/providers/gemini.png"},
	{"ai.google.dev", "/providers/gemini.png"},
	{"aiplatform.googleapis.com", "/providers/vertex.png"},
	{"openai.azure.com", "/providers/azure.png"},
	{"cognitiveservices.azure.com", "/providers/azure.png"},
	{"services.ai.azure.com", "/providers/azure.png"},
	{"perplexity.ai", "/providers/perplexity.png"},
	{"chutes.ai", "/providers/chutes.png"},
	{"novita.ai", "/providers/novita.png"},
	{"nebius.com", "/providers/nebius.png"},
	{"nebius.ai", "/providers/nebius.png"},
	{"sambanova.ai", "/providers/sambanova.png"},
	{"cerebras.ai", "/providers/cerebras.png"},
	{"hyperbolic.xyz", "/providers/hyperbolic.png"},
	{"hyperbolic.ai", "/providers/hyperbolic.png"},
	{"featherless.ai", "/providers/featherless.png"},
	{"huggingface.co", "/providers/huggingface.png"},
	{"siliconflow.cn", "/providers/siliconflow.png"},
	{"siliconflow.com", "/providers/siliconflow.png"},
	{"bigmodel.cn", "/providers/glm.png"},
	{"z.ai", "/providers/glm.png"},
	{"minimax.chat", "/providers/minimax.png"},
	{"minimax.io", "/providers/minimax.png"},
	{"minimaxi.com", "/providers/minimax.png"},
	{"moonshot.cn", "/providers/kimi.png"},
	{"moonshot.ai", "/providers/kimi.png"},
	{"kimi.com", "/providers/kimi.png"},
	{"dashscope.aliyuncs.com", "/providers/qwen.png"},
	{"dashscope-intl.aliyuncs.com", "/providers/qwen.png"},
	{"volces.com", "/providers/volcengine-ark.png"},
	{"vercel.sh", "/providers/vercel-ai-gateway.png"},
	{"gateway.ai.cloudflare.com", "/providers/cloudflare-ai.png"},
	{"ollama.com", "/providers/ollama.png"},
	{"venice.ai", "/providers/venice.png"},
	{"synthetic.new", "/providers/synthetic.png"},
	{"reka.ai", "/providers/reka.png"},
	{"xiaomimimo.com", "/providers/xiaomi-mimo.png"},
	{"longcat.chat", "/providers/longcat.png"},
	{"sumopod.com", "/providers/sumopod.png"},
	{"requesty.ai", "/providers/requesty.png"},
	{"nano-gpt.com", "/providers/nanogpt.png"},
	{"jina.ai", "/providers/jina-ai.png"},
	{"bytepluses.com", "/providers/byteplus.png"},
}

type providerIconCandidate struct {
	rawURL string
	score  int
}

// matchCatalogProviderIcon returns a bundled HD /providers/* path when baseURL matches a known provider host/port.
func matchCatalogProviderIcon(rawBaseURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawBaseURL))
	if err != nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "" {
		return ""
	}
	if parsed.Port() == "11434" {
		return "/providers/ollama-local.png"
	}
	for _, entry := range catalogDomainIcons {
		if host == entry.suffix || strings.HasSuffix(host, "."+entry.suffix) {
			return entry.asset
		}
	}
	return ""
}

// validateCustomProviderIconURL verifies an operator-supplied icon URL override.
func validateCustomProviderIconURL(ctx context.Context, raw string, allowPrivate bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "/providers/") || strings.HasPrefix(trimmed, "/uploads/") {
		if strings.Contains(trimmed, "..") || strings.Contains(trimmed, "\\") {
			return "", errors.New("invalid icon path")
		}
		ext := strings.ToLower(filepath.Ext(strings.SplitN(trimmed, "?", 2)[0]))
		if _, ok := providerIconMediaTypes[ext]; !ok {
			return "", errors.New("unsupported icon file extension")
		}
		return trimmed, nil
	}
	if !isValidHTTPURL(trimmed) {
		return "", errors.New("custom icon URL must be an http(s) URL or /providers/ asset")
	}
	if handlerutil.IsCloudMetadataURL(ctx, trimmed) {
		return "", errors.New("custom icon URL is not allowed")
	}
	if !allowPrivate {
		if err := handlerutil.AssertPublicURL(trimmed); err != nil {
			return "", errors.New("custom icon URL is not allowed")
		}
	}
	return trimmed, nil
}

// resolvedNodeIconURL chooses the active display URL for a provider node.
func resolvedNodeIconURL(nodeID string, data *db.ProviderNodeData) string {
	if data == nil {
		return ""
	}
	if custom := strings.TrimSpace(data.IconURL); custom != "" {
		return custom
	}
	if detected := strings.TrimSpace(data.DetectedIconURL); detected != "" {
		if strings.HasPrefix(detected, "/api/provider-nodes/") {
			if _, _, ok := readCachedProviderIcon(nodeID); ok {
				return detected
			}
		} else {
			return detected
		}
	}
	return matchCatalogProviderIcon(data.BaseURL)
}

func providerIconsDir() (string, error) {
	dir := filepath.Join(config.ResolveDataDir(), providerIconsDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

func providerIconCacheKey(nodeID string) string {
	sum := sha256.Sum256([]byte(nodeID))
	return hex.EncodeToString(sum[:12])
}

func writeCachedProviderIcon(nodeID, ext string, body []byte) error {
	if _, ok := providerIconMediaTypes[ext]; !ok {
		return errors.New("unsupported image extension")
	}
	dir, err := providerIconsDir()
	if err != nil {
		return err
	}
	key := providerIconCacheKey(nodeID)
	targetName := key + ext
	tmp, err := os.CreateTemp(dir, ".provider-icon-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, filepath.Join(dir, targetName)); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	for otherExt := range providerIconMediaTypes {
		if otherExt == ext {
			continue
		}
		_ = os.Remove(filepath.Join(dir, key+otherExt))
	}
	return nil
}

func readCachedProviderIcon(nodeID string) (string, string, bool) {
	dir, err := providerIconsDir()
	if err != nil {
		return "", "", false
	}
	key := providerIconCacheKey(nodeID)
	for ext, mediaType := range providerIconMediaTypes {
		candidate := filepath.Join(dir, key+ext)
		stat, err := os.Stat(candidate)
		if err == nil && !stat.IsDir() && stat.Size() > 0 {
			return candidate, mediaType, true
		}
	}
	return "", "", false
}

func deleteCachedProviderIcon(nodeID string) {
	if nodeID == "" {
		return
	}
	dir, err := providerIconsDir()
	if err != nil {
		return
	}
	key := providerIconCacheKey(nodeID)
	for ext := range providerIconMediaTypes {
		_ = os.Remove(filepath.Join(dir, key+ext))
	}
}

func renameCachedProviderIcon(oldID, newID string) {
	if oldID == "" || newID == "" || oldID == newID {
		return
	}
	srcPath, _, ok := readCachedProviderIcon(oldID)
	if !ok {
		return
	}
	ext := strings.ToLower(filepath.Ext(srcPath))
	body, err := os.ReadFile(srcPath)
	if err != nil {
		return
	}
	if writeCachedProviderIcon(newID, ext, body) == nil {
		deleteCachedProviderIcon(oldID)
	}
}

// providerIconCandidateOrigins computes ordered web origins to inspect for a base URL.
// It checks the endpoint origin first (for self-hosted gateways serving their own UI),
// then falls back to the registrable apex domain via the Public Suffix List when the
// base URL lives under an API subdomain such as api.vendor.com.
func providerIconCandidateOrigins(rawBaseURL string) []string {
	parsed, err := url.Parse(strings.TrimSpace(rawBaseURL))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil
	}
	seen := make(map[string]struct{}, 4)
	out := make([]string, 0, 4)
	add := func(origin string) {
		if _, exists := seen[origin]; exists {
			return
		}
		seen[origin] = struct{}{}
		out = append(out, origin)
	}

	add(parsed.Scheme + "://" + parsed.Host)

	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "" || netguard.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return out
	}
	apex, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil || apex == "" || apex == host {
		return out
	}
	add("https://" + apex)
	if host != "www."+apex {
		add("https://www." + apex)
	}
	return out
}

var iconAssertPublicURL = handlerutil.AssertPublicURL

func isAllowedIconTarget(ctx context.Context, rawURL, baseHost string, allowPrivate bool) bool {
	if !isValidHTTPURL(rawURL) || handlerutil.IsCloudMetadataURL(ctx, rawURL) {
		return false
	}
	if err := iconAssertPublicURL(rawURL); err == nil {
		return true
	}
	if !allowPrivate || baseHost == "" {
		return false
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	targetHost := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	return targetHost == baseHost
}

func newIconHTTPClient(baseURL, baseHost string, allowPrivate bool) *http.Client {
	// Always use proxy.NewSafeTransport (which enforces dial-time cloud metadata
	// blocking even when private networking is enabled) instead of cloning
	// http.DefaultTransport.
	tr := proxy.NewSafeTransport()
	return &http.Client{
		Transport: tr,
		Timeout:   providerIconReqTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if handlerutil.IsCloudMetadataURL(req.Context(), req.URL.String()) {
				return errors.New("redirect target blocked")
			}
			if !isAllowedIconTarget(req.Context(), req.URL.String(), baseHost, allowPrivate) {
				return errors.New("redirect target blocked")
			}
			return nil
		},
	}
}

func fetchLimitedURL(ctx context.Context, client *http.Client, targetURL, accept string, maxBytes int64) (body []byte, finalURL, contentType string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", "", err
	}
	req.Header.Set("User-Agent", providerIconUA)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, "", "", err
	}
	if int64(len(data)) > maxBytes {
		return nil, "", "", errors.New("response exceeds size limit")
	}
	resolved := targetURL
	if resp.Request != nil && resp.Request.URL != nil {
		resolved = resp.Request.URL.String()
	}
	return data, resolved, strings.ToLower(resp.Header.Get("Content-Type")), nil
}

func resolveRelativeHTTPURL(baseParsed *url.URL, rawRef string) string {
	ref := strings.TrimSpace(rawRef)
	if ref == "" || strings.HasPrefix(ref, "data:") || strings.HasPrefix(ref, "javascript:") {
		return ""
	}
	parsedRef, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	abs := baseParsed.ResolveReference(parsedRef)
	if abs.Scheme != "http" && abs.Scheme != "https" || abs.Host == "" {
		return ""
	}
	return abs.String()
}

func parseSizesMaxDim(sizes string) int {
	best := 0
	for _, tok := range strings.Fields(strings.ToLower(sizes)) {
		if tok == "any" {
			return 512
		}
		parts := strings.SplitN(tok, "x", 2)
		if len(parts) != 2 {
			continue
		}
		w, errW := strconv.Atoi(parts[0])
		h, errH := strconv.Atoi(parts[1])
		if errW != nil || errH != nil || w <= 0 || h <= 0 {
			continue
		}
		dim := max(w, h)
		if dim > best {
			best = dim
		}
	}
	if best > 512 {
		return 512
	}
	return best
}

func scoreIconCandidate(href, mimeType, relLower, sizes string, isFallback bool) int {
	lowerHref := strings.ToLower(strings.SplitN(href, "?", 2)[0])
	lowerMime := strings.ToLower(mimeType)
	isSVG := strings.Contains(lowerMime, "svg") || strings.HasSuffix(lowerHref, ".svg")

	score := 500
	if isFallback {
		score = 400
	}
	if isSVG {
		if isFallback {
			return 920
		}
		return 1100
	}

	if strings.Contains(relLower, "apple-touch-icon") {
		score += 180
	} else if strings.Contains(relLower, "fluid-icon") {
		score += 120
	}

	dim := parseSizesMaxDim(sizes)
	if dim > 0 {
		score += dim
	}

	switch {
	case strings.Contains(lowerMime, "png") || strings.HasSuffix(lowerHref, ".png"):
		score += 120
	case strings.Contains(lowerMime, "webp") || strings.HasSuffix(lowerHref, ".webp"):
		score += 110
	case strings.Contains(lowerMime, "jpeg") || strings.Contains(lowerMime, "jpg") || strings.HasSuffix(lowerHref, ".jpg") || strings.HasSuffix(lowerHref, ".jpeg"):
		score += 80
	case strings.Contains(lowerMime, "icon") || strings.HasSuffix(lowerHref, ".ico"):
		if dim < 64 {
			score -= 150
		}
	}
	return score
}

func parseHTMLIconsAndManifests(pageURL string, htmlBytes []byte) (candidates []providerIconCandidate, manifestURLs []string) {
	baseParsed, err := url.Parse(pageURL)
	if err != nil {
		return nil, nil
	}
	z := html.NewTokenizer(bytes.NewReader(htmlBytes))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		tn, hasAttr := z.TagName()
		tag := strings.ToLower(string(tn))
		if tag == "body" {
			break
		}
		if !hasAttr {
			continue
		}
		attrs := make(map[string]string)
		for {
			k, v, more := z.TagAttr()
			attrs[strings.ToLower(string(k))] = string(v)
			if !more {
				break
			}
		}
		if tag == "base" {
			if abs := resolveRelativeHTTPURL(baseParsed, attrs["href"]); abs != "" {
				if parsed, pErr := url.Parse(abs); pErr == nil {
					baseParsed = parsed
				}
			}
			continue
		}
		if tag != "link" {
			continue
		}
		href := resolveRelativeHTTPURL(baseParsed, attrs["href"])
		if href == "" {
			continue
		}
		relLower := strings.ToLower(attrs["rel"])
		relTokens := strings.Fields(relLower)
		hasRel := func(target string) bool {
			for _, tok := range relTokens {
				if tok == target {
					return true
				}
			}
			return false
		}
		if hasRel("manifest") {
			manifestURLs = append(manifestURLs, href)
			continue
		}
		if hasRel("mask-icon") {
			continue
		}
		if hasRel("icon") || hasRel("apple-touch-icon") || hasRel("apple-touch-icon-precomposed") || hasRel("fluid-icon") {
			candidates = append(candidates, providerIconCandidate{
				rawURL: href,
				score:  scoreIconCandidate(href, attrs["type"], relLower, attrs["sizes"], false),
			})
		}
	}
	return candidates, manifestURLs
}

func parseManifestIcons(manifestURL string, data []byte) []providerIconCandidate {
	baseParsed, err := url.Parse(manifestURL)
	if err != nil {
		return nil
	}
	var doc struct {
		Icons []struct {
			Src   string `json:"src"`
			Sizes string `json:"sizes"`
			Type  string `json:"type"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil
	}
	out := make([]providerIconCandidate, 0, len(doc.Icons))
	for _, ic := range doc.Icons {
		abs := resolveRelativeHTTPURL(baseParsed, ic.Src)
		if abs == "" {
			continue
		}
		out = append(out, providerIconCandidate{
			rawURL: abs,
			score:  scoreIconCandidate(abs, ic.Type, "manifest", ic.Sizes, false),
		})
	}
	return out
}

// detectImageAsset validates actual image magic bytes or SVG markup so HTML catch-all
// error pages served with 200 OK are rejected rather than cached as broken icons.
func detectImageAsset(data []byte) (ext, mediaType string, ok bool) {
	if len(data) == 0 {
		return "", "", false
	}
	if bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return ".png", "image/png", true
	}
	if bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}) {
		return ".jpg", "image/jpeg", true
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return ".webp", "image/webp", true
	}
	if bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")) {
		return ".gif", "image/gif", true
	}
	if len(data) >= 6 && data[0] == 0 && data[1] == 0 && data[2] == 1 && data[3] == 0 && binary.LittleEndian.Uint16(data[4:6]) > 0 {
		return ".ico", "image/x-icon", true
	}
	if isSVGPayload(data) {
		return ".svg", "image/svg+xml", true
	}
	return "", "", false
}

func isSVGPayload(data []byte) bool {
	s := strings.TrimPrefix(string(bytes.TrimSpace(data)), "\ufeff")
	for {
		s = strings.TrimSpace(s)
		switch {
		case strings.HasPrefix(s, "<?"):
			end := strings.Index(s, "?>")
			if end < 0 {
				return false
			}
			s = s[end+2:]
		case strings.HasPrefix(s, "<!--"):
			end := strings.Index(s, "-->")
			if end < 0 {
				return false
			}
			s = s[end+3:]
		default:
			lower := strings.ToLower(s)
			if strings.HasPrefix(lower, "<!doctype svg") {
				end := strings.Index(s, ">")
				if end < 0 {
					return false
				}
				s = s[end+1:]
				continue
			}
			if !strings.HasPrefix(lower, "<svg") {
				return false
			}
			if len(lower) > 4 && lower[4] != ' ' && lower[4] != '>' && lower[4] != '\t' && lower[4] != '\n' && lower[4] != '\r' {
				return false
			}
			return strings.Contains(lower, ">")
		}
	}
}

func collectOriginIconCandidates(ctx context.Context, client *http.Client, origin, baseHost string, allowPrivate bool) []providerIconCandidate {
	var all []providerIconCandidate
	if isAllowedIconTarget(ctx, origin, baseHost, allowPrivate) {
		body, finalURL, ct, err := fetchLimitedURL(ctx, client, origin+"/", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8", providerHTMLMaxBytes)
		if err == nil && (strings.Contains(ct, "html") || strings.Contains(ct, "xhtml") || ct == "") {
			htmlIcons, manifestURLs := parseHTMLIconsAndManifests(finalURL, body)
			all = append(all, htmlIcons...)
			for i, mURL := range manifestURLs {
				if i >= 2 || !isAllowedIconTarget(ctx, mURL, baseHost, allowPrivate) {
					continue
				}
				if mBody, resolvedMURL, _, mErr := fetchLimitedURL(ctx, client, mURL, "application/json,application/manifest+json,*/*;q=0.8", providerManifestMaxB); mErr == nil {
					all = append(all, parseManifestIcons(resolvedMURL, mBody)...)
				}
			}
		}
	}

	standardPaths := []struct {
		path  string
		score int
	}{
		{"/apple-touch-icon.png", 680},
		{"/favicon.svg", 920},
		{"/icon.svg", 910},
		{"/logo.svg", 900},
		{"/favicon.png", 520},
		{"/icon.png", 510},
		{"/logo.png", 490},
		{"/favicon.ico", 250},
	}
	for _, probe := range standardPaths {
		all = append(all, providerIconCandidate{
			rawURL: origin + probe.path,
			score:  probe.score,
		})
	}

	sort.SliceStable(all, func(i, j int) bool {
		return all[i].score > all[j].score
	})
	seen := make(map[string]struct{}, len(all))
	deduped := make([]providerIconCandidate, 0, len(all))
	for _, cand := range all {
		if _, ok := seen[cand.rawURL]; ok {
			continue
		}
		seen[cand.rawURL] = struct{}{}
		deduped = append(deduped, cand)
	}
	return deduped
}

func detectAndCacheProviderIcon(ctx context.Context, client *http.Client, nodeID, baseURL string, allowPrivate bool) (resolvedURL, source string, ok bool) {
	if catalogURL := matchCatalogProviderIcon(baseURL); catalogURL != "" {
		deleteCachedProviderIcon(nodeID)
		return catalogURL, "catalog", true
	}
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return "", "none", false
	}
	baseHost := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if client == nil {
		client = newIconHTTPClient(baseURL, baseHost, allowPrivate)
	}

	jobCtx, cancel := context.WithTimeout(ctx, providerIconJobTimeout)
	defer cancel()

	for _, origin := range providerIconCandidateOrigins(baseURL) {
		candidates := collectOriginIconCandidates(jobCtx, client, origin, baseHost, allowPrivate)
		attempts := 0
		for _, cand := range candidates {
			if attempts >= providerIconMaxProbes || jobCtx.Err() != nil {
				break
			}
			if !isAllowedIconTarget(jobCtx, cand.rawURL, baseHost, allowPrivate) {
				continue
			}
			attempts++
			data, _, _, fetchErr := fetchLimitedURL(jobCtx, client, cand.rawURL, "image/avif,image/webp,image/png,image/svg+xml,image/*;q=0.8,*/*;q=0.5", providerIconMaxBytes)
			if fetchErr != nil {
				continue
			}
			ext, _, valid := detectImageAsset(data)
			if !valid {
				continue
			}
			if err := writeCachedProviderIcon(nodeID, ext, data); err != nil {
				continue
			}
			sum := sha256.Sum256(data)
			version := hex.EncodeToString(sum[:4])
			return "/api/provider-nodes/" + url.PathEscape(nodeID) + "/icon?v=" + version, "fetched", true
		}
	}
	return "", "none", false
}

// HandleDetectProviderNodeIcon handles POST /api/provider-nodes/{id}/icon/detect.
func (h *DashboardHandler) HandleDetectProviderNodeIcon(w http.ResponseWriter, r *http.Request) {
	h.detectProviderNodeIconWithClient(w, r, h.iconClient)
}

func (h *DashboardHandler) detectProviderNodeIconWithClient(w http.ResponseWriter, r *http.Request, client *http.Client) {
	id := getURLParam(r, "id")
	if id == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "missing node id")
		return
	}
	node, nodeData, err := h.Repo.GetProviderNodeByID(id)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if node == nil {
		handlerutil.WriteJSONError(w, http.StatusNotFound, "provider node not found")
		return
	}
	data := db.ProviderNodeData{}
	if nodeData != nil {
		data = *nodeData
	}

	nodeType := ""
	if node.Type != nil {
		nodeType = *node.Type
	}
	nodeName := ""
	if node.Name != nil {
		nodeName = *node.Name
	}

	allowPrivate := nodeRequestIsLocal(r) || proxy.IsPrivateNetworkingAllowed()
	resolved, source, ok := detectAndCacheProviderIcon(r.Context(), client, id, data.BaseURL, allowPrivate)
	if !ok {
		deleteCachedProviderIcon(id)
		resolved = ""
	}
	data.DetectedIconURL = resolved
	data.DetectedIconBaseURL = data.BaseURL
	data.DetectedIconCheckedAt = time.Now().UTC().Format(time.RFC3339)

	encoded, err := json.Marshal(data)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	updated, err := h.Repo.UpdateProviderNode(id, nodeName, string(encoded))
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	resp := h.buildProviderNodeResponse(r.Context(), updated, nodeType, nodeName, &data, true)
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"node":     resp,
		"iconUrl":  resp.IconURL,
		"detected": ok,
		"source":   source,
	})
}

// HandleGetProviderNodeIcon handles GET /api/provider-nodes/{id}/icon.
func (h *DashboardHandler) HandleGetProviderNodeIcon(w http.ResponseWriter, r *http.Request) {
	id := getURLParam(r, "id")
	if id == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "missing node id")
		return
	}
	filePath, mediaType, ok := readCachedProviderIcon(id)
	if !ok {
		handlerutil.WriteJSONError(w, http.StatusNotFound, "icon not found")
		return
	}
	f, err := os.Open(filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			handlerutil.WriteJSONError(w, http.StatusNotFound, "icon not found")
			return
		}
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = f.Close() }()

	stat, err := f.Stat()
	if err != nil || stat.IsDir() {
		handlerutil.WriteJSONError(w, http.StatusNotFound, "icon not found")
		return
	}

	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if mediaType == "image/svg+xml" {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	}
	http.ServeContent(w, r, filepath.Base(filePath), stat.ModTime(), f)
}
