package media

import (
	"bytes"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"9router/proxy/internal/constants"
	"9router/proxy/internal/handlers/chat"
	"9router/proxy/internal/handlers/shared"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
	"9router/proxy/internal/models"
	"9router/proxy/internal/providers"
	"9router/proxy/internal/usagetracker"
)

func preferredMediaConnID(r *http.Request, modelInfo *chat.ModelInfo) string {
	if id := r.Header.Get("x-connection-id"); id != "" {
		return id
	}
	if id := r.Header.Get("x-provider-connection-id"); id != "" {
		return id
	}
	return modelInfo.ConnectionID
}

// mediaForwardURL is the one URL builder for both the direct connection lane
// and the combo lane. The gateway endpoint is a route, not a vendor path, and
// a registry BaseURL ending in /v1 already carries that segment: appending it
// again produced /v1/v1/audio/speech. A provider that publishes a dedicated
// lane URL still wins unless the connection overrode its BaseURL.
func mediaForwardURL(providerCfg *providers.ProviderConfig, connData *chat.ConnectionData, endpoint string) string {
	baseURL := strings.TrimRight(providerCfg.BaseURL, "/")
	if connData != nil && connData.BaseURL != "" {
		baseURL = strings.TrimRight(connData.BaseURL, "/")
	}
	// The fork's normaliser strips every chat/embeddings/rerank suffix and
	// the version segment, so a custom node stored as ".../v1/chat/completions"
	// or ".../v1beta" still reaches the media route.
	cleanBase := cleanMediaBaseURL(baseURL)

	hasCustomBaseURL := connData != nil && connData.BaseURL != "" && connData.BaseURL != providerCfg.BaseURL

	switch endpoint {
	case "/v1/images/generations", "/images/generations":
		if !hasCustomBaseURL && providerCfg.ImageURL != "" {
			return providerCfg.ImageURL
		}
		return cleanBase + "/v1/images/generations"
	case "/v1/images/edits", "/images/edits":
		if !hasCustomBaseURL && providerCfg.ImageURL != "" {
			return providerCfg.ImageURL
		}
		return cleanBase + "/v1/images/edits"
	case "/v1/audio/speech", "/audio/speech":
		if !hasCustomBaseURL && providerCfg.TTSURL != "" {
			return providerCfg.TTSURL
		}
		return cleanBase + "/v1/audio/speech"
	case "/v1/audio/transcriptions", "/audio/transcriptions":
		if !hasCustomBaseURL && providerCfg.STTURL != "" {
			return providerCfg.STTURL
		}
		return cleanBase + "/v1/audio/transcriptions"
	case "/v1/videos/generations", "/videos/generations":
		if !hasCustomBaseURL && providerCfg.VideoURL != "" {
			if strings.HasSuffix(providerCfg.VideoURL, "/generations") {
				return providerCfg.VideoURL
			}
			return strings.TrimRight(providerCfg.VideoURL, "/") + "/generations"
		}
		return cleanBase + "/v1/videos/generations"
	case "/v1/systemone", "/systemone":
		if !hasCustomBaseURL && providerCfg.SystemoneURL != "" {
			return providerCfg.SystemoneURL
		}
		return cleanBase + "/v1/systemone"
	default:
		normEp := endpoint
		if !strings.HasPrefix(normEp, "/v1/") && strings.HasPrefix(normEp, "/") {
			normEp = "/v1" + normEp
		}
		return cleanBase + normEp
	}
}

type mediaForwardAttemptErr struct {
	status    int
	headers   http.Header
	rawBody   []byte
	jsonMsg   string
	retryable bool
}

func (e *mediaForwardAttemptErr) write(w http.ResponseWriter) {
	if e.rawBody != nil {
		if e.headers != nil {
			copyUpstreamHeaders(w.Header(), e.headers)
		}
		w.WriteHeader(e.status)
		_, _ = w.Write(e.rawBody)
		return
	}
	handlerutil.WriteJSONError(w, e.status, e.jsonMsg)
}

