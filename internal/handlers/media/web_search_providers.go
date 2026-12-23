package media

import (
	"bytes"
	json "encoding/json/v2"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"9router/proxy/internal/constants"
	"9router/proxy/internal/handlers/chat"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
	"9router/proxy/internal/models"
	"9router/proxy/internal/providers"

	xhtml "golang.org/x/net/html"
)

const defaultWebSearchUserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

type webSearchReq struct {
	Query      string `json:"query"`
	Prompt     string `json:"prompt"`
	MaxResults int    `json:"max_results"`
	SearchType string `json:"search_type"`
	Country    string `json:"country"`
	Language   string `json:"language"`
}

func parseWebSearchRequest(body []byte) (webSearchReq, *searchUpstreamError) {
	var req webSearchReq
	_ = json.Unmarshal(body, &req)
	req.Query = sanitizeSearchQuery(req.Query)
	if req.Query == "" {
		req.Query = sanitizeSearchQuery(req.Prompt)
	}
	if req.Query == "" {
		return req, searchError(http.StatusBadRequest, "missing query in search request")
	}
	if req.MaxResults <= 0 {
		req.MaxResults = defaultSearchMaxResults
	}
	if req.MaxResults > maxSearchMaxResults {
		req.MaxResults = maxSearchMaxResults
	}
	return req, nil
}

// dispatchWebSearchProvider handles search providers that require a dedicated
// protocol (native Google Search grounding, OpenAI Responses web search,
// Perplexity Sonar, Bing RSS, DuckDuckGo HTML, SearXNG JSON, Antigravity, Xquik).
// Returns handled=true if this provider is owned by a dedicated handler.
func (h *MediaHandler) dispatchWebSearchProvider(w http.ResponseWriter, r *http.Request, body []byte, modelInfo *chat.ModelInfo) (bool, error) {
	switch modelInfo.Provider {
	case "antigravity":
		return true, h.handleAntigravitySearch(w, r, body, modelInfo)
	case "xquik", "xquik-search":
		return true, h.handleXquikSearch(w, r, body, modelInfo)
	case "gemini":
		return true, h.handleGeminiSearch(w, r, body, modelInfo)
	case "openai":
		return true, h.handleOpenAISearch(w, r, body, modelInfo)
	case "perplexity":
		return true, h.handlePerplexitySearch(w, r, body, modelInfo)
	case "bing":
		return true, h.handleBingSearch(w, r, body, modelInfo)
	case "duckduckgo":
		return true, h.handleDuckDuckGoSearch(w, r, body, modelInfo)
	case "searxng":
		return true, h.handleSearXNGSearch(w, r, body, modelInfo)
	default:
		return false, nil
	}
}

// handleGeminiSearch executes web search using Google's native Gemini API
// (v1beta/models/<model>:generateContent) with the google_search grounding tool.
func (h *MediaHandler) handleGeminiSearch(w http.ResponseWriter, r *http.Request, body []byte, modelInfo *chat.ModelInfo) error {
	req, reqErr := parseWebSearchRequest(body)
	if reqErr != nil {
		return reqErr
	}

	model := strings.TrimSpace(modelInfo.Model)
	if model == "" || model == "gemini" || model == "search" || model == "default" {
		model = "gemini-2.5-flash"
	}

	var excludeIDs []string
	usePinned := modelInfo.ConnectionID != ""
	var lastErr *searchUpstreamError
	for {
		conn, connData, err := h.ChatH.GetBestConnectionWithContext(r.Context(), "gemini", modelInfo.ConnectionID, excludeIDs, model)
		if err != nil || conn == nil {
			if lastErr != nil {
				return searchError(lastErr.Status, fmt.Sprintf("all gemini accounts failed, last error: %s", lastErr.Message))
			}
			return searchError(http.StatusNotFound, mediaConnectionError(err, "gemini"))
		}

		attemptErr := h.tryGeminiSearchConn(w, r, req, model, conn, connData)
		if attemptErr == nil {
			return nil
		}
		lastErr = attemptErr
		if usePinned || !attemptErr.Retryable {
			return lastErr
		}
		excludeIDs = append(excludeIDs, conn.ID)
	}
}

