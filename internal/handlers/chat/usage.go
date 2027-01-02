package chat

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"encoding/hex"
	json "encoding/json/v2"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"9router/proxy/internal/budget"
	"9router/proxy/internal/constants"
	"9router/proxy/internal/db"
	"9router/proxy/internal/detection"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
	"9router/proxy/internal/middleware"
	"9router/proxy/internal/observ"
	"9router/proxy/internal/pricing"
	"9router/proxy/internal/translator"
	"9router/proxy/internal/usagetracker"
	"9router/proxy/internal/webhook"
)

func reqIDNonce() string {
	var b [4]byte
	_, _ = crand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (h *ChatHandler) shouldLogRequestDetail(ctx context.Context, isError bool) bool {
	if h == nil || h.Repo == nil {
		return true
	}
	settings := h.settingsForRequest(ctx)
	if settings == nil {
		return true
	}
	if settings.ObservabilityMode == "off" {
		return false
	}
	if settings.ObservabilityMode == "errors_only" && !isError {
		return false
	}
	return true
}

type mediaUsageEvidenceContextKey struct{}

type mediaUsageEvidenceFlags struct {
	inputReported  bool
	outputReported bool
}

// WithMediaUsageEvidence marks whether a media handler's input/output token
// counts came directly from upstream JSON usage (reported) or were estimated
// from request/response content (estimated).
func WithMediaUsageEvidence(ctx context.Context, inputReported, outputReported bool) context.Context {
	return context.WithValue(ctx, mediaUsageEvidenceContextKey{}, mediaUsageEvidenceFlags{
		inputReported:  inputReported,
		outputReported: outputReported,
	})
}

func mediaUsageEvidenceFromContext(ctx context.Context) mediaUsageEvidenceFlags {
	if ctx == nil {
		return mediaUsageEvidenceFlags{}
	}
	v, _ := ctx.Value(mediaUsageEvidenceContextKey{}).(mediaUsageEvidenceFlags)
	return v
}

func (h *ChatHandler) LogUsage(ctx context.Context, info *UsageLogInfo, usage *translator.OpenAIUsage, latencyMs int64, requestBody []byte, metrics *streamMetrics) {
	h.logUsage(ctx, info, usage, latencyMs, requestBody, metrics)
}

// logUsage persists a usage record and updates connection metadata.
// addCacheCreationSplit records Anthropic's per-window split of a cache write
// beside the total. An upstream that does not report it leaves both at zero, so
// a row that never carried the split stays distinguishable from a 5m-only write.
func addCacheCreationSplit(tokens map[string]int, usage *translator.OpenAIUsage) {
	if usage.CacheCreation5mInputTokens > 0 {
		tokens["cache_creation_5m_input_tokens"] = usage.CacheCreation5mInputTokens
	}
	if usage.CacheCreation1hInputTokens > 0 {
		tokens["cache_creation_1h_input_tokens"] = usage.CacheCreation1hInputTokens
	}
}

// cacheCreationSplitJSON renders the split as comma-free JSON members, or ""
// when the upstream never reported it. joinJSONTail adds the separators.
func cacheCreationSplitJSON(usage *translator.OpenAIUsage) string {
	var parts []string
	if usage.CacheCreation5mInputTokens > 0 {
		parts = append(parts, fmt.Sprintf(`"cache_creation_5m_input_tokens":%d`, usage.CacheCreation5mInputTokens))
	}
	if usage.CacheCreation1hInputTokens > 0 {
		parts = append(parts, fmt.Sprintf(`"cache_creation_1h_input_tokens":%d`, usage.CacheCreation1hInputTokens))
	}
	return strings.Join(parts, ",")
}

func appendJSONString(dst []byte, s string) []byte {
	const hexDigits = "0123456789abcdef"
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x20 && c != '"' && c != '\\' {
			continue
		}
		if start < i {
			dst = append(dst, s[start:i]...)
		}
		switch c {
		case '"':
			dst = append(dst, '\\', '"')
		case '\\':
			dst = append(dst, '\\', '\\')
		case '\b':
			dst = append(dst, '\\', 'b')
		case '\f':
			dst = append(dst, '\\', 'f')
		case '\n':
			dst = append(dst, '\\', 'n')
		case '\r':
			dst = append(dst, '\\', 'r')
		case '\t':
			dst = append(dst, '\\', 't')
		default:
			dst = append(dst, '\\', 'u', '0', '0', hexDigits[c>>4], hexDigits[c&0x0f])
		}
		start = i + 1
	}
	if start < len(s) {
		dst = append(dst, s[start:]...)
	}
	return append(dst, '"')
}

