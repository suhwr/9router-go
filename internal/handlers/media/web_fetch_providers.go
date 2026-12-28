package media

import (
	"bytes"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"9router/proxy/internal/handlers/chat"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
	"9router/proxy/internal/providers"
	"9router/proxy/internal/proxy"

	xhtml "golang.org/x/net/html"
)

const (
	directFetchMaxBytes    = 2 << 20 // 2 MiB raw HTML cap
	directFetchMaxRedirect = 5
	directFetchTimeout     = 15 * time.Second
)

// dispatchWebFetchProvider handles built-in web fetch providers that run
// directly in-process instead of proxying to an external extraction service.
func (h *MediaHandler) dispatchWebFetchProvider(w http.ResponseWriter, r *http.Request, body []byte, modelInfo *chat.ModelInfo) (bool, error) {
	switch modelInfo.Provider {
	case "direct":
		return true, h.handleDirectWebFetch(w, r, body)
	default:
		return false, nil
	}
}

func (h *MediaHandler) handleDirectWebFetch(w http.ResponseWriter, r *http.Request, body []byte) error {
	var req struct {
		URL           string `json:"url"`
		Format        string `json:"format"`
		MaxCharacters int    `json:"max_characters"`
	}
	if err := json.Unmarshal(body, &req); err != nil || strings.TrimSpace(req.URL) == "" {
		return searchError(http.StatusBadRequest, "missing or invalid url")
	}

	parsedURL, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return searchError(http.StatusBadRequest, "invalid url format")
	}
	if targetPrivate(r.Context(), parsedURL.Hostname()) {
		return searchError(http.StatusForbidden, "private IP blocked by SSRF protection")
	}

	fetchFmt := strings.ToLower(strings.TrimSpace(req.Format))
	if fetchFmt == "" {
		fetchFmt = "markdown"
	}
	if fetchFmt != "markdown" && fetchFmt != "text" && fetchFmt != "html" {
		return searchError(http.StatusBadRequest, "Unsupported format for direct. Supported: markdown, text, html")
	}

	startTime := time.Now()
	fetchClient := &http.Client{
		Transport: proxy.NewStrictSafeRoundTripper(),
		Timeout:   directFetchTimeout,
		CheckRedirect: func(nextReq *http.Request, via []*http.Request) error {
			if len(via) >= directFetchMaxRedirect {
				return fmt.Errorf("too many redirects")
			}
			if nextReq.URL.Scheme != "http" && nextReq.URL.Scheme != "https" {
				return fmt.Errorf("redirect to non-http scheme blocked")
			}
			if targetPrivate(nextReq.Context(), nextReq.URL.Hostname()) {
				return fmt.Errorf("redirect to private IP blocked by SSRF protection")
			}
			return nil
		},
	}

	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return searchError(http.StatusInternalServerError, err.Error())
	}
	httpReq.Header.Set("User-Agent", defaultWebSearchUserAgent)
	httpReq.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain,application/json;q=0.9,*/*;q=0.8")
	httpReq.Header.Set("Accept-Language", "en-US,en;q=0.9,id;q=0.8")

	resp, err := fetchClient.Do(httpReq)
	if err != nil {
		if strings.Contains(err.Error(), "SSRF") {
			return searchError(http.StatusForbidden, err.Error())
		}
		return searchError(http.StatusBadGateway, fmt.Sprintf("direct fetch failed: %v", err))
	}
	defer resp.Body.Close()

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, directFetchMaxBytes))
	if err != nil {
		return searchError(http.StatusBadGateway, fmt.Sprintf("read fetched body failed: %v", err))
	}
	if resp.StatusCode >= 400 {
		return searchError(resp.StatusCode, fmt.Sprintf("target URL returned HTTP %d", resp.StatusCode))
	}

	finalURL := parsedURL.String()
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	title := ""
	content := ""
	switch {
	case fetchFmt == "html":
		content = string(rawBytes)
		if strings.Contains(contentType, "html") {
			title, _ = extractHTMLTitleAndContent(rawBytes, false)
		}
	case strings.Contains(contentType, "html") || bodyLooksLikeHTML(rawBytes):
		title, content = extractHTMLTitleAndContent(rawBytes, fetchFmt == "markdown")
	default:
		content = strings.TrimSpace(string(rawBytes))
	}

	if req.MaxCharacters > 0 {
		content = truncateRunes(content, req.MaxCharacters)
	}

	log.Info("request", "POST /v1/web/fetch", "provider", "direct", "url", finalURL, "chars", len([]rune(content)))
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"provider":    "direct",
		"url":         parsedURL.String(),
		"final_url":   finalURL,
		"title":       title,
		"format":      fetchFmt,
		"content":     content,
		"text":        content,
		"status_code": resp.StatusCode,
		"metrics": map[string]any{
			"response_time_ms": time.Since(startTime).Milliseconds(),
		},
	})
	return nil
}

func bodyLooksLikeHTML(b []byte) bool {
	trimmed := strings.ToLower(strings.TrimSpace(string(b[:min(512, len(b))])))
	return strings.HasPrefix(trimmed, "<!doctype html") ||
		strings.HasPrefix(trimmed, "<html") ||
		strings.Contains(trimmed, "<body") ||
		strings.Contains(trimmed, "<head")
}

func extractHTMLTitleAndContent(raw []byte, asMarkdown bool) (string, string) {
	doc, err := xhtml.Parse(bytes.NewReader(raw))
	if err != nil {
		return "", cleanMultiLineWhitespace(string(raw))
	}

	var title string
	var sb strings.Builder

	skipTags := map[string]bool{
		"script":   true,
		"style":    true,
		"noscript": true,
		"svg":      true,
		"iframe":   true,
		"template": true,
		"head":     true,
	}

	blockTags := map[string]bool{
		"p": true, "div": true, "section": true, "article": true, "main": true,
		"br": true, "tr": true, "blockquote": true, "pre": true, "hr": true,
		"ul": true, "ol": true, "header": true, "footer": true, "aside": true,
	}

	var findTitle func(*xhtml.Node)
	findTitle = func(n *xhtml.Node) {
		if title != "" {
			return
		}
		if n.Type == xhtml.ElementNode && n.Data == "title" {
			title = cleanInlineWhitespace(extractNodeText(n))
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			findTitle(c)
		}
	}
	findTitle(doc)

	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode {
			if skipTags[n.Data] {
				return
			}
			if asMarkdown {
				switch n.Data {
				case "h1", "h2", "h3", "h4":
					level := int(n.Data[1] - '0')
					heading := cleanInlineWhitespace(extractNodeText(n))
					if heading != "" {
						sb.WriteString("\n\n")
						sb.WriteString(strings.Repeat("#", level))
						sb.WriteString(" ")
						sb.WriteString(heading)
						sb.WriteString("\n\n")
					}
					return
				case "li":
					item := cleanInlineWhitespace(extractNodeText(n))
					if item != "" {
						sb.WriteString("\n- ")
						sb.WriteString(item)
					}
					return
				case "a":
					href := strings.TrimSpace(nodeAttr(n, "href"))
					label := cleanInlineWhitespace(extractNodeText(n))
					if label != "" {
						if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
							sb.WriteString("[")
							sb.WriteString(label)
							sb.WriteString("](")
							sb.WriteString(href)
							sb.WriteString(")")
						} else {
							sb.WriteString(label)
						}
					}
					return
				}
			}
			if blockTags[n.Data] {
				sb.WriteString("\n")
			}
		} else if n.Type == xhtml.TextNode {
			text := strings.TrimSpace(n.Data)
			if text != "" {
				if sb.Len() > 0 {
					last := sb.String()[sb.Len()-1]
					if last != '\n' && last != ' ' && last != '(' && last != '[' {
						sb.WriteByte(' ')
					}
				}
				sb.WriteString(cleanInlineWhitespace(n.Data))
			}
			return
		}

		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == xhtml.ElementNode && blockTags[n.Data] {
			sb.WriteString("\n")
		}
	}
	walk(doc)

	return title, cleanMultiLineWhitespace(sb.String())
}

func cleanMultiLineWhitespace(s string) string {
	lines := strings.Split(s, "\n")
	var out []string
	blankRun := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			blankRun++
			if blankRun <= 1 && len(out) > 0 {
				out = append(out, "")
			}
			continue
		}
		blankRun = 0
		out = append(out, trimmed)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// normalizeBareWebModel ensures bare provider IDs or aliases sent to /v1/search,
// /v1/web/fetch, or /v1/scrape (such as "searxng", "jina-reader", "pplx", "bing",
// "ddg", "direct", "gemini", "openai") resolve directly to that provider instead
// of falling through to the default chat provider ("openai") when no DB connection
// is registered. Existing combo names and model aliases are preserved untouched.
func (h *MediaHandler) normalizeBareWebModel(endpoint, model string) string {
	if endpoint != "/v1/search" && endpoint != "/v1/web/fetch" && endpoint != "/v1/scrape" {
		return model
	}
	trimmed := strings.TrimSpace(model)
	if trimmed == "" || strings.Contains(trimmed, "/") {
		return model
	}
	if h != nil && h.Repo != nil {
		if combo, err := h.Repo.GetComboByName(trimmed); err == nil && combo != nil {
			return model
		}
		if alias, err := h.Repo.GetModelAlias(trimmed); err == nil && alias != "" {
			return model
		}
	}
	canonical := providers.ResolveAlias(trimmed)
	if _, ok := providers.KnownProviders[canonical]; !ok {
		return model
	}
	if endpoint == "/v1/search" {
		return canonical + "/search"
	}
	return canonical + "/fetch"
}

// prepareWebMediaForwardRequest builds provider-specific URL, HTTP method, body,
// and extra headers for generic HTTP-forwarded /v1/search and /v1/web/fetch providers.
func prepareWebMediaForwardRequest(
	endpoint, provider, targetURL, method string,
	origBody, finalBody []byte,
	providerCfg *providers.ProviderConfig,
	hasCustomBaseURL bool,
) (string, string, []byte, map[string]string, error) {
	extraHeaders := map[string]string{}

	if endpoint == "/v1/search" {
		if providerCfg != nil && providerCfg.SearchURL != "" && !hasCustomBaseURL {
			targetURL = providerCfg.SearchURL
			if providerCfg.SearchMethod != "" {
				method = strings.ToUpper(providerCfg.SearchMethod)
			} else {
				method = http.MethodPost
			}
		}
		var sReq struct {
			Query      string `json:"query"`
			Prompt     string `json:"prompt"`
			MaxResults int    `json:"max_results"`
		}
		_ = json.Unmarshal(origBody, &sReq)
		qText := strings.TrimSpace(sReq.Query)
		if qText == "" {
			qText = strings.TrimSpace(sReq.Prompt)
		}

		if provider == "keenable" && qText != "" {
			// Keenable rejects unknown params (model, mode). Forward only query.
			if b, err := json.Marshal(map[string]string{"query": qText}); err == nil {
				finalBody = b
			}
		} else if method == http.MethodGet && provider == "brave-search" {
			// Brave reads every parameter from the query string (count,
			// freshness, news lane); braveSearchParams is the upstream mapping.
			braveURL, err := braveSearchParams(targetURL, origBody)
			if err != nil {
				return targetURL, method, finalBody, extraHeaders, err
			}
			targetURL = braveURL
			finalBody = nil
		} else if method == http.MethodGet && provider == "specstream" {
			specstreamURL, err := specstreamSearchParams(targetURL, origBody)
			if err != nil {
				return targetURL, method, finalBody, extraHeaders, err
			}
			targetURL = specstreamURL
			finalBody = nil
		} else if method == http.MethodGet && provider == "desearch" {
			// Desearch reads ?query=...&start=... (offset 0-100), no body.
			desearchURL, err := desearchSearchParams(targetURL, origBody)
			if err != nil {
				return targetURL, method, finalBody, extraHeaders, err
			}
			targetURL = desearchURL
			finalBody = nil
		} else if method == http.MethodGet && provider == "jina-reader" {
			// Jina's search lane is a GET with the query in the path
			// (s.jina.ai/<query>); the POST body is unreadable upstream.
			jinaURL, err := jinaSearchParams(targetURL, origBody)
			if err != nil {
				return targetURL, method, finalBody, extraHeaders, err
			}
			targetURL = jinaURL
			finalBody = nil
			extraHeaders["X-Respond-With"] = "no-content"
		} else if method == http.MethodGet && qText != "" {
			if u, err := url.Parse(targetURL); err == nil {
				q := u.Query()
				q.Set("q", qText)
				if sReq.MaxResults > 0 {
					switch provider {
					case "brave-search":
						q.Set("count", strconv.Itoa(sReq.MaxResults))
					case "searchapi", "google-pse":
						q.Set("num", strconv.Itoa(sReq.MaxResults))
					}
				}
				u.RawQuery = q.Encode()
				targetURL = u.String()
			}
			finalBody = nil
		}
		return targetURL, method, finalBody, extraHeaders, nil
	}

	if endpoint == "/v1/web/fetch" && providerCfg != nil && providerCfg.FetchURL != "" {
		targetURL = providerCfg.FetchURL
		if providerCfg.FetchMethod != "" {
			method = strings.ToUpper(providerCfg.FetchMethod)
		} else {
			method = http.MethodPost
		}
		var fReq struct {
			URL    string `json:"url"`
			Format string `json:"format"`
		}
		_ = json.Unmarshal(origBody, &fReq)
		fetchFmt := strings.ToLower(strings.TrimSpace(fReq.Format))
		if fetchFmt == "" {
			fetchFmt = "markdown"
		}

		switch provider {
		case "ollama":
			if fReq.URL != "" {
				if b, err := json.Marshal(map[string]string{"url": fReq.URL}); err == nil {
					finalBody = b
				}
			}
		case "jina-reader", "jina":
			if fetchFmt != "markdown" && fetchFmt != "text" && fetchFmt != "html" {
				return "", "", nil, nil, fmt.Errorf("Unsupported format for %s. Supported: markdown, text, html", provider)
			}
			method = http.MethodPost
			extraHeaders["x-respond-with"] = fetchFmt
			extraHeaders["Accept"] = "application/json"
			extraHeaders["Content-Type"] = "application/json"
			if fReq.URL != "" {
				if b, err := json.Marshal(map[string]string{"url": fReq.URL}); err == nil {
					finalBody = b
				}
			}
		case "tavily":
			if fetchFmt != "markdown" && fetchFmt != "text" {
				return "", "", nil, nil, fmt.Errorf("Unsupported format for tavily. Supported: markdown, text")
			}
			tBody := map[string]any{
				"urls":          []string{fReq.URL},
				"extract_depth": "basic",
				"format":        fetchFmt,
			}
			if b, err := json.Marshal(tBody); err == nil {
				finalBody = b
			}
		case "keenable":
			// Keenable fetch is GET /v1/fetch with url as a query parameter.
			if method == http.MethodGet && fReq.URL != "" {
				if u, err := url.Parse(providerCfg.FetchURL); err == nil {
					q := u.Query()
					q.Set("url", fReq.URL)
					if fReq.Format != "" {
						q.Set("format", fReq.Format)
					}
					u.RawQuery = q.Encode()
					targetURL = u.String()
				}
				finalBody = nil
			}
		}
	}

	return targetURL, method, finalBody, extraHeaders, nil
}