func (h *MediaHandler) tryGeminiSearchConn(w http.ResponseWriter, r *http.Request, req webSearchReq, model string, conn *models.ProviderConnection, connData *chat.ConnectionData) *searchUpstreamError {
	startTime := time.Now()
	apiKey := chat.ExtractAPIKey(connData)
	if apiKey == "" {
		return searchError(http.StatusUnauthorized, "no API key found for gemini connection")
	}

	providerCfg, err := h.ChatH.GetProviderConfig("gemini", connData)
	if err != nil {
		return searchError(http.StatusInternalServerError, fmt.Sprintf("get gemini config: %v", err))
	}

	baseURL := strings.TrimRight(providerCfg.BaseURL, "/")
	if connData != nil && strings.TrimSpace(connData.BaseURL) != "" {
		baseURL = strings.TrimRight(strings.TrimSpace(connData.BaseURL), "/")
	}
	if baseURL == "" {
		baseURL = "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions"
	}
	baseURL = strings.TrimSuffix(baseURL, "/chat/completions")
	baseURL = strings.TrimSuffix(baseURL, "/openai")
	targetURL := fmt.Sprintf("%s/models/%s:generateContent", baseURL, url.PathEscape(model))

	payload, err := json.Marshal(map[string]any{
		"contents": []map[string]any{
			{
				"role": "user",
				"parts": []map[string]any{
					{"text": req.Query},
				},
			},
		},
		"tools": []map[string]any{
			{"google_search": map[string]any{}},
		},
		"generationConfig": map[string]any{
			"temperature":     0.3,
			"maxOutputTokens": 2048,
		},
	})
	if err != nil {
		return searchError(http.StatusInternalServerError, fmt.Sprintf("marshal gemini search request: %v", err))
	}

	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return searchError(http.StatusInternalServerError, fmt.Sprintf("create gemini search request: %v", err))
	}
	httpReq.Header.Set(constants.HeaderContentType, constants.ContentTypeJSON)
	httpReq.Header.Set("x-goog-api-key", apiKey)

	client, clientErr := h.ChatH.GetClientForConnection(connData)
	if clientErr != nil {
		return &searchUpstreamError{Status: http.StatusBadGateway, Message: clientErr.Error(), Retryable: true}
	}

	upstreamStart := time.Now()
	resp, err := doDirectOrClient(r.Context(), client, httpReq, shouldRetryDirect(connData))
	upstreamLatencyMs := time.Since(upstreamStart).Milliseconds()
	if err != nil {
		return &searchUpstreamError{Status: http.StatusBadGateway, Message: fmt.Sprintf("gemini search upstream request: %v", err), Retryable: true}
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		errText := strings.TrimSpace(string(respBody))
		if errText == "" {
			errText = resp.Status
		}
		backoff := 0
		if h.Repo != nil {
			backoff = h.Repo.GetConnectionBackoffLevel(r.Context(), conn.ID)
		}
		classification := providers.ClassifyError(resp.StatusCode, errText, backoff)
		if classification.ShouldFallback && h.Repo != nil && !handlerutil.IsProbeContext(r.Context()) {
			cooldownSec := max(classification.CooldownMs/1000, 1)
			_ = h.Repo.LockConnectionModel(r.Context(), conn.ID, model, cooldownSec, classification.NewBackoffLevel)
		}
		return &searchUpstreamError{
			Status:    resp.StatusCode,
			Message:   fmt.Sprintf("gemini search upstream returned %d: %s", resp.StatusCode, errText[:min(400, len(errText))]),
			Retryable: classification.ShouldFallback,
		}
	}

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return &searchUpstreamError{Status: http.StatusBadGateway, Message: fmt.Sprintf("read gemini search response: %v", err), Retryable: true}
	}

	var gmResp struct {
		Candidates []struct {
			Content *struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
			GroundingMetadata *struct {
				GroundingChunks []struct {
					Web *struct {
						URI   string `json:"uri"`
						URL   string `json:"url"`
						Title string `json:"title"`
					} `json:"web"`
				} `json:"groundingChunks"`
				GroundingSupports []struct {
					Segment *struct {
						Text       string `json:"text"`
						StartIndex int    `json:"startIndex"`
						EndIndex   int    `json:"endIndex"`
					} `json:"segment"`
					GroundingChunkIndices []int `json:"groundingChunkIndices"`
				} `json:"groundingSupports"`
			} `json:"groundingMetadata"`
		} `json:"candidates"`
		UsageMetadata *struct {
			TotalTokenCount int `json:"totalTokenCount"`
		} `json:"usageMetadata"`
	}
	_ = json.Unmarshal(respBytes, &gmResp)

	var answerText string
	sourcesMap := make(map[string]*antigravitySearchSource)
	var sourceOrder []string

	if len(gmResp.Candidates) > 0 {
		c := gmResp.Candidates[0]
		if c.Content != nil {
			for _, p := range c.Content.Parts {
				answerText += p.Text
			}
		}
		if c.GroundingMetadata != nil {
			chunks := c.GroundingMetadata.GroundingChunks
			byIndex := make([]*antigravitySearchSource, len(chunks))
			for i, ch := range chunks {
				if ch.Web != nil {
					u := ch.Web.URI
					if u == "" {
						u = ch.Web.URL
					}
					if u != "" {
						if _, exists := sourcesMap[u]; !exists {
							sourcesMap[u] = &antigravitySearchSource{Title: ch.Web.Title}
							sourceOrder = append(sourceOrder, u)
						}
						byIndex[i] = sourcesMap[u]
					}
				}
			}
			for _, s := range c.GroundingMetadata.GroundingSupports {
				grounded := ""
				expanded := ""
				if s.Segment != nil {
					grounded = s.Segment.Text
					expanded = expandSegment(answerText, s.Segment.StartIndex, s.Segment.EndIndex)
					if expanded == "" {
						expanded = grounded
					}
				}
				for _, idx := range s.GroundingChunkIndices {
					if idx >= 0 && idx < len(byIndex) && byIndex[idx] != nil {
						src := byIndex[idx]
						if grounded != "" {
							src.Snippets = append(src.Snippets, grounded)
						}
						if expanded != "" {
							src.Contexts = append(src.Contexts, expanded)
						}
					}
				}
			}
		}
	}

	if len(sourceOrder) > req.MaxResults {
		sourceOrder = sourceOrder[:req.MaxResults]
	}

	retrievedAt := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	results := make([]SearchResult, 0, len(sourceOrder))
	for idx, u := range sourceOrder {
		src := sourcesMap[u]
		snippet := joinDeduped(src.Snippets, " | ")
		if snippet == "" {
			snippet = src.Title
		}
		content := joinDeduped(src.Contexts, "\n\n")
		if content == "" {
			content = snippet
		}
		results = append(results, SearchResult{
			Title:    src.Title,
			URL:      u,
			Snippet:  snippet,
			Position: idx + 1,
			Content:  content,
			Metadata: map[string]any{},
			Citation: SearchCitation{
				Provider:    "gemini",
				RetrievedAt: retrievedAt,
				Rank:        idx + 1,
			},
		})
	}

	tokens := 0
	if gmResp.UsageMetadata != nil {
		tokens = gmResp.UsageMetadata.TotalTokenCount
	}
	if h.Repo != nil {
		_ = h.Repo.UpdateConnectionLastUsed(conn.ID)
	}

	log.Info("request", "POST /v1/search", "provider", "gemini", "model", model, "query", req.Query, "results", len(results), "conn", conn.ID[:min(8, len(conn.ID))], "tokens", tokens)
	handlerutil.WriteJSON(w, http.StatusOK, SearchResponse{
		Provider: "gemini",
		Query:    req.Query,
		Results:  results,
		Answer: &SearchAnswer{
			Source: "gemini",
			Text:   strings.TrimSpace(answerText),
			Model:  model,
		},
		Usage: SearchUsage{
			QueriesUsed:   1,
			SearchCostUSD: 0,
			LLMTokens:     tokens,
		},
		Metrics: SearchMetrics{
			ResponseTimeMS:    time.Since(startTime).Milliseconds(),
			UpstreamLatencyMS: upstreamLatencyMs,
		},
		Errors: []any{},
	})
	return nil
}