func buildUsageMetaJSON(provider, model, connID string, combo ...string) string {
	comboName := ""
	if len(combo) > 0 {
		comboName = strings.TrimSpace(combo[0])
	}
	buf := make([]byte, 0, 64+len(provider)+len(model)+len(connID)+len(comboName))
	buf = append(buf, `{"connectionId":`...)
	buf = appendJSONString(buf, connID)
	buf = append(buf, `,"model":`...)
	buf = appendJSONString(buf, model)
	buf = append(buf, `,"provider":`...)
	buf = appendJSONString(buf, provider)
	if comboName != "" {
		buf = append(buf, `,"combo":`...)
		buf = appendJSONString(buf, comboName)
	}
	buf = append(buf, '}')
	return string(buf)
}

func appendUsageFieldEvidenceJSON(buf []byte, key string, f usageFieldEvidence) []byte {
	f = f.withDefaultSource()
	buf = append(buf, '"')
	buf = append(buf, key...)
	buf = append(buf, `":{"source":`...)
	buf = appendJSONString(buf, string(f.Source))
	if f.Method != "" {
		buf = append(buf, `,"method":`...)
		buf = appendJSONString(buf, f.Method)
	}
	return append(buf, '}')
}

func buildUsageTokensJSON(usage *translator.OpenAIUsage, totalTokens, cachedTokens, cacheCreationTokens int, latencyMs, ttftMs int64, e usageEvidence) string {
	buf := make([]byte, 0, 320)
	buf = append(buf, `{"prompt_tokens":`...)
	buf = strconv.AppendInt(buf, int64(usage.PromptTokens), 10)
	buf = append(buf, `,"completion_tokens":`...)
	buf = strconv.AppendInt(buf, int64(usage.CompletionTokens), 10)
	buf = append(buf, `,"total_tokens":`...)
	buf = strconv.AppendInt(buf, int64(totalTokens), 10)
	buf = append(buf, `,"cached_tokens":`...)
	buf = strconv.AppendInt(buf, int64(cachedTokens), 10)
	buf = append(buf, `,"cache_creation_input_tokens":`...)
	buf = strconv.AppendInt(buf, int64(cacheCreationTokens), 10)
	buf = append(buf, `,"reasoning_tokens":`...)
	buf = strconv.AppendInt(buf, int64(usage.ReasoningTokens()), 10)
	buf = append(buf, `,"latency_ms":`...)
	buf = strconv.AppendInt(buf, latencyMs, 10)
	buf = append(buf, `,"ttft_ms":`...)
	buf = strconv.AppendInt(buf, ttftMs, 10)
	if usage.CacheCreation5mInputTokens > 0 {
		buf = append(buf, `,"cache_creation_5m_input_tokens":`...)
		buf = strconv.AppendInt(buf, int64(usage.CacheCreation5mInputTokens), 10)
	}
	if usage.CacheCreation1hInputTokens > 0 {
		buf = append(buf, `,"cache_creation_1h_input_tokens":`...)
		buf = strconv.AppendInt(buf, int64(usage.CacheCreation1hInputTokens), 10)
	}
	buf = append(buf, `,"usage_evidence":{`...)
	buf = appendUsageFieldEvidenceJSON(buf, "input", e.Input)
	buf = append(buf, ',')
	buf = appendUsageFieldEvidenceJSON(buf, "output", e.Output)
	buf = append(buf, ',')
	buf = appendUsageFieldEvidenceJSON(buf, "cacheRead", e.CacheRead)
	buf = append(buf, ',')
	buf = appendUsageFieldEvidenceJSON(buf, "cacheCreation", e.CacheCreation)
	buf = append(buf, '}')
	if hasEstimatedUsageEvidence(e) {
		buf = append(buf, `,"estimated":true`...)
	}
	buf = append(buf, '}')
	return string(buf)
}

