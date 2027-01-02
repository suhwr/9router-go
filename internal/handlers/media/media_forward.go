package media

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"9router/proxy/internal/handlers/chat"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
	"9router/proxy/internal/providers"
	"9router/proxy/internal/translator"
)

func (h *MediaHandler) forwardMediaRequest(w http.ResponseWriter, r *http.Request, body []byte, defaultModel, endpoint string) {
	w, r = wrapMediaResponseCapture(w, r)
	if handlerutil.GetServiceKind(r.Context()) == "" {
		r = r.WithContext(handlerutil.WithServiceKind(r.Context(), kindFromEndpoint(endpoint)))
	}
	model := defaultModel
	var reqBody struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &reqBody); err == nil && reqBody.Model != "" {
		model = reqBody.Model
	} else if isMultipartRequest(r) {
		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err == nil && params["boundary"] != "" {
			mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
			for {
				p, err := mr.NextPart()
				if err != nil {
					break
				}
				if p.FormName() == "model" {
					val, _ := io.ReadAll(p)
					if len(val) > 0 {
						model = strings.TrimSpace(string(val))
					}
					break
				}
			}
		}
	}
	if (endpoint == "/v1/search" || endpoint == "/v1/scrape") && (model == "search" || model == "default" || model == "web" || model == "webSearch") {
		model = h.defaultWebSearchModel()
	}
	if endpoint == "/v1/web/fetch" && (model == "fetch" || model == "default" || model == "web" || model == "webFetch") {
		model = h.defaultWebFetchModel()
	}
	// Bare provider IDs or aliases on web search/fetch endpoints (e.g. "searxng",
	// "jina-reader", "pplx", "bing", "ddg", "direct", "gemini", "openai") must
	// resolve to that provider instead of falling through to the default chat
	// fallback provider ("openai") when no DB connection exists.
	model = h.normalizeBareWebModel(endpoint, model)
	// Per-API-key access control. This is the single funnel for images, TTS,
	// STT, video, search, scrape and fetch, so gating here covers all of them
	// with the same decision the chat lane uses. It runs before any connection
	// selection so a denied model never reaches a provider.
	//
	// It also runs before the media caps. A cap answers 413 with the limit and
	// the measured figure; sent to a key that may not call the model at all,
	// that is a policy detail the key has no business learning — the answer it
	// is owed is 403.
	if !h.ChatH.EnforceModelAccess(w, r, model) {
		return
	}
	// Media input caps and request-level usage, at the one funnel every media
	// lane passes through. This still sits before model resolution and before
	// connection selection, which is what matters: an oversized request never
	// reaches an upstream call, because the call is what gets billed.
	if _, refused := guardMediaInput(w, r.Header.Get("Content-Type"), body); refused {
		return
	}
	r = r.WithContext(translator.WithRequestedModel(r.Context(), model))
	modelInfo, err := h.ChatH.ResolveModel(r.Context(), model)
	if err != nil {
		log.Warn("media", "resolve model failed", "endpoint", endpoint, "model", model, "error", err)
		handlerutil.WriteJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !handlerutil.IsProbeContext(r.Context()) {
		pendingKey := &mediaPendingContext{}
		pendingKey.set(modelInfo.Provider, modelInfo.Model, modelInfo.ConnectionID)
		r = r.WithContext(context.WithValue(r.Context(), mediaPendingContextKey{}, pendingKey))
		h.trackMediaPending(r, modelInfo.Provider, modelInfo.Model, modelInfo.ConnectionID, true, false)
		defer func() {
			provider, concrete, connID := pendingKey.snapshot()
			if provider == "" {
				provider = modelInfo.Provider
				concrete = modelInfo.Model
				connID = modelInfo.ConnectionID
			}
			h.trackMediaPending(r, provider, concrete, connID, false, false)
		}()
	}
	log.Debug("media", "forward request", "endpoint", endpoint, "model", model, "provider", modelInfo.Provider, "resolvedModel", modelInfo.Model)

	// Handle combo routing & fallback if model is a combo
	if len(modelInfo.ComboModels) > 0 {
		r = r.WithContext(handlerutil.WithComboName(r.Context(), model))
		candidates := modelInfo.ComboModels
		if h.ChatH != nil && !h.ChatH.ComboRespectsStoredOrder(model) {
			candidates = h.ChatH.ApplyComboStrategy(r.Context(), modelInfo.Strategy, modelInfo.ComboModels, model, modelInfo.StickyLimit)
		}
		var lastErr string
		lastStatus := http.StatusBadGateway
		for _, entry := range candidates {
			subInfo, err := h.ChatH.ResolveModel(r.Context(), entry)
			if err != nil {
				continue
			}
			if endpoint == "/v1/search" {
				h.recordMediaPendingTarget(r, subInfo.Provider, subInfo.Model, subInfo.ConnectionID)
				if handled, dErr := h.dispatchWebSearchProvider(w, r, body, subInfo); handled {
					if dErr == nil {
						h.logMediaUsage(r, subInfo.Provider, subInfo.Model, subInfo.ConnectionID, "", endpoint, 0, body)
						return
					}
					lastErr, lastStatus = searchErrorParts(dErr)
					continue
				}
			}
			if endpoint == "/v1/web/fetch" || endpoint == "/v1/scrape" {
				h.recordMediaPendingTarget(r, subInfo.Provider, subInfo.Model, subInfo.ConnectionID)
				if handled, dErr := h.dispatchWebFetchProvider(w, r, body, subInfo); handled {
					if dErr == nil {
						h.logMediaUsage(r, subInfo.Provider, subInfo.Model, subInfo.ConnectionID, "", endpoint, 0, body)
						return
					}
					lastErr, lastStatus = searchErrorParts(dErr)
					continue
				}
			}
			if (endpoint == "/v1/images/generations" || endpoint == "/images/generations" ||
				endpoint == "/v1/images/edits" || endpoint == "/images/edits") && (subInfo.Provider == "antigravity" || subInfo.Provider == "ag") {
				if err := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleAntigravityImage(w, r, body, subInfo)
				}); err == nil {
					return
				} else {
					lastErr = err.Error()
					continue
				}
			}
			// Gemini image models answer the native generateContent shape, not
			// the OpenAI images endpoint the generic forward would dial.
			if (endpoint == "/v1/images/generations" || endpoint == "/images/generations" ||
				endpoint == "/v1/images/edits" || endpoint == "/images/edits") && (subInfo.Provider == "gemini" || subInfo.Provider == "gm") {
				if err := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleGeminiImage(w, r, body, subInfo)
				}); err == nil {
					return
				} else {
					lastErr = err.Error()
					continue
				}
			}
			// Codex image models are Responses-API models, not an image endpoint.
			if (endpoint == "/v1/images/generations" || endpoint == "/images/generations" ||
				endpoint == "/v1/images/edits" || endpoint == "/images/edits") && (subInfo.Provider == "codex" || subInfo.Provider == "cx") {
				if err := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleCodexImage(w, r, body, subInfo)
				}); err == nil {
					return
				} else {
					lastErr = err.Error()
					continue
				}
			}
			// Cloudflare AI image models answer /ai/run/<model>, which the
			// generic forwarder cannot reach — dedicated lane for all of them.
			if (endpoint == "/v1/images/generations" || endpoint == "/images/generations" ||
				endpoint == "/v1/images/edits" || endpoint == "/images/edits") && isCloudflareImageModel(subInfo) {
				if err := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleCloudflareImage(w, r, body, subInfo)
				}); err == nil {
					return
				} else {
					lastErr = err.Error()
					continue
				}
			}
			// HuggingFace router image models are served by fal-ai behind the
			// router: its own JSON in, { images: [{ url }] } out — not the
			// OpenAI body and raw bytes the generic forward sends.
			if (endpoint == "/v1/images/generations" || endpoint == "/images/generations" ||
				endpoint == "/v1/images/edits" || endpoint == "/images/edits") && isHFImageModel(subInfo) {
				if err := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleHFImage(w, r, body, subInfo)
				}); err == nil {
					return
				} else {
					lastErr = err.Error()
					continue
				}
			}

			if (endpoint == "/v1/audio/transcriptions" || endpoint == "/audio/transcriptions") && (subInfo.Provider == "antigravity" || subInfo.Provider == "ag") {
				if err := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleAntigravitySTT(w, r, body, subInfo)
				}); err == nil {
					return
				} else {
					lastErr = err.Error()
					continue
				}
			}
			// ElevenLabs Scribe: the vendor rejects the generic OpenAI-compatible
			// multipart body (model_id / language_code / xi-api-key).
			if (endpoint == "/v1/audio/transcriptions" || endpoint == "/audio/transcriptions") && (subInfo.Provider == "elevenlabs" || subInfo.Provider == "el") {
				if err := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleElevenLabsSTT(w, r, body, subInfo)
				}); err == nil {
					return
				} else {
					lastErr = err.Error()
					continue
				}
			}

			// Realtime STT: dispatched on the model's transport marker, never on a
			// hardcoded id, so a new streaming provider extends through data.
			if isTranscriptionEndpoint(endpoint) &&
				providers.ResolveModelTransport(subInfo.Provider, subInfo.Model) == providers.TransportGeminiLive {
				if err := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleGeminiLiveSTT(w, r, body, subInfo)
				}); err == nil {
					return
				} else {
					lastErr = err.Error()
					continue
				}
			}

			// Gemini STT (whole-file REST): the native generateContent lane.
			// The generic forward dialled the OpenAI multipart route Google
			// answers 404.
			if isTranscriptionEndpoint(endpoint) && (subInfo.Provider == "gemini" || subInfo.Provider == "gm") {
				if err := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleGeminiSTT(w, r, body, subInfo)
				}); err == nil {
					return
				} else {
					lastErr = err.Error()
					continue
				}
			}

			// UC web image: the persona image API needs a minted Clerk session,
			// not a bearer key, so the generic forward cannot reach it.
			if isImageEndpoint(endpoint) && (subInfo.Provider == "uc-web" || subInfo.Provider == "uc") {
				laneErr := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleUcWebImage(w, r, body, subInfo)
				})
				if laneErr == nil {
					return
				}
				lastErr = laneErr.Error()
				continue
			}

			// UC web video: generation posts to the persona video API and polls
			// the result URL, so it shares the image lane's session plumbing.
			if isVideoCreateEndpoint(endpoint) && (subInfo.Provider == "uc-web" || subInfo.Provider == "uc") {
				laneErr := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleUcWebVideo(w, r, body, subInfo)
				})
				if laneErr == nil {
					return
				}
				lastErr = laneErr.Error()
				continue
			}

			// veoaifree.com free tier: WordPress AJAX with a scraped CSRF
			// nonce, not an OpenAI-compatible endpoint.
			if isImageEndpoint(endpoint) && (subInfo.Provider == "veoaifree-web" || subInfo.Provider == "veo-free") {
				laneErr := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleVeoFreeWebImage(w, r, body, subInfo)
				})
				if laneErr == nil {
					return
				}
				lastErr = laneErr.Error()
				continue
			}
			if isVideoCreateEndpoint(endpoint) && (subInfo.Provider == "veoaifree-web" || subInfo.Provider == "veo-free") {
				laneErr := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleVeoFreeWebVideo(w, r, body, subInfo)
				})
				if laneErr == nil {
					return
				}
				lastErr = laneErr.Error()
				continue
			}

			// grok.com Imagine: the Cloudflare-gated conversations/new endpoint
			// and the assets.grok.com download live in the chat executor's
			// transport, so the lane delegates there.
			if isImageEndpoint(endpoint) && (subInfo.Provider == "grok-web" || subInfo.Provider == "gw") {
				laneErr := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleGrokWebImage(w, r, body, subInfo)
				})
				if laneErr == nil {
					return
				}
				lastErr = laneErr.Error()
				continue
			}
			if isVideoCreateEndpoint(endpoint) && (subInfo.Provider == "grok-web" || subInfo.Provider == "gw") {
				laneErr := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleGrokWebVideo(w, r, body, subInfo)
				})
				if laneErr == nil {
					return
				}
				lastErr = laneErr.Error()
				continue
			}

			// Codex OAuth transcription: a fixed ChatGPT endpoint addressed with
			// the Codex account's own identity, and only the model "transcribe"
			// is valid on it.
			if isTranscriptionEndpoint(endpoint) && (subInfo.Provider == "codex" || subInfo.Provider == "cx") {
				if subInfo.Model != codexSTTModel {
					lastErr = codexSTTModelHintMsg
					lastStatus = http.StatusBadRequest
					continue
				}
				laneErr := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleCodexSTT(w, r, body, subInfo)
				})
				if laneErr == nil {
					return
				}
				lastErr = laneErr.Error()
				continue
			}

			// xAI file transcription: the native Grok wire takes
			// model-first, file-last multipart at a fixed base URL, so
			// the OpenAI-compatible rebuild cannot serve it (upstream
			// sttCore.js transcribeXai, daba1e00).
			if isTranscriptionEndpoint(endpoint) && (subInfo.Provider == "xai") {
				laneErr := h.runMediaLane(r, subInfo, endpoint, body, func() error {
					return h.handleXaiSTT(w, r, body, subInfo)
				})
				if laneErr == nil {
					return
				}
				lastErr = laneErr.Error()
				lastStatus = http.StatusBadGateway
				var stErr *xaiSTTError
				if errors.As(laneErr, &stErr) {
					lastStatus = stErr.status
				}
				continue
			}

			conn, connData, err := h.ChatH.GetBestConnectionWithContext(r.Context(), subInfo.Provider, subInfo.ConnectionID, nil, subInfo.Model)
			noAuthKeyless := false
			if err != nil || connData == nil {
				if cfg, ok := providers.KnownProviders[subInfo.Provider]; ok && (cfg.NoAuth || cfg.DefaultAPIKey != "") {
					apiKey := cfg.DefaultAPIKey
					if apiKey == "" {
						noAuthKeyless = true
					}
					connData = &chat.ConnectionData{
						APIKey:      apiKey,
						ProxyPoolID: h.ChatH.ResolveProviderProxyPoolID(subInfo.Provider),
					}
				} else {
					lastErr = fmt.Sprintf("no connection for %s", subInfo.Provider)
					continue
				}
			}
			providerCfg, err := h.ChatH.GetProviderConfig(subInfo.Provider, connData)
			if err != nil {
				lastErr = err.Error()
				continue
			}
			if (conn == nil || conn.ID == "noauth") && providerCfg != nil && providerCfg.NoAuth && providerCfg.DefaultAPIKey == "" {
				noAuthKeyless = true
			}
			apiKey := chat.ExtractAPIKey(connData)
			if apiKey == "" && !noAuthKeyless {
				if providerCfg != nil && providerCfg.DefaultAPIKey != "" {
					apiKey = providerCfg.DefaultAPIKey
				} else if providerCfg != nil && providerCfg.NoAuth {
					noAuthKeyless = true
				} else {
					lastErr = "no API key"
					continue
				}
			}

			finalBody := handlerutil.UpdateModelInBody(body, subInfo.Model)
			if isMultipartRequest(r) && model != "" && model != subInfo.Model {
				if rebuilt, err := rewriteMultipartModelPart(body, r.Header.Get("Content-Type"), model, subInfo.Model); err == nil {
					finalBody = rebuilt
				} else {
					log.Warn("media", "combo multipart model rewrite skipped", "endpoint", endpoint, "error", err)
				}
			}
			if isVideoCreateEndpoint(endpoint) && isXAIVideoProvider(subInfo.Provider) {
				finalBody = formatXAIVideoPayload(finalBody)
			}
			// Cloudflare AI's flux-1-schnell schema rejects width/height — handled
			// by the cloudflare image lane, not here.

			// The endpoint the caller used is a route on this gateway, not a
			// path on the vendor's host: appending it to BaseURL built URLs the
			// vendor never serves (tavily got api.tavily.com/search/v1/search,
			// serper got google.serper.dev/v1/search). Each vendor publishes its
			// own search/fetch URL and verb in the registry.
			targetURL := mediaForwardURL(providerCfg, connData, endpoint)
			method := r.Method
			var extraHeaders map[string]string
			if endpoint == "/v1/search" {
				resolvedURL, err := resolveSearchURL(providerCfg, connData.ProviderSpecificData, targetURL)
				if err != nil {
					lastErr = err.Error()
					lastStatus = http.StatusBadRequest
					continue
				}
				targetURL = resolvedURL
				if providerCfg.SearchMethod != "" {
					method = strings.ToUpper(providerCfg.SearchMethod)
				} else {
					method = http.MethodPost
				}
			}
			if endpoint == "/v1/search" || endpoint == "/v1/web/fetch" {
				hasSearchOverride := connData != nil && psdStr(connData.ProviderSpecificData, "baseUrl") != ""
				var prepErr error
				targetURL, method, finalBody, extraHeaders, prepErr = prepareWebMediaForwardRequest(endpoint, subInfo.Provider, targetURL, method, body, finalBody, providerCfg, hasSearchOverride)
				if prepErr != nil {
					lastErr = prepErr.Error()
					lastStatus = http.StatusBadRequest
					continue
				}
			}
			req, err := handlerutil.NewOutboundRequest(r.Context(), method, targetURL, bytes.NewReader(finalBody))
			if err != nil {
				lastErr = err.Error()
				continue
			}
			// Start from the caller's headers, but drop the credentials that belong to
			// the gateway rather than the upstream provider. Provider auth is set
			// below, so a provider authenticating on another header cannot receive
			// the gateway key or the caller's cookies.
			req.Header = r.Header.Clone()
			req.Header.Del("Host")
			req.Header.Del("Content-Length")
			req.Header.Del("Accept-Encoding")
			req.Header.Del("Authorization")
			req.Header.Del("X-Api-Key")
			req.Header.Del("Cookie")
			req.Header.Del("Proxy-Authorization")
			req.Header.Del("X-9r-Cli-Token")
			req.Header.Del("X-9r-Password")
			req.Header.Del("X-9r-Totp")
			for k, v := range providerCfg.StaticHeaders {
				req.Header.Set(k, v)
			}
			for k, v := range extraHeaders {
				req.Header.Set(k, v)
			}
			if apiKey != "" && !noAuthKeyless {
				handlerutil.SetAuthHeader(req, apiKey, providerCfg.AuthHeader, providerCfg.AuthScheme)
			}
			client, clientErr := h.ChatH.GetClientForConnection(connData)
			if clientErr != nil {
				lastErr = clientErr.Error()
				continue
			}
			connIDShort := ""
			if conn != nil {
				connIDShort = conn.ID[:min(8, len(conn.ID))]
			}
			// The client is the chat handler's shared one; guard its redirects
			// so a combo search that answers 302 to a private address is
			// refused rather than followed.
			client = guardMediaRedirects(client)
			connID := ""
			if conn != nil {
				connID = conn.ID
			}
			attemptStart := time.Now()
			h.recordMediaPendingTarget(r, subInfo.Provider, subInfo.Model, connID)
			resp, err := client.Do(req)
			if err != nil {
				log.Warn("media", "upstream combo request failed", "endpoint", endpoint, "provider", subInfo.Provider, "model", subInfo.Model, "conn", connIDShort, "error", err)
				// A cancelled caller is not a failed model. Trying the next
				// member of the combo would make a fresh upstream connection
				// for a client that has already gone.
				if r.Context().Err() != nil {
					handlerutil.WriteJSONError(w, 499, "client closed request")
					return
				}
				lastErr = err.Error()
				continue
			}
			if resp.StatusCode >= 400 {
				errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1*1024))
				_ = resp.Body.Close()
				errText := strings.TrimSpace(string(errBody))
				if errText == "" {
					errText = resp.Status
				}
				log.Warn("media", "upstream combo error", "endpoint", endpoint, "provider", subInfo.Provider, "model", subInfo.Model, "conn", connIDShort, "status", resp.StatusCode, "body", errText)
				// Park the failed seat the way tryMediaForwardConn does:
				// classify the error, then lock the connection for this
				// model so the next request skips the dead seat instead of
				// paying its upstream round trip again.
				backoff := 0
				if conn != nil && h.Repo != nil {
					backoff = h.Repo.GetConnectionBackoffLevel(r.Context(), conn.ID)
				}
				snippet := string(errBody[:min(500, len(errBody))])
				classification := providers.ClassifyErrorForProvider(resp.StatusCode, snippet, backoff, subInfo.Provider, errBody)
				// Upstream parity (videoGeneration CREATE_ROTATION_STATUSES):
				// billable video creation must not rotate on 5xx — the job
				// may already exist upstream. Auth/quota errors rotate.
				if isVideoCreateEndpoint(endpoint) && resp.StatusCode >= 500 {
					lastErr = fmt.Sprintf("upstream status %d: %s", resp.StatusCode, errText[:min(200, len(errText))])
					lastStatus = resp.StatusCode
					break
				}
				if classification.ShouldFallback && conn != nil && h.Repo != nil && !handlerutil.IsProbeContext(r.Context()) {
					cooldownSec := max(classification.CooldownMs/1000, 1)
					_ = h.Repo.LockConnectionModel(r.Context(), conn.ID, mediaFailureLockModel(endpoint, subInfo.Provider, subInfo.Model), cooldownSec, classification.NewBackoffLevel)
				}
				h.logMediaFailure(r, subInfo.Provider, subInfo.Model, connID, apiKey, endpoint, time.Since(attemptStart).Milliseconds(), body, fmt.Errorf("upstream status %d: %s", resp.StatusCode, snippet))
				lastErr = fmt.Sprintf("upstream status %d: %s", resp.StatusCode, errText[:min(200, len(errText))])
				lastStatus = resp.StatusCode
				continue
			}
			defer func() { _ = resp.Body.Close() }()
			if isImageEndpoint(endpoint) && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusAccepted) && r.Header.Get("X-Async") != "true" && !strings.Contains(r.Header.Get("Prefer"), "respond-async") {
				respBytes, err := io.ReadAll(resp.Body)
				if err == nil {
					if jobID, isAsync := isAsyncImageJob(respBytes); isAsync {
						jobURL := strings.TrimSuffix(strings.TrimSuffix(targetURL, "/generations"), "/edits") + "/jobs/" + jobID
						polledBytes, polledStatus, pollErr := h.pollAsyncImageJob(r.Context(), client, jobURL, providerCfg.AuthHeader, providerCfg.AuthScheme, apiKey)
						if pollErr != nil {
							log.Warn("media", "image job poll failed", "endpoint", endpoint, "provider", subInfo.Provider, "job", jobID, "error", pollErr)
							lastErr = pollErr.Error()
							lastStatus = polledStatus
							continue
						}
						mediaRespCaptureFromRequest(r).recordUpstreamUsageJSON(polledBytes)
						copyUpstreamHeaders(w.Header(), resp.Header)
						w.Header().Del("Content-Length")
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(polledStatus)
						_, _ = w.Write(polledBytes)
						if conn != nil {
							_ = h.Repo.UpdateConnectionLastUsed(conn.ID)
						}
						h.logMediaUsage(r, subInfo.Provider, subInfo.Model, connID, apiKey, endpoint, time.Since(attemptStart).Milliseconds(), body)
						return
					}
					mediaRespCaptureFromRequest(r).recordUpstreamUsageJSON(respBytes)
					copyUpstreamHeaders(w.Header(), resp.Header)
					w.Header().Del("Content-Length")
					w.WriteHeader(resp.StatusCode)
					_, _ = w.Write(respBytes)
					if conn != nil {
						_ = h.Repo.UpdateConnectionLastUsed(conn.ID)
					}
					h.logMediaUsage(r, subInfo.Provider, subInfo.Model, connID, apiKey, endpoint, time.Since(attemptStart).Milliseconds(), body)
					return
				}
			}
			copyUpstreamHeaders(w.Header(), resp.Header)
			w.WriteHeader(resp.StatusCode)
			// The status line is already on the wire, so a copy failure is the
			// client going away mid-stream: there is no response left to turn
			// into an error, so it is logged and the request ends here.
			if _, err := io.Copy(w, resp.Body); err != nil {
				connID := ""
				if conn != nil {
					connID = conn.ID[:min(8, len(conn.ID))]
				}
				log.Warn("media", "client stream ended early", "endpoint", endpoint, "conn", connID, "err", err)
			}
			// Best-effort bookkeeping after a served request; a failure here
			// must not turn a 200 into an error.
			if conn != nil {
				_ = h.Repo.UpdateConnectionLastUsed(conn.ID)
				h.clearMediaAccountStateOnSuccess(r, conn.ID, subInfo.Model)
			}
			h.logMediaUsage(r, subInfo.Provider, subInfo.Model, connID, apiKey, endpoint, time.Since(attemptStart).Milliseconds(), body)
			return
		}
		handlerutil.WriteJSONError(w, lastStatus, fmt.Sprintf("all combo models failed: %s", lastErr))
		return
	}

	if endpoint == "/v1/search" {
		if handled, dErr := h.dispatchWebSearchProvider(w, r, body, modelInfo); handled {
			if dErr != nil {
				writeSearchError(w, dErr)
			} else {
				h.logMediaUsage(r, modelInfo.Provider, modelInfo.Model, modelInfo.ConnectionID, "", endpoint, 0, body)
			}
			return
		}
	}
	if endpoint == "/v1/web/fetch" || endpoint == "/v1/scrape" {
		if handled, dErr := h.dispatchWebFetchProvider(w, r, body, modelInfo); handled {
			if dErr != nil {
				writeSearchError(w, dErr)
			} else {
				h.logMediaUsage(r, modelInfo.Provider, modelInfo.Model, modelInfo.ConnectionID, "", endpoint, 0, body)
			}
			return
		}
	}
	if (endpoint == "/v1/images/generations" || endpoint == "/images/generations" ||
		endpoint == "/v1/images/edits" || endpoint == "/images/edits") && (modelInfo.Provider == "antigravity" || modelInfo.Provider == "ag") {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleAntigravityImage(w, r, body, modelInfo)
		}); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	// Gemini image models answer the native generateContent shape, not the
	// OpenAI images endpoint the generic forward would dial.
	if (endpoint == "/v1/images/generations" || endpoint == "/images/generations" ||
		endpoint == "/v1/images/edits" || endpoint == "/images/edits") && (modelInfo.Provider == "gemini" || modelInfo.Provider == "gm") {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleGeminiImage(w, r, body, modelInfo)
		}); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	// Codex image models are Responses-API models, not an image endpoint.
	if (endpoint == "/v1/images/generations" || endpoint == "/images/generations" ||
		endpoint == "/v1/images/edits" || endpoint == "/images/edits") && (modelInfo.Provider == "codex" || modelInfo.Provider == "cx") {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleCodexImage(w, r, body, modelInfo)
		}); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadGateway, err.Error())
		}
		return
	}

	// Cloudflare AI image models answer /ai/run/<model>, which the generic
	// forwarder cannot reach — dedicated lane for all of them.
	if (endpoint == "/v1/images/generations" || endpoint == "/images/generations" ||
		endpoint == "/v1/images/edits" || endpoint == "/images/edits") && isCloudflareImageModel(modelInfo) {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleCloudflareImage(w, r, body, modelInfo)
		}); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadGateway, err.Error())
		}
		return
	}

	// HuggingFace router image models are served by fal-ai behind the router
	// (upstream decolua/9router#3155c4da).
	if (endpoint == "/v1/images/generations" || endpoint == "/images/generations" ||
		endpoint == "/v1/images/edits" || endpoint == "/images/edits") && isHFImageModel(modelInfo) {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleHFImage(w, r, body, modelInfo)
		}); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	// UC web: the persona image API needs a minted Clerk session, not a bearer
	// key, so the generic forward cannot reach it.
	if (endpoint == "/v1/images/generations" || endpoint == "/images/generations" ||
		endpoint == "/v1/images/edits" || endpoint == "/images/edits") && (modelInfo.Provider == "uc-web" || modelInfo.Provider == "uc") {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleUcWebImage(w, r, body, modelInfo)
		}); err != nil {
			writeUcMediaError(w, err)
		}
		return
	}

	// UC web video: generation posts to the persona video API and polls the
	// result URL, so it shares the image lane's session plumbing.
	if (endpoint == "/v1/videos/generations" || endpoint == "/videos/generations") && (modelInfo.Provider == "uc-web" || modelInfo.Provider == "uc") {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleUcWebVideo(w, r, body, modelInfo)
		}); err != nil {
			writeUcMediaError(w, err)
		}
		return
	}

	// veoaifree.com free tier: WordPress AJAX with a scraped CSRF nonce, not
	// an OpenAI-compatible endpoint.
	if (endpoint == "/v1/images/generations" || endpoint == "/images/generations" ||
		endpoint == "/v1/images/edits" || endpoint == "/images/edits") && (modelInfo.Provider == "veoaifree-web" || modelInfo.Provider == "veo-free") {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleVeoFreeWebImage(w, r, body, modelInfo)
		}); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	if (endpoint == "/v1/videos/generations" || endpoint == "/videos/generations") && (modelInfo.Provider == "veoaifree-web" || modelInfo.Provider == "veo-free") {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleVeoFreeWebVideo(w, r, body, modelInfo)
		}); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadGateway, err.Error())
		}
		return
	}

	// grok.com Imagine: the Cloudflare-gated conversations/new endpoint and
	// the assets.grok.com download live in the chat executor's transport, so
	// the lane delegates there (upstream imageProvider useExecutor: true).
	if (endpoint == "/v1/images/generations" || endpoint == "/images/generations" ||
		endpoint == "/v1/images/edits" || endpoint == "/images/edits") && (modelInfo.Provider == "grok-web" || modelInfo.Provider == "gw") {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleGrokWebImage(w, r, body, modelInfo)
		}); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	if (endpoint == "/v1/videos/generations" || endpoint == "/videos/generations") && (modelInfo.Provider == "grok-web" || modelInfo.Provider == "gw") {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleGrokWebVideo(w, r, body, modelInfo)
		}); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	if isTranscriptionEndpoint(endpoint) && (modelInfo.Provider == "antigravity" || modelInfo.Provider == "ag") {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleAntigravitySTT(w, r, body, modelInfo)
		}); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadGateway, err.Error())
		}
		return
	}

	// ElevenLabs Scribe: the vendor rejects the generic OpenAI-compatible
	// multipart body (model_id / language_code / xi-api-key).
	if isTranscriptionEndpoint(endpoint) && (modelInfo.Provider == "elevenlabs" || modelInfo.Provider == "el") {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleElevenLabsSTT(w, r, body, modelInfo)
		}); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadGateway, err.Error())
		}
		return
	}

	// Codex OAuth transcription: a fixed ChatGPT endpoint addressed with the
	// Codex account's own identity, so no connection URL override applies and
	// only the model "transcribe" is valid here.
	if isTranscriptionEndpoint(endpoint) && (modelInfo.Provider == "codex" || modelInfo.Provider == "cx") {
		if modelInfo.Model != codexSTTModel {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, codexSTTModelHintMsg)
			return
		}
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleCodexSTT(w, r, body, modelInfo)
		}); err != nil {
			var stErr *codexSTTError
			if errors.As(err, &stErr) {
				handlerutil.WriteJSONError(w, stErr.status, stErr.message)
			} else {
				handlerutil.WriteJSONError(w, http.StatusBadGateway, err.Error())
			}
		}
		return
	}

	// Realtime STT: dispatched on the model's transport marker, never on a
	// hardcoded id, so a new streaming provider extends through data.
	if isTranscriptionEndpoint(endpoint) &&
		providers.ResolveModelTransport(modelInfo.Provider, modelInfo.Model) == providers.TransportGeminiLive {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleGeminiLiveSTT(w, r, body, modelInfo)
		}); err != nil {
			writeLiveSTTError(w, err)
		}
		return
	}

	// Gemini STT (whole-file REST): the native generateContent lane. The
	// generic forward dialled the OpenAI multipart route Google answers 404.
	if isTranscriptionEndpoint(endpoint) && (modelInfo.Provider == "gemini" || modelInfo.Provider == "gm") {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleGeminiSTT(w, r, body, modelInfo)
		}); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadGateway, err.Error())
		}
		return
	}

	// xAI file transcription: the native Grok wire takes model-first,
	// file-last multipart at a fixed base URL, so the OpenAI-compatible
	// rebuild cannot serve it (upstream sttCore.js transcribeXai, daba1e00).
	if isTranscriptionEndpoint(endpoint) && (modelInfo.Provider == "xai") {
		if err := h.runMediaLane(r, modelInfo, endpoint, body, func() error {
			return h.handleXaiSTT(w, r, body, modelInfo)
		}); err != nil {
			var stErr *xaiSTTError
			if errors.As(err, &stErr) {
				handlerutil.WriteJSONError(w, stErr.status, stErr.message)
			} else {
				handlerutil.WriteJSONError(w, http.StatusBadGateway, err.Error())
			}
		}
		return
	}

	preferredConnID := preferredMediaConnID(r, modelInfo)

	baseFinalBody := body
	if !isMultipartRequest(r) {
		baseFinalBody = handlerutil.UpdateModelInBody(body, modelInfo.Model)
	} else if model != "" && model != modelInfo.Model {
		// Upstream parity (videoGeneration byte-exact multipart): never
		// rewrite inside the binary payload — a byte.Replace could corrupt
		// file bytes that happen to match. Rebuild only the model part.
		if rebuilt, err := rewriteMultipartModelPart(body, r.Header.Get("Content-Type"), model, modelInfo.Model); err == nil {
			baseFinalBody = rebuilt
		} else {
			log.Warn("media", "multipart model rewrite skipped", "endpoint", endpoint, "error", err)
		}
	}
	if isVideoCreateEndpoint(endpoint) && isXAIVideoProvider(modelInfo.Provider) && !isMultipartRequest(r) {
		baseFinalBody = formatXAIVideoPayload(baseFinalBody)
	}

	usePinned := preferredConnID != ""
	excludeIDs := []string{}
	tried := make(map[string]struct{})
	var lastErr *mediaForwardAttemptErr

	for {
		if r.Context().Err() != nil {
			if lastErr != nil {
				lastErr.write(w)
				return
			}
			handlerutil.WriteJSONError(w, http.StatusBadGateway, r.Context().Err().Error())
			return
		}
		conn, connData, err := h.ChatH.GetBestConnectionWithContext(r.Context(), modelInfo.Provider, preferredConnID, excludeIDs, modelInfo.Model)
		if err != nil || connData == nil {
			if len(excludeIDs) == 0 {
				if cfg, ok := providers.KnownProviders[modelInfo.Provider]; ok && (cfg.NoAuth || cfg.DefaultAPIKey != "") {
					apiKey := cfg.DefaultAPIKey
					if apiKey == "" {
						apiKey = "public"
					}
					conn = nil
					connData = &chat.ConnectionData{
						APIKey:      apiKey,
						ProxyPoolID: h.ChatH.ResolveProviderProxyPoolID(modelInfo.Provider),
					}
				}
			}
			if connData == nil {
				if lastErr != nil {
					lastErr.write(w)
					return
				}
				log.Warn("media", "no connection", "endpoint", endpoint, "provider", modelInfo.Provider, "model", modelInfo.Model, "error", err)
				handlerutil.WriteJSONError(w, http.StatusNotFound, mediaConnectionError(err, modelInfo.Provider))
				return
			}
		}
		if conn != nil {
			if _, seen := tried[conn.ID]; seen {
				if lastErr != nil {
					lastErr.write(w)
					return
				}
				handlerutil.WriteJSONError(w, http.StatusNotFound, mediaConnectionError(nil, modelInfo.Provider))
				return
			}
			tried[conn.ID] = struct{}{}
		}

		attemptErr := h.tryMediaForwardConn(w, r, body, baseFinalBody, modelInfo, endpoint, conn, connData)
		if attemptErr == nil {
			return
		}
		lastErr = attemptErr
		if conn == nil || usePinned || !attemptErr.retryable || r.Context().Err() != nil {
			lastErr.write(w)
			return
		}
		excludeIDs = append(excludeIDs, conn.ID)
	}
}

// cleanMediaBaseURL trims known API lane routes and /v1 prefixes so that
// the returned base URL can be safely joined with /v1/... endpoints without
// creating broken paths like /v1/responses/v1/images/generations.
func cleanMediaBaseURL(raw string) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	for {
		prev := base
		for _, s := range []string{
			"/chat/completions",
			"/chat",
			"/responses",
			"/completions",
			"/messages",
			"/embeddings",
			"/systemone",
			"/rerank",
		} {
			base = strings.TrimSuffix(base, s)
		}
		base = strings.TrimSuffix(base, "/v1")
		base = strings.TrimSuffix(base, "/v1beta")
		base = strings.TrimRight(base, "/")
		if base == prev {
			break
		}
	}
	return base
}