// handleOpenAISearch executes web search via OpenAI's /v1/responses API with
// the built-in web_search_preview tool.
func (h *MediaHandler) handleOpenAISearch(w http.ResponseWriter, r *http.Request, body []byte, modelInfo *chat.ModelInfo) error {
	req, reqErr := parseWebSearchRequest(body)
	if reqErr != nil {
		return reqErr
	}

	model := strings.TrimSpace(modelInfo.Model)
	if model == "" || model == "openai" || model == "oa" || model == "search" || model == "default" {
		model = "gpt-4o-mini"
	}

	var excludeIDs []string
	usePinned := modelInfo.ConnectionID != ""
	var lastErr *searchUpstreamError
	for {
		conn, connData, err := h.ChatH.GetBestConnectionWithContext(r.Context(), "openai", modelInfo.ConnectionID, excludeIDs, model)
		if err != nil || conn == nil {
			if lastErr != nil {
				return searchError(lastErr.Status, fmt.Sprintf("all openai accounts failed, last error: %s", lastErr.Message))
			}
			return searchError(http.StatusNotFound, mediaConnectionError(err, "openai"))
		}

		attemptErr := h.tryOpenAISearchConn(w, r, req, model, conn, connData)
		if attemptErr == nil {
			return nil
		}
		lastErr = attemptErr
		if usePinned || !attemptErr.Retryable {
			return lastErr
		}
		excludeIDs = append(excludeIDs, conn.ID)
	}
}