func (h *ChatHandler) logUsage(ctx context.Context, info *UsageLogInfo, usage *translator.OpenAIUsage, latencyMs int64, requestBody []byte, metrics *streamMetrics) {
	if usage == nil {
		usage = &translator.OpenAIUsage{}
	}
	omit := logOmissionFromContext(ctx)

	var ttftMs int64
	var respContent string
	if metrics != nil {
		ttftMs = metrics.TTFT
		respContent = metrics.ResponseBuf.String()
		if len(respContent) > constants.MaxResponseContentLen {
			respContent = truncateDetailText(respContent, constants.MaxResponseContentLen, "...[truncated]")
		}
		metrics.OutputTokens = usage.CompletionTokens
	}
	// Media lanes (moderation, STT/TTS, image, embeddings, web tools) are not
	// prompt-cache candidates, so cache counters always stay zero/unknown.
	// PromptTokens and CompletionTokens extracted from upstream JSON usage (or
	// estimated from text/audio content by the media handler) are preserved so
	// media token in/out tracking works without polluting LLM prompt-cache stats.
	isMediaUsage := info != nil && isNonLLMUsageEndpoint(info.Endpoint)
	var evidence usageEvidence
	if isMediaUsage {
		usage.CachedTokens = 0
		usage.CacheCreationInputTokens = 0
		usage.CacheCreation5mInputTokens = 0
		usage.CacheCreation1hInputTokens = 0
		flags := mediaUsageEvidenceFromContext(ctx)
		evidence = usageEvidence{
			Input:         usageFieldEvidence{Source: usageUnknown},
			Output:        usageFieldEvidence{Source: usageUnknown},
			CacheRead:     usageFieldEvidence{Source: usageUnknown},
			CacheCreation: usageFieldEvidence{Source: usageUnknown},
		}
		if usage.PromptTokens > 0 {
			if flags.inputReported {
				evidence.Input = usageFieldEvidence{Source: usageReported}
			} else {
				evidence.Input = usageFieldEvidence{Source: usageEstimated, Method: "media_estimate"}
			}
		}
		if usage.CompletionTokens > 0 {
			if flags.outputReported {
				evidence.Output = usageFieldEvidence{Source: usageReported}
			} else {
				evidence.Output = usageFieldEvidence{Source: usageEstimated, Method: "media_estimate"}
			}
		}
	} else {
		// The repair runs before the evidence is derived, and the counter it fills
		// is tagged by hand rather than left to the derivation: a filled input
		// arrives as a positive count, which the derivation would otherwise read as
		// reported (#1758).
		repairedInput := repairTrailingInput(usage, requestBody)
		evidence = deriveUsageEvidence(usage, requestBody, respContent)
		if repairedInput {
			evidence.Input = usageFieldEvidence{Source: usageEstimated, Method: "body_estimate"}
		}
	}

	// A total computed from a repaired input is derived, not reported: the
	// provider never stated it, and a caller reading the row must be able to
	// tell. The evidence carries that beside the number.
	totalTokens := usage.PromptTokens + usage.CompletionTokens
	cachedTokens := usage.GetCachedTokens()
	cacheCreationTokens := usage.CacheCreationInputTokens

	// prompt_tokens is cache-inclusive, so the cached and cache-creation counts
	// are handed over too: the formula takes them out of the input rate and
	// charges them at their own, cheaper rate. The provider matters because
	// gateways can price the same model differently.
	cost := pricing.EstimateCost(info.Provider, info.Model, pricing.TokenCounts{
		PromptTokens:          usage.PromptTokens,
		CompletionTokens:      usage.CompletionTokens,
		CachedTokens:          cachedTokens,
		CacheCreationTokens:   cacheCreationTokens,
		CacheCreation1hTokens: usage.CacheCreation1hInputTokens,
		ReasoningTokens:       usage.ReasoningTokens(),
	})
	if isMediaUsage && usage.Cost > 0 {
		cost = usage.Cost
	}
	metaJSON := buildUsageMetaJSON(info.Provider, info.Model, info.ConnectionID, info.ComboName)

	// Built only when an Info line will actually be emitted: at LOG_LEVEL=error
	// — the level most deployments run at — the slice, the two metric calls and
	// the formatted compression summary were all discarded by shouldLog.
	if log.InfoEnabled() {
		usageKVs := []any{
			"provider", info.Provider, "model", info.Model,
			"prompt", usage.PromptTokens, "completion", usage.CompletionTokens, "cached", cachedTokens,
			"cache_creation", cacheCreationTokens, "cache_creation_5m", usage.CacheCreation5mInputTokens,
			"cache_creation_1h", usage.CacheCreation1hInputTokens,
			"ttft_ms", ttftMs, "latency_ms", latencyMs, "cost", cost,
		}
		if metrics != nil {
			usageKVs = append(usageKVs, "tok_per_sec", metrics.TokPerSec(), "max_gap_ms", metrics.MaxGapMs)
		}
		if info.SavedTokens > 0 {
			usageKVs = append(usageKVs, "compressed", fmt.Sprintf("%d->%d (%d%% saved)", info.OriginalInputTokens, info.OriginalInputTokens-info.SavedTokens, info.SavedPercent))
		}
		log.Info("usage", "logged", append(usageKVs, info.ConnIdentityKV()...)...)
	}

	// Reconcile the limiter's TPM reservation against what the turn actually
	// cost. Without this the bucket is charged an estimate forever: a key whose
	// prompts are consistently under-estimated spends past the limit that
	// exists to bound exactly that.
	//
	// The reservation was taken before dispatch, from a body the gateway may
	// since have rewritten, so the real total is the only honest number to
	// settle against.
	middleware.SettleTokenUsageFromContext(ctx, totalTokens)

	// reasoning_tokens belongs here for the same reason as the cache figures:
	// the stored row is what the dashboard bills and charts from, so omitting
	// it makes every reasoning turn look cheaper than it was.
	tokensJSON := buildUsageTokensJSON(usage, totalTokens, cachedTokens, cacheCreationTokens, latencyMs, ttftMs, evidence)
	// The caller is recorded beside the upstream credential (#365). A per-key
	// token budget is measured from what THAT client spent, and
	// usageHistory.apiKey holds the provider credential — which attributed every
	// request to a backend account and left the budget reading zero forever.
	clientKey := ""
	if caller := middleware.AuthenticatedApiKeyFromContext(ctx); caller != nil {
		clientKey = maskAPIKey(caller.Key)
	}
	// Per-request spam capture (#2661): the capture middleware stamped the
	// real client IP on the request; the row rides the bundle's transaction,
	// so the ledger and the ranking always agree.
	bundleSpam := spamCaptureFromContext(ctx, clientKey, "success", http.StatusOK)
	// The three persistence units below leave the response goroutine: the row,
	// the detail payload and the daily aggregate are booked by the usage
	// writer in the order they are enqueued here. Everything the client or the
	// limiter can observe (metrics, TPM settlement, the recent-requests ring)
	// stays synchronous.
	repo := h.Repo
	usageProvider, usageModel := info.Provider, info.Model
	usageConnID, usageAPIKey, usageEndpoint := info.ConnectionID, info.APIKey, info.Endpoint
	usagePrompt, usageCompletion := usage.PromptTokens, usage.CompletionTokens
	usageTotal := totalTokens
	// The request's rows go into one bundle and one transaction. The detail row
	// is filled in below when detail logging is on; without it the bundle is a
	// history row alone, which is what a logs-off deployment writes anyway.
	// A pointer, not a value: the detail row below is filled in after this
	// enqueue, and the job must see it. Both writes stay in the same job, so the
	// bundle is fully built before the worker runs it.
	bundle := &db.UsageBundleWrite{
		Provider: usageProvider, Model: usageModel, ConnectionID: usageConnID,
		APIKey: maskAPIKey(usageAPIKey), Endpoint: usageEndpoint,
		PromptTokens: usagePrompt, CompletionTkns: usageCompletion,
		Cost: cost, Status: "success", TotalTokens: usageTotal,
		Meta: metaJSON, TokensJSON: tokensJSON, ClientKey: clientKey,
		// #2716: the tags the budget gate measured this request under, so the
		// next one reads its spend from the rows its own turns wrote.
		Tags: tagLedgerAttribution(ctx),
		// #2712: the client's per-run cost tag, stored verbatim on the row
		// so GET /api/usage/by-run returns this call under its run.
		SessionTag: handlerutil.GetRunTag(ctx),
		// #2661: the capture row built above, written inside the same tx.
		Spam: bundleSpam,
	}
	// The agent-session aggregate (#2710): the session identity rides the ctx
	// the chat handlers built, and the counters upsert inside the bundle's
	// transaction, so they always move with the usage row.
	bundle.Session = &db.AgentSessionUpsert{
		ClientKey:       clientKey,
		ClientSessionID: handlerutil.GetSessionID(ctx),
		Provider:        info.Provider,
		Model:           info.Model,
		ConnectionID:    info.ConnectionID,
		Cost:            cost,
		Success:         true,
		Tokens: db.AgentSessionTokens{
			Input:         int64(usage.PromptTokens),
			Output:        int64(usage.CompletionTokens),
			CacheRead:     int64(cachedTokens),
			CacheCreation: int64(cacheCreationTokens),
			Reasoning:     int64(usage.ReasoningTokens()),
		},
	}

	// Prometheus mirrors the row that was just inserted: a request is counted
	// once, labelled with the provider/model the usage row names, and never
	// with the caller's API key.
	observ.RecordUsage(
		info.Provider, info.Model, info.Endpoint, http.StatusOK,
		time.Duration(latencyMs)*time.Millisecond,
		usage.PromptTokens, usage.CompletionTokens,
		cost*1_000_000, ttftMs,
	)

	// Session budget attribution (#2721): the served turn's settled cost
	// lands on the session's process-local counter — the measured number the
	// gate read — while the hold released at turn end kept the in-flight
	// window honest. A turn the pricing table cannot price contributes
	// nothing, the same zero the ledger row records.
	if caller := middleware.AuthenticatedApiKeyFromContext(ctx); caller != nil && caller.MaxBudgetPerSession > 0 {
		if sessionID := handlerutil.GetSessionID(ctx); sessionID != "" {
			budget.ChargeSession(caller.Key, sessionID, int64(math.Round(cost*1_000_000)))
		}
	}

	// Request-completion webhook (issue #2665): aggregates only, fired
	// fire-and-forget. The caller key travels in its masked form and the
	// emitter's masker may replace it with "[masked]" unless the operator
	// opted out. The settings row is this request's own holder, so the gate
	// costs no read of its own.
	if s := h.settingsForRequest(ctx); s != nil && s.WebhookEnabled && s.WebhookEvents.Usage {
		callerID := ""
		if caller := middleware.AuthenticatedApiKeyFromContext(ctx); caller != nil {
			callerID = caller.ID
		}
		webhook.Notify("usage", map[string]any{
			"event":            "usage",
			"name":             "request_completed",
			"provider":         info.Provider,
			"model":            info.Model,
			"endpoint":         info.Endpoint,
			"apiKeyId":         callerID,
			"apiKey":           clientKey,
			"promptTokens":     usage.PromptTokens,
			"completionTokens": usage.CompletionTokens,
			"totalTokens":      totalTokens,
			"costMicros":       cost * 1_000_000,
			"latencyMs":        latencyMs,
			"status":           "success",
		})
	}

	now := time.Now().UTC()
	// The crypto/rand suffix keeps concurrent turns to one model (the normal
	// agent-loop pattern) off the same id: UnixMilli+model collided, and the
	// requestDetails insert is ON CONFLICT(id) DO NOTHING, so the loser's row
	// was silently dropped (#2826).
	reqID := fmt.Sprintf("%d-%s-%s", now.UnixMilli(), info.Model, reqIDNonce())

	if h.Repo != nil && (info.SavedTokens > 0 || info.OriginalInputTokens > 0) {
		mode := resolveCompressionMode(h.TokenSaver)
		skipReason := ""
		if info.SavedTokens == 0 {
			skipReason = "no_savings"
		}
		compressionRec := db.CompressionAnalyticsRecord{
			Timestamp:              now.Format(time.RFC3339),
			Provider:               info.Provider,
			Model:                  info.Model,
			Mode:                   mode,
			OriginalTokens:         info.OriginalInputTokens,
			CompressedTokens:       info.OriginalInputTokens - info.SavedTokens,
			TokensSaved:            info.SavedTokens,
			DurationMs:             int(latencyMs),
			RequestID:              reqID,
			ActualPromptTokens:     usage.PromptTokens,
			ActualCompletionTokens: usage.CompletionTokens,
			ActualTotalTokens:      totalTokens,
			ActualCacheReadTokens:  cachedTokens,
			ActualCacheWriteTokens: cacheCreationTokens,
			SkipReason:             skipReason,
			RTKCategoryCounts:      info.RTKCategoryCounts,
		}
		compressionRepo := h.Repo
		enqueueUsageWrite(func() {
			_ = compressionRepo.InsertCompressionAnalytics(context.Background(), compressionRec)
		})
	}
	logDetail := h.shouldLogRequestDetail(ctx, false) && h.keepSampledTrace(ctx, latencyMs)
	mayHaveTools := bytes.Contains(requestBody, []byte(`"tool_calls"`)) ||
		bytes.Contains(requestBody, []byte(`"tool_use"`)) ||
		bytes.Contains(requestBody, []byte(`"tool_result"`))

	var findings []detection.LoopFinding
	var loopWarning string
	var parsedReq *translator.OpenAIRequest
	if mayHaveTools {
		var openaiReq translator.OpenAIRequest
		_ = json.Unmarshal(requestBody, &openaiReq)
		parsedReq = &openaiReq
		tools := detection.ExtractToolCallsFromOpenAIMessages(openaiReq.Messages)
		findings = detection.DetectLoops(tools, "")
		if len(findings) > 0 {
			loopWarning = findings[0].Message
		}
	}

	var detailRow *requestDetailRow
	var rawReqBodyForDetail []byte
	var attemptRec *FallbackAttemptRecorder
	var routeDecisionInfo *UsageLogInfo
	if logDetail {
		// The five base keys are always stored, zero included; the rest stay zero
		// unless the upstream or the compressor reported them, which the omitzero
		// tags turn into absence — the same shape the map's conditional inserts gave.
		tokensMap := requestDetailTokens{
			PromptTokens:          usage.PromptTokens,
			CompletionTokens:      usage.CompletionTokens,
			CachedTokens:          cachedTokens,
			CacheCreationInTokens: cacheCreationTokens,
			ReasoningTokens:       usage.ReasoningTokens(),
		}
		tokensMap.CacheCreation5mIn = usage.CacheCreation5mInputTokens
		tokensMap.CacheCreation1hIn = usage.CacheCreation1hInputTokens
		if info.SavedTokens > 0 {
			tokensMap.OriginalInputTokens = info.OriginalInputTokens
			tokensMap.CompressedInputTokens = info.OriginalInputTokens - info.SavedTokens
			tokensMap.SavedTokens = info.SavedTokens
			tokensMap.SavedPercent = info.SavedPercent
		}

		startedAtUsage := info.StartedAt
		if startedAtUsage.IsZero() {
			startedAtUsage = now.Add(-time.Duration(latencyMs) * time.Millisecond)
		}

		row := &requestDetailRow{
			ID:             reqID,
			Provider:       info.Provider,
			Model:          info.Model,
			RequestedModel: info.RequestedModel,
			ConnectionID:   info.ConnectionID,
			ConnName:       info.ConnName,
			ConnEmail:      info.ConnEmail,
			Account:        info.AccountLabel(),
			APIKey:         maskAPIKey(info.APIKey),
			Combo:          info.ComboName,
			Protocol:       info.Protocol,
			CacheSource:    info.CacheSource,
			Status:         "success",
			Timestamp:      now.Format("2006-01-02T15:04:05.000Z"),
			StartedAt:      startedAtUsage.Format("2006-01-02T15:04:05.000Z"),
			EndedAt:        now.Format("2006-01-02T15:04:05.000Z"),
			Latency:        requestDetailLatency{Ttft: ttftMs, Total: latencyMs},
			Tokens:         tokensMap,
			Cost:           cost,
			Response:       requestDetailResponse{Content: respContent},
		}
		if omit.omitRequest {
			row.Request.Messages = []loggedMessage{{Content: omitMarker}}
		} else if parsedReq != nil {
			row.Request.Messages = extractMessagesForLogging(parsedReq.Messages)
		} else {
			rawReqBodyForDetail = requestBody
		}
		if omit.omitResponse {
			row.Response.Content = omitMarker
		}
		if len(findings) > 0 {
			row.Anomalies = findings
		}
		if rec := FallbackAttemptRecorderFrom(ctx); rec != nil {
			attemptRec = rec
			infoCopy := *info
			routeDecisionInfo = &infoCopy
		}
		detailRow = row
	}

	// Marshal, collapse oversized data URLs, and apply secret/PII redaction
	// inside the batched usage worker so the client HTTP response finishes
	// without waiting on detail-row encoding and SQLite commits are amortized
	// across up to 512 bundles + 1 daily upsert per transaction.
	omitResp := omit.omitResponse
	dailyDelta := &dailyUsageDelta{
		provider:         info.Provider,
		model:            info.Model,
		combo:            info.ComboName,
		endpoint:         info.Endpoint,
		connectionID:     info.ConnectionID,
		apiKey:           info.APIKey,
		promptTokens:     usage.PromptTokens,
		completionTokens: usage.CompletionTokens,
		cachedTokens:     cachedTokens,
		cost:             cost,
	}
	enqueueUsageBundle(usageBundleTask{
		repo:    repo,
		handler: h,
		daily:   dailyDelta,
		build: func() (db.UsageBundleWrite, bool) {
			if repo == nil {
				return db.UsageBundleWrite{}, false
			}
			b := *bundle
			if detailRow != nil {
				if attemptRec != nil {
					if attempts := attemptRec.Snapshot(); len(attempts) > 0 {
						detailRow.Attempts = attempts
					}
					if decision := attemptRec.RouteDecision(routeDecisionInfo, "success", http.StatusOK, latencyMs); len(decision) > 0 {
						detailRow.Decision = decision
					}
				}
				if rawReqBodyForDetail != nil {
					var openaiReq translator.OpenAIRequest
					_ = json.Unmarshal(rawReqBodyForDetail, &openaiReq)
					detailRow.Request.Messages = extractMessagesForLogging(openaiReq.Messages)
				}
				if !omitResp {
					if s, ok := detailRow.Response.Content.(string); ok {
						detailRow.Response.Content = collapseOversizedDataURLForLog(s)
					}
				}
				reqData, preSealed, err := encodeAndRedactDetailRow(repo, detailRow)
				if err != nil {
					log.Error("usage", "marshal request detail failed", "error", err)
					return db.UsageBundleWrite{}, false
				}
				b.DetailID, b.DetailData, b.DetailPreSealed = reqID, reqData, preSealed
			}
			return b, true
		},
	})

	usagetracker.GetTracker().PushRecent(usagetracker.RecentRequest{
		Timestamp:        now.Format(time.RFC3339),
		Model:            info.Model,
		Provider:         info.Provider,
		Endpoint:         info.Endpoint,
		RequestedModel:   info.RequestedModel,
		ComboName:        info.ComboName,
		LatencyMs:        latencyMs,
		TtftMs:           ttftMs,
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		CachedTokens:     cachedTokens,
		Status:           "ok",
		LoopWarning:      loopWarning,
		RequestID:        reqID,
	}, h.Repo)
}