func (h *MediaHandler) tryMediaForwardConn(
	w http.ResponseWriter,
	r *http.Request,
	body []byte,
	baseFinalBody []byte,
	modelInfo *chat.ModelInfo,
	endpoint string,
	conn *models.ProviderConnection,
	connData *chat.ConnectionData,
) (attemptErr *mediaForwardAttemptErr) {
	providerCfg, err := h.ChatH.GetProviderConfig(modelInfo.Provider, connData)
	if err != nil {
		log.Error("media", "get provider config failed", "endpoint", endpoint, "provider", modelInfo.Provider, "error", err)
		return &mediaForwardAttemptErr{status: http.StatusInternalServerError, jsonMsg: err.Error(), retryable: false}
	}

	connIDStr := ""
	if conn != nil {
		connIDStr = conn.ID[:min(8, len(conn.ID))]
	}
	noAuthKeyless := (conn == nil || conn.ID == "noauth") && providerCfg != nil && providerCfg.NoAuth && providerCfg.DefaultAPIKey == ""
	apiKey := chat.ExtractAPIKey(connData)
	if apiKey == "" && !noAuthKeyless {
		if providerCfg != nil && providerCfg.DefaultAPIKey != "" {
			apiKey = providerCfg.DefaultAPIKey
		} else if providerCfg != nil && providerCfg.NoAuth {
			noAuthKeyless = true
		} else {
			log.Warn("media", "no api key", "endpoint", endpoint, "provider", modelInfo.Provider, "conn", connIDStr)
			return &mediaForwardAttemptErr{status: http.StatusUnauthorized, jsonMsg: "no API key found", retryable: conn != nil}
		}
	}

	client, clientErr := h.ChatH.GetClientForConnection(connData)
	if clientErr != nil {
		return &mediaForwardAttemptErr{status: http.StatusBadGateway, jsonMsg: clientErr.Error(), retryable: true}
	}
	// The client is the chat handler's shared one; the guard rides on a copy
	// so a redirect on this fetch cannot walk into a private address.
	client = guardMediaRedirects(client)

	connID := ""
	if conn != nil {
		connID = conn.ID
	}
	usagetracker.GetTracker().TrackPending(modelInfo.Model, modelInfo.Provider, connID, true, false)
	defer func() {
		usagetracker.GetTracker().TrackPending(modelInfo.Model, modelInfo.Provider, connID, false, attemptErr != nil)
	}()

	targetURL := mediaForwardURL(providerCfg, connData, endpoint)
	hasCustomBaseURL := connData != nil && connData.BaseURL != "" && connData.BaseURL != providerCfg.BaseURL
	method := r.Method
	var extraHeaders map[string]string
	attemptBody := baseFinalBody
	if endpoint == "/v1/search" {
		searchURL, err := resolveSearchURL(providerCfg, connData.ProviderSpecificData, targetURL)
		if err != nil {
			return &mediaForwardAttemptErr{status: http.StatusBadRequest, jsonMsg: err.Error(), retryable: false}
		}
		targetURL = searchURL
		if providerCfg.SearchMethod != "" {
			method = strings.ToUpper(providerCfg.SearchMethod)
		} else {
			method = http.MethodPost
		}
	}

	if endpoint == "/v1/search" || endpoint == "/v1/web/fetch" {
		hasSearchOverride := connData != nil && psdStr(connData.ProviderSpecificData, "baseUrl") != ""
		var prepErr error
		targetURL, method, attemptBody, extraHeaders, prepErr = prepareWebMediaForwardRequest(endpoint, modelInfo.Provider, targetURL, method, body, attemptBody, providerCfg, hasCustomBaseURL || hasSearchOverride)
		if prepErr != nil {
			rawErr, _ := json.Marshal(map[string]any{"error": prepErr.Error()})
			return &mediaForwardAttemptErr{
				status:    http.StatusBadRequest,
				headers:   http.Header{constants.HeaderContentType: {constants.ContentTypeJSON}},
				rawBody:   rawErr,
				retryable: false,
			}
		}
	}

	req, err := http.NewRequestWithContext(r.Context(), method, targetURL, bytes.NewReader(attemptBody))
	if err != nil {
		log.Error("media", "create request failed", "endpoint", endpoint, "error", err)
		return &mediaForwardAttemptErr{status: http.StatusInternalServerError, jsonMsg: "failed to create request", retryable: false}
	}

	req.Header = r.Header.Clone()
	req.Header.Del("Host")
	req.Header.Del("Content-Length")
	// The gateway caller's credentials are for the gateway, not the upstream
	// provider. Provider authentication is set below, so dropping these first
	// keeps a provider that does not authenticate on Authorization from
	// receiving the gateway key or the caller's cookies.
	req.Header.Del("Authorization")
	req.Header.Del("X-Api-Key")
	req.Header.Del("Cookie")
	req.Header.Del("Proxy-Authorization")
	for k, v := range providerCfg.StaticHeaders {
		req.Header.Set(k, v)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	if apiKey != "" && !noAuthKeyless {
		handlerutil.SetAuthHeader(req, apiKey, providerCfg.AuthHeader, providerCfg.AuthScheme)
	}
	// Log search query for observability (was "nebak" before)
	if endpoint == "/v1/search" {
		var qb struct {
			Query  string `json:"query"`
			Prompt string `json:"prompt"`
		}
		_ = json.Unmarshal(body, &qb)
		q := qb.Query
		if q == "" {
			q = qb.Prompt
		}
		if q != "" {
			log.Info("request", "POST "+endpoint, "provider", modelInfo.Provider, "model", modelInfo.Model, "query", q, "conn", connIDStr)
		}
	}
	start := time.Now()
	resp, err := doDirectOrClient(r.Context(), client, req, shouldRetryDirect(connData))
	if err != nil {
		log.Error("media", "upstream request failed", "endpoint", endpoint, "provider", modelInfo.Provider, "model", modelInfo.Model, "conn", connIDStr, "error", err)
		return &mediaForwardAttemptErr{
			status:    http.StatusBadGateway,
			jsonMsg:   "upstream request failed",
			retryable: r.Context().Err() == nil && !isVideoCreateEndpoint(endpoint),
		}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if errBody == nil {
			errBody = []byte{}
		}
		log.Warn("media", "upstream error", "endpoint", endpoint, "provider", modelInfo.Provider, "model", modelInfo.Model, "conn", connIDStr, "status", resp.StatusCode, "body", string(errBody[:min(1024, len(errBody))]))
		backoff := 0
		if conn != nil && h.Repo != nil {
			backoff = h.Repo.GetConnectionBackoffLevel(r.Context(), conn.ID)
		}
		snippet := string(errBody[:min(500, len(errBody))])
		classification := providers.ClassifyErrorForProvider(resp.StatusCode, snippet, backoff, modelInfo.Provider, errBody)
		shouldRotate := classification.ShouldFallback
		if isVideoCreateEndpoint(endpoint) && resp.StatusCode >= 500 {
			shouldRotate = false
		}
		if shouldRotate && conn != nil && h.Repo != nil && !handlerutil.IsProbeContext(r.Context()) {
			cooldownSec := max(classification.CooldownMs/1000, 1)
			_ = h.Repo.LockConnectionModel(r.Context(), conn.ID, mediaFailureLockModel(endpoint, modelInfo.Provider, modelInfo.Model), cooldownSec, classification.NewBackoffLevel)
		}
		return &mediaForwardAttemptErr{
			status:    resp.StatusCode,
			headers:   resp.Header.Clone(),
			rawBody:   errBody,
			retryable: shouldRotate,
		}
	}

	if isImageEndpoint(endpoint) && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusAccepted) && r.Header.Get("X-Async") != "true" && !strings.Contains(r.Header.Get("Prefer"), "respond-async") {
		respBytes, err := io.ReadAll(resp.Body)
		if err == nil {
			if jobID, isAsync := isAsyncImageJob(respBytes); isAsync {
				jobURL := strings.TrimSuffix(strings.TrimSuffix(targetURL, "/generations"), "/edits") + "/jobs/" + jobID
				polledBytes, polledStatus, pollErr := h.pollAsyncImageJob(r.Context(), client, jobURL, providerCfg.AuthHeader, providerCfg.AuthScheme, apiKey)
				if pollErr != nil {
					log.Error("media", "image job poll failed", "endpoint", endpoint, "provider", modelInfo.Provider, "job", jobID, "error", pollErr)
					return &mediaForwardAttemptErr{status: polledStatus, jsonMsg: pollErr.Error(), retryable: false}
				}
				copyUpstreamHeaders(w.Header(), resp.Header)
				w.Header().Del("Content-Length")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(polledStatus)
				w.Write(polledBytes)
				if conn != nil {
					if h.Repo != nil {
						_ = h.Repo.UpdateConnectionLastUsed(conn.ID)
						if !handlerutil.IsProbeContext(r.Context()) {
							_ = h.Repo.UnlockConnectionModel(r.Context(), conn.ID, modelInfo.Model)
						}
					}
					latencyMs := time.Since(start).Milliseconds()
					logInfo := &shared.UsageLogInfo{
						Provider:     modelInfo.Provider,
						Model:        modelInfo.Model,
						ConnectionID: conn.ID,
						APIKey:       apiKey,
						Endpoint:     endpoint,
					}
					h.ChatH.LogUsage(r.Context(), logInfo, nil, latencyMs, body, nil)
				}
				return nil
			}
			copyUpstreamHeaders(w.Header(), resp.Header)
			w.Header().Del("Content-Length")
			w.WriteHeader(resp.StatusCode)
			w.Write(respBytes)
			if conn != nil {
				if h.Repo != nil {
					_ = h.Repo.UpdateConnectionLastUsed(conn.ID)
					if !handlerutil.IsProbeContext(r.Context()) {
						_ = h.Repo.UnlockConnectionModel(r.Context(), conn.ID, modelInfo.Model)
					}
				}
				latencyMs := time.Since(start).Milliseconds()
				logInfo := &shared.UsageLogInfo{
					Provider:     modelInfo.Provider,
					Model:        modelInfo.Model,
					ConnectionID: conn.ID,
					APIKey:       apiKey,
					Endpoint:     endpoint,
				}
				h.ChatH.LogUsage(r.Context(), logInfo, nil, latencyMs, body, nil)
			}
			return nil
		}
	}

	copyUpstreamHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)

	if resp.StatusCode == http.StatusOK && conn != nil {
		if h.Repo != nil {
			_ = h.Repo.UpdateConnectionLastUsed(conn.ID)
			if !handlerutil.IsProbeContext(r.Context()) {
				_ = h.Repo.UnlockConnectionModel(r.Context(), conn.ID, mediaFailureLockModel(endpoint, modelInfo.Provider, modelInfo.Model))
			}
		}
		latencyMs := time.Since(start).Milliseconds()
		logInfo := &shared.UsageLogInfo{
			Provider:     modelInfo.Provider,
			Model:        modelInfo.Model,
			ConnectionID: conn.ID,
			APIKey:       apiKey,
			Endpoint:     endpoint,
		}
		h.ChatH.LogUsage(r.Context(), logInfo, nil, latencyMs, body, nil)
	}
	return nil
}