func (h *MediaHandler) tryOpenAISearchConn(w http.ResponseWriter, r *http.Request, req webSearchReq, model string, conn *models.ProviderConnection, connData *chat.ConnectionData) *searchUpstreamError {
	startTime := time.Now()
	apiKey := chat.ExtractAPIKey(connData)
	if apiKey == "" {
		return searchError(http.StatusUnauthorized, "no API key found for openai connection")
	}

	providerCfg, err := h.ChatH.GetProviderConfig("openai", connData)
	if err != nil {
		return searchError(http.StatusInternalServerError, fmt.Sprintf("get openai config: %v", err))
	}

	baseURL := strings.TrimRight(providerCfg.BaseURL, "/")
	if connData != nil && strings.TrimSpace(connData.BaseURL) != "" {
		baseURL = strings.TrimRight(strings.TrimSpace(connData.BaseURL), "/")
	}
	targetURL := cleanMediaBaseURL(baseURL) + "/v1/responses"

	payload, err := json.Marshal(map[string]any{
		"model": model,
		"input": req.Query,
		"tools": []map[string]any{
			{"type": "web_search_preview"},
		},
	})
	if err != nil {
		return searchError(http.StatusInternalServerError, fmt.Sprintf("marshal openai search request: %v", err))
	}

	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return searchError(http.StatusInternalServerError, fmt.Sprintf("create openai search request: %v", err))
	}
	httpReq.Header.Set(constants.HeaderContentType, constants.ContentTypeJSON)
	handlerutil.SetAuthHeader(httpReq, apiKey, providerCfg.AuthHeader, providerCfg.AuthScheme)

	client, clientErr := h.ChatH.GetClientForConnection(connData)
	if clientErr != nil {
		return &searchUpstreamError{Status: http.StatusBadGateway, Message: clientErr.Error(), Retryable: true}
	}

	upstreamStart := time.Now()
	resp, err := doDirectOrClient(r.Context(), client, httpReq, shouldRetryDirect(connData))
	upstreamLatencyMs := time.Since(upstreamStart).Milliseconds()
	if err != nil {
		return &searchUpstreamError{Status: http.StatusBadGateway, Message: fmt.Sprintf("openai search upstream request: %v", err), Retryable: true}
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		errText := strings.TrimSpace(string(respBody))
		if errText == "" {
			errText = resp.Status
		}
		classification := providers.ClassifyError(resp.StatusCode, errText, 0)
		return &searchUpstreamError{
			Status:    resp.StatusCode,
			Message:   fmt.Sprintf("openai search upstream returned %d: %s", resp.StatusCode, errText[:min(400, len(errText))]),
			Retryable: classification.ShouldFallback,
		}
	}

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return &searchUpstreamError{Status: http.StatusBadGateway, Message: fmt.Sprintf("read openai search response: %v", err), Retryable: true}
	}

	var oaResp struct {
		OutputText string `json:"output_text"`
		Output     []struct {
			Type    string `json:"type"`
			Content []struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				Annotations []struct {
					Type  string `json:"type"`
					URL   string `json:"url"`
					Title string `json:"title"`
				} `json:"annotations"`
			} `json:"content"`
		} `json:"output"`
		Usage *struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	_ = json.Unmarshal(respBytes, &oaResp)

	var answerParts []string
	seenURLs := make(map[string]bool)
	retrievedAt := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	var results []SearchResult

	for _, item := range oaResp.Output {
		for _, c := range item.Content {
			if strings.TrimSpace(c.Text) != "" {
				answerParts = append(answerParts, c.Text)
			}
			for _, ann := range c.Annotations {
				if ann.URL == "" || seenURLs[ann.URL] || len(results) >= req.MaxResults {
					continue
				}
				seenURLs[ann.URL] = true
				title := strings.TrimSpace(ann.Title)
				if title == "" {
					title = ann.URL
				}
				rank := len(results) + 1
				results = append(results, SearchResult{
					Title:    title,
					URL:      ann.URL,
					Snippet:  title,
					Position: rank,
					Content:  title,
					Metadata: map[string]any{},
					Citation: SearchCitation{
						Provider:    "openai",
						RetrievedAt: retrievedAt,
						Rank:        rank,
					},
				})
			}
		}
	}

	answerText := strings.TrimSpace(oaResp.OutputText)
	if answerText == "" {
		answerText = strings.TrimSpace(strings.Join(answerParts, "\n"))
	}
	tokens := 0
	if oaResp.Usage != nil {
		tokens = oaResp.Usage.TotalTokens
	}
	if h.Repo != nil {
		_ = h.Repo.UpdateConnectionLastUsed(conn.ID)
	}

	log.Info("request", "POST /v1/search", "provider", "openai", "model", model, "query", req.Query, "results", len(results), "conn", conn.ID[:min(8, len(conn.ID))], "tokens", tokens)
	handlerutil.WriteJSON(w, http.StatusOK, SearchResponse{
		Provider: "openai",
		Query:    req.Query,
		Results:  results,
		Answer: &SearchAnswer{
			Source: "openai",
			Text:   answerText,
			Model:  model,
		},
		Usage: SearchUsage{
			QueriesUsed: 1,
			LLMTokens:   tokens,
		},
		Metrics: SearchMetrics{
			ResponseTimeMS:    time.Since(startTime).Milliseconds(),
			UpstreamLatencyMS: upstreamLatencyMs,
		},
		Errors: []any{},
	})
	return nil
}

