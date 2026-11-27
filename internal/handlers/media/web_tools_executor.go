package media

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"
)

const (
	webToolSearchTimeout = 25 * time.Second
	webToolFetchTimeout  = 20 * time.Second
	webToolMaxSearchOut  = 3200
	webToolMaxFetchOut   = 4200
)

// ExecuteWebSearch invokes the gateway's own /v1/search pipeline in-process
// (honoring search-combo, active search providers, and antigravity OAuth grounded search)
// and formats a concise, token-efficient summary suitable for an LLM tool result.
func (h *MediaHandler) ExecuteWebSearch(ctx context.Context, query string, maxResults int) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", fmt.Errorf("empty search query")
	}
	if maxResults <= 0 || maxResults > 6 {
		maxResults = 5
	}

	reqCtx, cancel := context.WithTimeout(ctx, webToolSearchTimeout)
	defer cancel()

	payload, err := json.Marshal(map[string]any{
		"query":       query,
		"max_results": maxResults,
	})
	if err != nil {
		return "", fmt.Errorf("marshal web_search payload: %w", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/search", bytes.NewReader(payload)).WithContext(reqCtx)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleSearch(rec, req)

	respBody := bytes.TrimSpace(rec.Body.Bytes())
	if rec.Code >= 400 {
		return "", fmt.Errorf("search failed (HTTP %d): %s", rec.Code, truncateRunes(string(respBody), 300))
	}
	if len(respBody) == 0 {
		return "No search results found.", nil
	}

	return formatSearchToolOutput(respBody, maxResults), nil
}

// ExecuteWebFetch invokes the gateway's own /v1/web/fetch pipeline in-process
// (preserving SSRF protection, fetch-combo routing, and jina-reader extraction)
// and returns clean text/markdown truncated to a safe context budget.
func (h *MediaHandler) ExecuteWebFetch(ctx context.Context, rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", fmt.Errorf("empty url")
	}

	reqCtx, cancel := context.WithTimeout(ctx, webToolFetchTimeout)
	defer cancel()

	payload, err := json.Marshal(map[string]any{
		"url":    rawURL,
		"format": "markdown",
	})
	if err != nil {
		return "", fmt.Errorf("marshal web_fetch payload: %w", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/web/fetch", bytes.NewReader(payload)).WithContext(reqCtx)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleWebFetch(rec, req)

	respBody := bytes.TrimSpace(rec.Body.Bytes())
	if rec.Code >= 400 {
		return "", fmt.Errorf("web fetch failed (HTTP %d): %s", rec.Code, truncateRunes(string(respBody), 300))
	}
	if len(respBody) == 0 {
		return "Fetched page returned empty content.", nil
	}

	return formatFetchToolOutput(rawURL, respBody), nil
}

func formatSearchToolOutput(raw []byte, maxResults int) string {
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed == nil {
		return truncateRunes(strings.TrimSpace(string(raw)), webToolMaxSearchOut)
	}

	var sb strings.Builder

	// 1. Synthesized grounded answer (e.g., Antigravity Search / Tavily answer)
	if ansObj, ok := parsed["answer"].(map[string]any); ok {
		if text := strings.TrimSpace(stringVal(ansObj["text"])); text != "" {
			sb.WriteString("Summary:\n")
			sb.WriteString(truncateRunes(text, 1400))
			sb.WriteString("\n\n")
		}
	} else if ansStr, ok := parsed["answer"].(string); ok && strings.TrimSpace(ansStr) != "" {
		sb.WriteString("Summary:\n")
		sb.WriteString(truncateRunes(strings.TrimSpace(ansStr), 1400))
		sb.WriteString("\n\n")
	}

	// 2. Results array across standardized 9router envelope, Tavily, Serper, Brave, Exa
	items := extractSearchResultList(parsed)
	if len(items) > 0 {
		sb.WriteString("Sources:\n")
		count := 0
		for _, item := range items {
			if count >= maxResults {
				break
			}
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			title := cleanInlineWhitespace(firstNonEmptyStr(stringVal(m["title"]), stringVal(m["name"])))
			link := strings.TrimSpace(firstNonEmptyStr(stringVal(m["url"]), stringVal(m["link"])))
			snippet := cleanInlineWhitespace(firstNonEmptyStr(
				stringVal(m["snippet"]),
				stringVal(m["content"]),
				stringVal(m["description"]),
				stringVal(m["text"]),
			))
			if title == "" && snippet == "" && link == "" {
				continue
			}
			count++
			sb.WriteString(fmt.Sprintf("%d. ", count))
			if title != "" {
				sb.WriteString(title)
			}
			if link != "" {
				if title != "" {
					sb.WriteString(" ")
				}
				sb.WriteString("(" + link + ")")
			}
			if snippet != "" {
				sb.WriteString("\n   ")
				sb.WriteString(truncateRunes(snippet, 360))
			}
			sb.WriteString("\n")
		}
	}

	out := strings.TrimSpace(sb.String())
	if out == "" {
		return truncateRunes(strings.TrimSpace(string(raw)), webToolMaxSearchOut)
	}
	return truncateRunes(out, webToolMaxSearchOut)
}

func extractSearchResultList(parsed map[string]any) []any {
	for _, key := range []string{"results", "organic", "organic_results", "hits", "data"} {
		if arr, ok := parsed[key].([]any); ok && len(arr) > 0 {
			return arr
		}
	}
	if webObj, ok := parsed["web"].(map[string]any); ok {
		if arr, ok := webObj["results"].([]any); ok && len(arr) > 0 {
			return arr
		}
	}
	return nil
}

func formatFetchToolOutput(rawURL string, raw []byte) string {
	text := strings.TrimSpace(string(raw))
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err == nil && parsed != nil {
		if dataObj, ok := parsed["data"].(map[string]any); ok {
			title := strings.TrimSpace(stringVal(dataObj["title"]))
			content := strings.TrimSpace(firstNonEmptyStr(
				stringVal(dataObj["content"]),
				stringVal(dataObj["markdown"]),
				stringVal(dataObj["text"]),
			))
			if content != "" {
				if title != "" {
					return truncateRunes(fmt.Sprintf("Title: %s\nURL: %s\n\n%s", title, rawURL, content), webToolMaxFetchOut)
				}
				return truncateRunes(fmt.Sprintf("URL: %s\n\n%s", rawURL, content), webToolMaxFetchOut)
			}
		}
		if results, ok := parsed["results"].([]any); ok && len(results) > 0 {
			if first, ok := results[0].(map[string]any); ok {
				content := strings.TrimSpace(firstNonEmptyStr(
					stringVal(first["raw_content"]),
					stringVal(first["content"]),
					stringVal(first["markdown"]),
					stringVal(first["text"]),
				))
				if content != "" {
					return truncateRunes(fmt.Sprintf("URL: %s\n\n%s", rawURL, content), webToolMaxFetchOut)
				}
			}
		}
		content := strings.TrimSpace(firstNonEmptyStr(
			stringVal(parsed["content"]),
			stringVal(parsed["markdown"]),
			stringVal(parsed["text"]),
		))
		if content != "" {
			title := strings.TrimSpace(stringVal(parsed["title"]))
			if title != "" {
				return truncateRunes(fmt.Sprintf("Title: %s\nURL: %s\n\n%s", title, rawURL, content), webToolMaxFetchOut)
			}
			return truncateRunes(fmt.Sprintf("URL: %s\n\n%s", rawURL, content), webToolMaxFetchOut)
		}
	}
	return truncateRunes(fmt.Sprintf("URL: %s\n\n%s", rawURL, text), webToolMaxFetchOut)
}

func stringVal(v any) string {
	s, _ := v.(string)
	return s
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func cleanInlineWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "..."
}