// rewriteMultipartModelPart rebuilds a multipart body with only the "model"
// part value replaced (upstream videoGeneration byte-exact parity). Every
// other part — including binary file bytes — is copied verbatim, so a model
// string occurring inside file bytes can never be corrupted.
func rewriteMultipartModelPart(body []byte, contentType, oldModel, newModel string) ([]byte, error) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil || params["boundary"] == "" {
		return nil, fmt.Errorf("invalid multipart content type: %w", err)
	}
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.SetBoundary(params["boundary"]); err != nil {
		return nil, err
	}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, err
		}
		value := string(data)
		if part.FormName() == "model" && strings.TrimSpace(value) == oldModel {
			value = newModel
		}
		fw, err := mw.CreatePart(part.Header)
		if err != nil {
			return nil, err
		}
		if _, err := fw.Write([]byte(value)); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// isImageEndpoint reports whether the endpoint is one of the gateway's image
// routes, in both the /v1-prefixed and bare spellings.
func isImageEndpoint(endpoint string) bool {
	switch endpoint {
	case "/v1/images/generations", "/images/generations",
		"/v1/images/edits", "/images/edits":
		return true
	}
	return false
}

// isVideoCreateEndpoint reports whether the endpoint creates a billable async
// video job (upstream videoGeneration CREATE_ROTATION_STATUSES parity:
// 5xx must not rotate — the job may already exist upstream).
func isVideoCreateEndpoint(endpoint string) bool {
	switch endpoint {
	case "/v1/videos/generations", "/videos/generations",
		"/v1/videos/edits", "/videos/edits",
		"/v1/videos/extensions", "/videos/extensions":
		return true
	}
	return false
}