// handlePerplexitySearch executes web search via Perplexity's Sonar chat completions endpoint.
func (h *MediaHandler) handlePerplexitySearch(w http.ResponseWriter, r *http.Request, body []byte, modelInfo *chat.ModelInfo) error {
	req, reqErr := parseWebSearchRequest(body)
	if reqErr != nil {
		return reqErr
	}

	model := strings.TrimSpace(modelInfo.Model)
	if model == "" || model == "perplexity" || model == "pplx" || model == "search" || model == "default" {
		model = "sonar"
	}

	conn, connData, err := h.ChatH.GetBestConnectionWithContext(r.Context(), "perplexity", modelInfo.ConnectionID, nil, model)
	if err != nil || conn == nil {
		return searchError(http.StatusNotFound, mediaConnectionError(err, "perplexity"))
	}
	apiKey := chat.ExtractAPIKey(connData)
	if apiKey == "" {
		return searchError(http.StatusUnauthorized, "no API key found for perplexity connection")
	}
	providerCfg, err := h.ChatH.GetProviderConfig("perplexity", connData)
	if err != nil {
		return searchError(http.StatusInternalServerError, fmt.Sprintf("get perplexity config: %v", err))
	}

	targetURL := providerCfg.BaseURL
	if connData != nil && strings.TrimSpace(connData.BaseURL) != "" {
		targetURL = strings.TrimSpace(connData.BaseURL)
	}

	payload, err := json.Marshal(map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "user", "content": req.Query},
		},
	})
	if err != nil {
		return searchError(http.StatusInternalServerError, err.Error())
	}

	startTime := time.Now()
	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return searchError(http.StatusInternalServerError, err.Error())
	}
	httpReq.Header.Set(constants.HeaderContentType, constants.ContentTypeJSON)
	handlerutil.SetAuthHeader(httpReq, apiKey, providerCfg.AuthHeader, providerCfg.AuthScheme)

	client, clientErr := h.ChatH.GetClientForConnection(connData)
	if clientErr != nil {
		return searchError(http.StatusBadGateway, clientErr.Error())
	}
	upstreamStart := time.Now()
	resp, err := doDirectOrClient(r.Context(), client, httpReq, shouldRetryDirect(connData))
	upstreamLatencyMs := time.Since(upstreamStart).Milliseconds()
	if err != nil {
		return searchError(http.StatusBadGateway, fmt.Sprintf("perplexity search request failed: %v", err))
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 400 {
		return searchError(resp.StatusCode, fmt.Sprintf("perplexity search upstream returned %d: %s", resp.StatusCode, string(respBytes[:min(400, len(respBytes))])))
	}

	var pResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Citations     []string `json:"citations"`
		SearchResults []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Snippet string `json:"snippet"`
			Date    string `json:"date"`
		} `json:"search_results"`
		Usage *struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	_ = json.Unmarshal(respBytes, &pResp)

	answerText := ""
	if len(pResp.Choices) > 0 {
		answerText = strings.TrimSpace(pResp.Choices[0].Message.Content)
	}
	retrievedAt := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	var results []SearchResult
	for _, sr := range pResp.SearchResults {
		if len(results) >= req.MaxResults {
			break
		}
		rank := len(results) + 1
		var pubAt any
		if sr.Date != "" {
			pubAt = sr.Date
		}
		results = append(results, SearchResult{
			Title:       sr.Title,
			URL:         sr.URL,
			Snippet:     sr.Snippet,
			Position:    rank,
			PublishedAt: pubAt,
			Content:     sr.Snippet,
			Metadata:    map[string]any{},
			Citation: SearchCitation{
				Provider:    "perplexity",
				RetrievedAt: retrievedAt,
				Rank:        rank,
			},
		})
	}
	if len(results) == 0 {
		for _, cURL := range pResp.Citations {
			if len(results) >= req.MaxResults {
				break
			}
			rank := len(results) + 1
			results = append(results, SearchResult{
				Title:    cURL,
				URL:      cURL,
				Snippet:  cURL,
				Position: rank,
				Content:  cURL,
				Metadata: map[string]any{},
				Citation: SearchCitation{
					Provider:    "perplexity",
					RetrievedAt: retrievedAt,
					Rank:        rank,
				},
			})
		}
	}

	tokens := 0
	if pResp.Usage != nil {
		tokens = pResp.Usage.TotalTokens
	}
	if h.Repo != nil {
		_ = h.Repo.UpdateConnectionLastUsed(conn.ID)
	}

	log.Info("request", "POST /v1/search", "provider", "perplexity", "model", model, "query", req.Query, "results", len(results))
	handlerutil.WriteJSON(w, http.StatusOK, SearchResponse{
		Provider: "perplexity",
		Query:    req.Query,
		Results:  results,
		Answer: &SearchAnswer{
			Source: "perplexity",
			Text:   answerText,
			Model:  model,
		},
		Usage: SearchUsage{
			QueriesUsed: 1,
			LLMTokens:   tokens,
		},
		Metrics: SearchMetrics{
			ResponseTimeMS:    time.Since(startTime).Milliseconds(),
			UpstreamLatencyMS: upstreamLatencyMs,
		},
		Errors: []any{},
	})
	return nil
}

type bingRSSDoc struct {
	Channel struct {
		Items []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			Description string `xml:"description"`
			PubDate     string `xml:"pubDate"`
		} `xml:"item"`
	} `xml:"channel"`
}

// handleBingSearch executes free keyless web search using Microsoft Bing's RSS feed.
func (h *MediaHandler) handleBingSearch(w http.ResponseWriter, r *http.Request, body []byte, modelInfo *chat.ModelInfo) error {
	req, reqErr := parseWebSearchRequest(body)
	if reqErr != nil {
		return reqErr
	}

	startTime := time.Now()
	searchBase := "https://www.bing.com/search"
	if cfg, ok := providers.KnownProviders["bing"]; ok && cfg.SearchURL != "" {
		searchBase = cfg.SearchURL
	}
	u, err := url.Parse(searchBase)
	if err != nil {
		return searchError(http.StatusInternalServerError, fmt.Sprintf("invalid bing search URL: %v", err))
	}
	q := u.Query()
	q.Set("q", req.Query)
	q.Set("format", "rss")
	if req.Language != "" {
		q.Set("setlang", req.Language)
	}
	if req.Country != "" {
		q.Set("cc", req.Country)
	}
	u.RawQuery = q.Encode()

	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
	if err != nil {
		return searchError(http.StatusInternalServerError, err.Error())
	}
	httpReq.Header.Set("User-Agent", defaultWebSearchUserAgent)
	httpReq.Header.Set("Accept", "application/rss+xml, application/xml, text/xml;q=0.9, */*;q=0.8")

	client := h.webNoAuthClient("bing")
	upstreamStart := time.Now()
	resp, err := doDirectOrClient(r.Context(), client, httpReq, true)
	upstreamLatencyMs := time.Since(upstreamStart).Milliseconds()
	if err != nil {
		return searchError(http.StatusBadGateway, fmt.Sprintf("bing search request failed: %v", err))
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return searchError(http.StatusBadGateway, fmt.Sprintf("read bing search response: %v", err))
	}
	if resp.StatusCode >= 400 {
		return searchError(resp.StatusCode, fmt.Sprintf("bing search returned HTTP %d", resp.StatusCode))
	}

	var doc bingRSSDoc
	if err := xml.Unmarshal(respBytes, &doc); err != nil {
		return searchError(http.StatusBadGateway, fmt.Sprintf("parse bing rss failed: %v", err))
	}

	retrievedAt := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	results := make([]SearchResult, 0, min(len(doc.Channel.Items), req.MaxResults))
	for _, item := range doc.Channel.Items {
		if len(results) >= req.MaxResults {
			break
		}
		link := strings.TrimSpace(item.Link)
		title := strings.TrimSpace(html.UnescapeString(item.Title))
		snippet := strings.TrimSpace(html.UnescapeString(item.Description))
		if link == "" && title == "" {
			continue
		}
		rank := len(results) + 1
		var pubAt any
		if p := strings.TrimSpace(item.PubDate); p != "" {
			pubAt = p
		}
		results = append(results, SearchResult{
			Title:       title,
			URL:         link,
			Snippet:     snippet,
			Position:    rank,
			PublishedAt: pubAt,
			Content:     snippet,
			Metadata:    map[string]any{"engine": "bing"},
			Citation: SearchCitation{
				Provider:    "bing",
				RetrievedAt: retrievedAt,
				Rank:        rank,
			},
		})
	}

	log.Info("request", "POST /v1/search", "provider", "bing", "model", "search", "query", req.Query, "results", len(results))
	handlerutil.WriteJSON(w, http.StatusOK, SearchResponse{
		Provider: "bing",
		Query:    req.Query,
		Results:  results,
		Usage: SearchUsage{
			QueriesUsed:   1,
			SearchCostUSD: 0,
		},
		Metrics: SearchMetrics{
			ResponseTimeMS:    time.Since(startTime).Milliseconds(),
			UpstreamLatencyMS: upstreamLatencyMs,
		},
		Errors: []any{},
	})
	return nil
}

// handleDuckDuckGoSearch executes keyless DuckDuckGo HTML search.
// If DuckDuckGo returns a bot/CAPTCHA challenge (common on datacenter IPs),
// this handler reports HTTP 503 cleanly without attempting to bypass it.
func (h *MediaHandler) handleDuckDuckGoSearch(w http.ResponseWriter, r *http.Request, body []byte, modelInfo *chat.ModelInfo) error {
	req, reqErr := parseWebSearchRequest(body)
	if reqErr != nil {
		return reqErr
	}

	startTime := time.Now()
	searchURL := "https://html.duckduckgo.com/html/"
	if cfg, ok := providers.KnownProviders["duckduckgo"]; ok && cfg.SearchURL != "" {
		searchURL = cfg.SearchURL
	}

	form := url.Values{}
	form.Set("q", req.Query)
	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, searchURL, strings.NewReader(form.Encode()))
	if err != nil {
		return searchError(http.StatusInternalServerError, err.Error())
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("User-Agent", defaultWebSearchUserAgent)
	httpReq.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")

	client := h.webNoAuthClient("duckduckgo")
	upstreamStart := time.Now()
	resp, err := doDirectOrClient(r.Context(), client, httpReq, true)
	upstreamLatencyMs := time.Since(upstreamStart).Milliseconds()
	if err != nil {
		return searchError(http.StatusBadGateway, fmt.Sprintf("duckduckgo search request failed: %v", err))
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return searchError(http.StatusBadGateway, fmt.Sprintf("read duckduckgo search response: %v", err))
	}

	lowerBody := strings.ToLower(string(respBytes))
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusTooManyRequests ||
		strings.Contains(lowerBody, "anomaly-modal") || strings.Contains(lowerBody, "challenge-form") {
		return searchError(http.StatusServiceUnavailable, "DuckDuckGo returned a bot/rate-limit challenge for this server IP; configure a proxy pool or use antigravity/gemini/bing in search-combo")
	}
	if resp.StatusCode >= 400 {
		return searchError(resp.StatusCode, fmt.Sprintf("duckduckgo search returned HTTP %d", resp.StatusCode))
	}

	results := parseDuckDuckGoHTML(respBytes, req.MaxResults)
	log.Info("request", "POST /v1/search", "provider", "duckduckgo", "model", "search", "query", req.Query, "results", len(results))
	handlerutil.WriteJSON(w, http.StatusOK, SearchResponse{
		Provider: "duckduckgo",
		Query:    req.Query,
		Results:  results,
		Usage: SearchUsage{
			QueriesUsed:   1,
			SearchCostUSD: 0,
		},
		Metrics: SearchMetrics{
			ResponseTimeMS:    time.Since(startTime).Milliseconds(),
			UpstreamLatencyMS: upstreamLatencyMs,
		},
		Errors: []any{},
	})
	return nil
}

func parseDuckDuckGoHTML(raw []byte, maxResults int) []SearchResult {
	doc, err := xhtml.Parse(bytes.NewReader(raw))
	if err != nil {
		return nil
	}

	type ddgItem struct {
		title   string
		url     string
		snippet string
	}
	var items []ddgItem
	var current *ddgItem

	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode {
			cls := nodeAttr(n, "class")
			if n.Data == "a" && hasCSSClass(cls, "result__a") {
				href := unwrapDDGURL(nodeAttr(n, "href"))
				title := cleanInlineWhitespace(extractNodeText(n))
				if href != "" || title != "" {
					items = append(items, ddgItem{title: title, url: href})
					current = &items[len(items)-1]
				}
				return
			}
			if (n.Data == "a" || n.Data == "div" || n.Data == "td") && hasCSSClass(cls, "result__snippet") {
				if current != nil && current.snippet == "" {
					current.snippet = cleanInlineWhitespace(extractNodeText(n))
				}
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	retrievedAt := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	out := make([]SearchResult, 0, min(len(items), maxResults))
	for _, it := range items {
		if len(out) >= maxResults {
			break
		}
		rank := len(out) + 1
		out = append(out, SearchResult{
			Title:    it.title,
			URL:      it.url,
			Snippet:  it.snippet,
			Position: rank,
			Content:  it.snippet,
			Metadata: map[string]any{"engine": "duckduckgo"},
			Citation: SearchCitation{
				Provider:    "duckduckgo",
				RetrievedAt: retrievedAt,
				Rank:        rank,
			},
		})
	}
	return out
}

func unwrapDDGURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if uddg := u.Query().Get("uddg"); uddg != "" {
		return uddg
	}
	return raw
}

// handleSearXNGSearch executes search against a configured or local SearXNG instance
// using GET <base>?q=<query>&format=json and normalizes output to SearchResponse.
func (h *MediaHandler) handleSearXNGSearch(w http.ResponseWriter, r *http.Request, body []byte, modelInfo *chat.ModelInfo) error {
	req, reqErr := parseWebSearchRequest(body)
	if reqErr != nil {
		return reqErr
	}

	startTime := time.Now()
	targetBase := "http://localhost:4000/search"
	if cfg, ok := providers.KnownProviders["searxng"]; ok && cfg.SearchURL != "" {
		targetBase = cfg.SearchURL
	}
	if envURL := strings.TrimSpace(os.Getenv("SEARXNG_URL")); envURL != "" {
		targetBase = envURL
	}
	var connData *chat.ConnectionData
	if h.ChatH != nil {
		if _, cd, err := h.ChatH.GetBestConnectionWithContext(r.Context(), "searxng", modelInfo.ConnectionID, nil, modelInfo.Model); err == nil && cd != nil {
			connData = cd
			if strings.TrimSpace(cd.BaseURL) != "" {
				targetBase = strings.TrimSpace(cd.BaseURL)
			}
		}
	}
	if !strings.HasSuffix(targetBase, "/search") && !strings.Contains(targetBase, "/search?") {
		targetBase = strings.TrimRight(targetBase, "/") + "/search"
	}

	u, err := url.Parse(targetBase)
	if err != nil {
		return searchError(http.StatusBadRequest, fmt.Sprintf("invalid searxng URL %q: %v", targetBase, err))
	}
	q := u.Query()
	q.Set("q", req.Query)
	q.Set("format", "json")
	if req.Language != "" {
		q.Set("language", req.Language)
	}
	u.RawQuery = q.Encode()

	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
	if err != nil {
		return searchError(http.StatusInternalServerError, err.Error())
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", defaultWebSearchUserAgent)
	if connData != nil {
		if apiKey := chat.ExtractAPIKey(connData); apiKey != "" && apiKey != "public" {
			httpReq.Header.Set("Authorization", "Bearer "+apiKey)
		}
	}

	client := h.webNoAuthClient("searxng")
	if connData != nil && h.ChatH != nil {
		if c, cErr := h.ChatH.GetClientForConnection(connData); cErr == nil && c != nil {
			client = c
		}
	}

	upstreamStart := time.Now()
	resp, err := doDirectOrClient(r.Context(), client, httpReq, shouldRetryDirect(connData))
	upstreamLatencyMs := time.Since(upstreamStart).Milliseconds()
	if err != nil {
		return searchError(http.StatusBadGateway, fmt.Sprintf("SearXNG unreachable at %s (start a local SearXNG instance, set SEARXNG_URL, or use antigravity/gemini/bing): %v", targetBase, err))
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return searchError(http.StatusBadGateway, fmt.Sprintf("read searxng response: %v", err))
	}
	if resp.StatusCode >= 400 {
		return searchError(resp.StatusCode, fmt.Sprintf("searxng returned HTTP %d: %s", resp.StatusCode, string(respBytes[:min(300, len(respBytes))])))
	}

	var sxResp struct {
		Results []struct {
			Title         string `json:"title"`
			URL           string `json:"url"`
			Content       string `json:"content"`
			Engine        string `json:"engine"`
			PublishedDate string `json:"publishedDate"`
		} `json:"results"`
	}
	if err := json.Unmarshal(respBytes, &sxResp); err != nil {
		return searchError(http.StatusBadGateway, fmt.Sprintf("invalid searxng JSON response (ensure format=json is enabled in SearXNG settings.yml): %v", err))
	}

	retrievedAt := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	results := make([]SearchResult, 0, min(len(sxResp.Results), req.MaxResults))
	for _, item := range sxResp.Results {
		if len(results) >= req.MaxResults {
			break
		}
		rank := len(results) + 1
		var pubAt any
		if item.PublishedDate != "" {
			pubAt = item.PublishedDate
		}
		results = append(results, SearchResult{
			Title:       strings.TrimSpace(item.Title),
			URL:         strings.TrimSpace(item.URL),
			Snippet:     strings.TrimSpace(item.Content),
			Position:    rank,
			PublishedAt: pubAt,
			Content:     strings.TrimSpace(item.Content),
			Metadata:    map[string]any{"engine": item.Engine},
			Citation: SearchCitation{
				Provider:    "searxng",
				RetrievedAt: retrievedAt,
				Rank:        rank,
			},
		})
	}

	log.Info("request", "POST /v1/search", "provider", "searxng", "model", "search", "query", req.Query, "results", len(results))
	handlerutil.WriteJSON(w, http.StatusOK, SearchResponse{
		Provider: "searxng",
		Query:    req.Query,
		Results:  results,
		Usage: SearchUsage{
			QueriesUsed:   1,
			SearchCostUSD: 0,
		},
		Metrics: SearchMetrics{
			ResponseTimeMS:    time.Since(startTime).Milliseconds(),
			UpstreamLatencyMS: upstreamLatencyMs,
		},
		Errors: []any{},
	})
	return nil
}

func (h *MediaHandler) webNoAuthClient(provider string) *http.Client {
	if h != nil && h.ChatH != nil {
		cd := &chat.ConnectionData{
			ProxyPoolID: h.ChatH.ResolveProviderProxyPoolID(provider),
		}
		if c, err := h.ChatH.GetClientForConnection(cd); err == nil && c != nil {
			return c
		}
	}
	return directHTTPClient
}

func nodeAttr(n *xhtml.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasCSSClass(classAttr, target string) bool {
	for _, c := range strings.Fields(classAttr) {
		if c == target {
			return true
		}
	}
	return false
}

func extractNodeText(n *xhtml.Node) string {
	var sb strings.Builder
	var walk func(*xhtml.Node)
	walk = func(cur *xhtml.Node) {
		if cur.Type == xhtml.TextNode {
			sb.WriteString(cur.Data)
			return
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return sb.String()
}
