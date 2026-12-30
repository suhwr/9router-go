package executor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"9router/proxy/internal/providers"
	"9router/proxy/internal/proxy"
)

const (
	requestyCatalogTTL         = 2 * time.Hour
	requestyCatalogFetchTimout = 10 * time.Second
	requestySessionTTL         = 30 * time.Minute
	requestySessionMaxEntries  = 4096
	requestyMaxSmartAttempts   = 3
	requestyEWMAAlpha          = 0.25

	// Per-variant failure cooldown. A Requesty 429 is typically per upstream
	// model/variant, so a long window only delays the recovery the smart router
	// is trying to pick up; keep it short and bounded.
	requestyCooldownBase        = 5 * time.Second
	requestyCooldownMax         = 60 * time.Second
	requestyTelemetryMaxEntries = 8192
	requestyTelemetryTTL        = 6 * time.Hour
)

// requestyCatalogStore caches Requesty's /v1/models catalog in memory with
// stale-while-revalidate so live chat requests never block on periodic refresh.
type requestyCatalogStore struct {
	mu         sync.RWMutex
	catalog    *providers.RequestyCatalog
	fetchedAt  time.Time
	refreshing bool
	modelsURL  string
}

var defaultRequestyCatalog = &requestyCatalogStore{
	modelsURL: providers.ModelsListURL("requesty"),
}

// SeedRequestyCatalog seeds the in-memory Requesty catalog from an already
// fetched /v1/models payload (e.g. from the dashboard Import from /models flow
// or unit tests).
func SeedRequestyCatalog(cat *providers.RequestyCatalog) {
	if cat == nil {
		return
	}
	defaultRequestyCatalog.mu.Lock()
	defaultRequestyCatalog.catalog = cat
	defaultRequestyCatalog.fetchedAt = time.Now()
	defaultRequestyCatalog.mu.Unlock()
}

func (s *requestyCatalogStore) get(ctx context.Context, client *http.Client, apiKey string) *providers.RequestyCatalog {
	now := time.Now()
	s.mu.RLock()
	cat := s.catalog
	fresh := cat != nil && now.Sub(s.fetchedAt) < requestyCatalogTTL
	refreshing := s.refreshing
	modelsURL := s.modelsURL
	s.mu.RUnlock()

	if fresh {
		return cat
	}
	if modelsURL == "" {
		return cat
	}

	// Stale-while-revalidate: if we already have a catalog, serve it right away
	// and refresh asynchronously in the background.
	if cat != nil {
		if !refreshing {
			s.mu.Lock()
			if !s.refreshing {
				s.refreshing = true
				go func() {
					defer func() {
						s.mu.Lock()
						s.refreshing = false
						s.mu.Unlock()
					}()
					bgCtx, cancel := context.WithTimeout(context.Background(), requestyCatalogFetchTimout)
					defer cancel()
					if updated, err := fetchRequestyCatalog(bgCtx, client, apiKey, modelsURL); err == nil && updated != nil {
						s.mu.Lock()
						s.catalog = updated
						s.fetchedAt = time.Now()
						s.mu.Unlock()
					}
				}()
			}
			s.mu.Unlock()
		}
		return cat
	}

	// Cold start: fetch synchronously with a bounded timeout.
	fetchCtx, cancel := context.WithTimeout(ctx, requestyCatalogFetchTimout)
	defer cancel()
	fetched, err := fetchRequestyCatalog(fetchCtx, client, apiKey, modelsURL)
	if err != nil || fetched == nil {
		return nil
	}
	s.mu.Lock()
	s.catalog = fetched
	s.fetchedAt = time.Now()
	s.mu.Unlock()
	return fetched
}

func fetchRequestyCatalog(ctx context.Context, client *http.Client, apiKey, modelsURL string) (*providers.RequestyCatalog, error) {
	if client == nil {
		client = &http.Client{Timeout: requestyCatalogFetchTimout}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("requesty /v1/models status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return providers.ParseRequestyCatalog(raw)
}

// requestyTelemetryStore records live per-variant TTFT, failure cooldowns, and
// observed prompt-cache hit rates.
type requestyTelemetryStore struct {
	mu    sync.RWMutex
	stats map[string]providers.RequestyRuntimeStats
}

var defaultRequestyTelemetry = &requestyTelemetryStore{
	stats: make(map[string]providers.RequestyRuntimeStats),
}

// requestyTelemetryKey scopes runtime statistics to one connection so two
// Requesty API keys do not share each other's per-variant failures or cache
// observations.
func requestyTelemetryKey(connectionID, variantID string) string {
	if connectionID == "" {
		return variantID
	}
	return connectionID + "\x00" + variantID
}

func (t *requestyTelemetryStore) snapshot(variantID string) providers.RequestyRuntimeStats {
	return t.snapshotFor("", variantID)
}

func (t *requestyTelemetryStore) snapshotFor(connectionID, variantID string) providers.RequestyRuntimeStats {
	t.mu.RLock()
	st := t.stats[requestyTelemetryKey(connectionID, variantID)]
	t.mu.RUnlock()
	return st
}

func (t *requestyTelemetryStore) recordSuccess(variantID string, ttftMs int64, promptTokens, cachedTokens int) {
	t.recordSuccessFor("", variantID, ttftMs, promptTokens, cachedTokens, time.Now())
}

func (t *requestyTelemetryStore) recordSuccessFor(connectionID, variantID string, ttftMs int64, promptTokens, cachedTokens int, now time.Time) {
	if variantID == "" {
		return
	}
	key := requestyTelemetryKey(connectionID, variantID)
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.stats[key]
	st.ConsecutiveFailures = 0
	st.CooldownUntil = time.Time{}
	st.LastSeen = now
	if ttftMs > 0 {
		if st.Samples == 0 || st.EWMAFirstTokenMs <= 0 {
			st.EWMAFirstTokenMs = float64(ttftMs)
		} else {
			st.EWMAFirstTokenMs = requestyEWMAAlpha*float64(ttftMs) + (1-requestyEWMAAlpha)*st.EWMAFirstTokenMs
		}
	}
	st.Samples++
	if promptTokens > 0 {
		rate := float64(cachedTokens) / float64(promptTokens)
		if rate > 1 {
			rate = 1
		}
		if !st.CacheObserved {
			st.CacheHitRate = rate
			st.CacheObserved = true
		} else {
			st.CacheHitRate = requestyEWMAAlpha*rate + (1-requestyEWMAAlpha)*st.CacheHitRate
		}
	}
	t.stats[key] = st
	t.pruneLocked(now)
}

func (t *requestyTelemetryStore) recordFailure(variantID string, statusCode int, isNetworkErr bool, now time.Time) {
	t.recordFailureFor("", variantID, statusCode, isNetworkErr, now, 0)
}

func (t *requestyTelemetryStore) recordFailureFor(connectionID, variantID string, statusCode int, isNetworkErr bool, now time.Time, maxCooldown time.Duration) {
	if variantID == "" {
		return
	}
	if !isRequestyCooldownStatus(statusCode, isNetworkErr) {
		return
	}
	key := requestyTelemetryKey(connectionID, variantID)
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.stats[key]
	st.ConsecutiveFailures++
	shift := st.ConsecutiveFailures - 1
	if shift > 4 {
		shift = 4
	}
	cooldown := requestyCooldownBase << shift // 5s, 10s, 20s, 40s, 60s
	if cooldown > requestyCooldownMax {
		cooldown = requestyCooldownMax
	}
	if maxCooldown > 0 && cooldown > maxCooldown {
		cooldown = maxCooldown
	}
	st.CooldownUntil = now.Add(cooldown)
	st.LastSeen = now
	t.stats[key] = st
	t.pruneLocked(now)
}

// pruneLocked bounds the telemetry map. It is O(1) below the cap so the hot
// path pays nothing, and only scans for expired/oldest entries once the cap is
// reached. Caller holds t.mu.
func (t *requestyTelemetryStore) pruneLocked(now time.Time) {
	if len(t.stats) < requestyTelemetryMaxEntries {
		return
	}
	for key, st := range t.stats {
		if !st.LastSeen.IsZero() && now.Sub(st.LastSeen) > requestyTelemetryTTL {
			delete(t.stats, key)
		}
	}
	if len(t.stats) < requestyTelemetryMaxEntries {
		return
	}
	var oldestKey string
	var oldest time.Time
	for key, st := range t.stats {
		if oldestKey == "" || st.LastSeen.Before(oldest) {
			oldestKey, oldest = key, st.LastSeen
		}
	}
	if oldestKey != "" {
		delete(t.stats, oldestKey)
	}
}

func isRequestyCooldownStatus(status int, isNetworkErr bool) bool {
	if isNetworkErr {
		return true
	}
	switch status {
	case http.StatusTooManyRequests,
		http.StatusNotFound,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return status >= 500
	}
}

// requestyAffinityStore pins a (sessionID, canonicalModel) pair to the last
// healthy Requesty hosting variant so multi-turn chats keep hitting Prompt Cache.
type requestyAffinityEntry struct {
	variantID string
	expiresAt time.Time
}

type requestyAffinityStore struct {
	mu      sync.RWMutex
	entries map[string]requestyAffinityEntry
}

var defaultRequestyAffinity = &requestyAffinityStore{
	entries: make(map[string]requestyAffinityEntry),
}

func requestyAffinityKey(sessionID, canonical string) string {
	// Hash arbitrary caller-supplied X-Session-Id values so oversized headers
	// cannot pin large strings in the affinity map.
	sum := sha256.Sum256([]byte(sessionID))
	return hex.EncodeToString(sum[:16]) + "|" + strings.ToLower(strings.TrimSpace(canonical))
}

func (a *requestyAffinityStore) get(sessionID, canonical string, now time.Time) string {
	if sessionID == "" || canonical == "" {
		return ""
	}
	key := requestyAffinityKey(sessionID, canonical)
	a.mu.RLock()
	e, ok := a.entries[key]
	a.mu.RUnlock()
	if !ok || now.After(e.expiresAt) {
		return ""
	}
	return e.variantID
}

func (a *requestyAffinityStore) set(sessionID, canonical, variantID string, now time.Time) {
	if sessionID == "" || canonical == "" || variantID == "" {
		return
	}
	key := requestyAffinityKey(sessionID, canonical)
	a.mu.Lock()
	if len(a.entries) >= requestySessionMaxEntries {
		for k, v := range a.entries {
			if now.After(v.expiresAt) {
				delete(a.entries, k)
			}
		}
		if len(a.entries) >= requestySessionMaxEntries {
			// Evict one arbitrary entry to stay bounded.
			for k := range a.entries {
				delete(a.entries, k)
				break
			}
		}
	}
	a.entries[key] = requestyAffinityEntry{
		variantID: variantID,
		expiresAt: now.Add(requestySessionTTL),
	}
	a.mu.Unlock()
}

// responseCommitTracker wraps http.ResponseWriter so we know whether any status
// or body bytes have already been flushed to the client. Retrying to another
// Requesty variant is only safe while committed == false.
type responseCommitTracker struct {
	http.ResponseWriter
	committed bool
}

func (r *responseCommitTracker) WriteHeader(code int) {
	r.committed = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *responseCommitTracker) Write(b []byte) (int, error) {
	r.committed = true
	return r.ResponseWriter.Write(b)
}

func (r *responseCommitTracker) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *responseCommitTracker) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// ForwardRequesty is the smart Requesty executor:
//   - Explicit host-prefixed IDs (e.g. "anthropic/claude-sonnet-5-5",
//     "deepinfra/deepseek-v4.1-flash-1017", "policy/my-policy") pass straight
//     through to ForwardOpenAI while still recording live telemetry.
//   - Bare canonical IDs (e.g. "deepseek-v4.1-flash-1017", "claude-sonnet-5-5")
//     are resolved dynamically using Requesty's live /v1/models pricing &
//     capability catalog, multi-factor cache-aware scoring, sticky session
//     affinity, latency hysteresis, and budget-capped auto-failover.
func ForwardRequesty(w http.ResponseWriter, req *Request) error {
	return forwardRequestyWithStores(w, req, defaultRequestyCatalog, defaultRequestyTelemetry, defaultRequestyAffinity, ForwardOpenAI)
}

func forwardRequestyWithStores(
	w http.ResponseWriter,
	req *Request,
	catalogStore *requestyCatalogStore,
	telemetry *requestyTelemetryStore,
	affinity *requestyAffinityStore,
	forward Executor,
) error {
	model := extractModelFromBody(req.Body)
	if model == "" {
		model = strings.TrimSpace(req.ModelName)
	}

	// Explicit Mode: contains "/" (hosting/model or policy/slug) -> pass through
	// directly while recording live telemetry for that variant.
	if model == "" || strings.Contains(model, "/") {
		return executeRequestyVariant(w, req, model, "", telemetry, affinity, forward)
	}

	// Smart Mode: bare canonical model name.
	cat := catalogStore.get(req.Ctx, req.Client, req.APIKey)
	if cat == nil {
		// Cold catalog fetch failed: fall back transparently to ForwardOpenAI.
		return forward(w, req)
	}
	variants := cat.LookupCanonical(model)
	if len(variants) == 0 {
		// Unknown bare slug (e.g. Requesty custom alias/policy): pass through.
		return forward(w, req)
	}

	now := time.Now()
	reqs := extractRequestyRequirements(req.Body)
	statsFn := func(variantID string) providers.RequestyRuntimeStats {
		return telemetry.snapshotFor(req.ConnectionID, variantID)
	}
	ranked := providers.RankRequestyCandidates(variants, reqs, statsFn, now)
	if len(ranked) == 0 {
		return forward(w, req)
	}

	attempts := buildRequestyAttemptList(ranked, req.SessionID, model, req.ConnectionID, telemetry, affinity, now)
	if len(attempts) == 0 {
		// All budget-safe variants are in cooldown; probe the cheapest one once
		// rather than silently jumping to an over-budget 3-4x host.
		for _, c := range ranked {
			if c.WithinPriceBudget {
				attempts = append(attempts, c)
				break
			}
		}
		if len(attempts) == 0 {
			attempts = append(attempts, ranked[0])
		}
	}

	var lastErr error
	for idx, cand := range attempts {
		attemptReq := *req
		attemptReq.ModelName = cand.Entry.ID
		attemptReq.Body = rewriteModelInBody(req.Body, cand.Entry.ID)
		attemptStart := time.Now()
		attemptReq.StartTime = attemptStart
		var localTTFT int64
		attemptReq.TTFT = &localTTFT

		tracker := &responseCommitTracker{ResponseWriter: w}
		err := executeRequestyVariant(tracker, &attemptReq, cand.Entry.ID, model, telemetry, affinity, forward)
		if err == nil {
			// Propagate TTFT back to caller's metric pointer.
			if req.TTFT != nil && *req.TTFT == 0 && localTTFT > 0 {
				*req.TTFT = localTTFT
			}
			return nil
		}

		lastErr = err
		if tracker.committed || idx == len(attempts)-1 || !isRetryableRequestyError(err) {
			return err
		}
		log.Printf("[requesty-smart] failover model=%s from=%s to=%s err=%v",
			model, cand.Entry.ID, attempts[idx+1].Entry.ID, err)
	}
	return lastErr
}

func executeRequestyVariant(
	w http.ResponseWriter,
	req *Request,
	variantID string,
	canonicalModel string,
	telemetry *requestyTelemetryStore,
	affinity *requestyAffinityStore,
	forward Executor,
) error {
	start := time.Now()
	var usageBuf bytes.Buffer
	origBuf := req.ResponseBuf
	if variantID != "" {
		if origBuf != nil {
			req.ResponseBuf = io.MultiWriter(origBuf, &cappedWriter{w: &usageBuf, limit: 64 << 10})
		} else {
			req.ResponseBuf = &cappedWriter{w: &usageBuf, limit: 64 << 10}
		}
	}

	err := forward(w, req)
	req.ResponseBuf = origBuf

	if variantID == "" {
		return err
	}
	if err != nil {
		statusCode, isNet := classifyRequestyError(err)
		telemetry.recordFailureFor(req.ConnectionID, variantID, statusCode, isNet, time.Now(), req.RateLimitMaxCooldown)
		return err
	}

	var ttftMs int64
	if req.TTFT != nil && *req.TTFT > 0 {
		ttftMs = *req.TTFT
	} else {
		ttftMs = time.Since(start).Milliseconds()
	}
	promptTok, cachedTok := parseUsageCacheTokens(usageBuf.Bytes())
	telemetry.recordSuccessFor(req.ConnectionID, variantID, ttftMs, promptTok, cachedTok, time.Now())
	if canonicalModel != "" && req.SessionID != "" {
		affinity.set(req.SessionID, canonicalModel, variantID, time.Now())
	}
	return nil
}

// buildRequestyAttemptList chooses up to requestyMaxSmartAttempts healthy,
// budget-safe candidates, keeping sticky session affinity at index 0 unless
// that pinned host is in cooldown or severely latency-degraded.
func buildRequestyAttemptList(
	ranked []providers.RankedRequestyCandidate,
	sessionID string,
	canonical string,
	connectionID string,
	telemetry *requestyTelemetryStore,
	affinity *requestyAffinityStore,
	now time.Time,
) []providers.RankedRequestyCandidate {
	out := make([]providers.RankedRequestyCandidate, 0, requestyMaxSmartAttempts)
	seen := make(map[string]struct{}, requestyMaxSmartAttempts)

	if pinned := affinity.get(sessionID, canonical, now); pinned != "" {
		for _, c := range ranked {
			if c.Entry.ID == pinned && !c.InCooldown && c.WithinPriceBudget {
				if !telemetry.snapshotFor(connectionID, pinned).IsSeverelyDegraded() {
					out = append(out, c)
					seen[pinned] = struct{}{}
				}
				break
			}
		}
	}

	for _, c := range ranked {
		if len(out) >= requestyMaxSmartAttempts {
			break
		}
		if c.InCooldown || !c.WithinPriceBudget {
			continue
		}
		if _, dup := seen[c.Entry.ID]; dup {
			continue
		}
		out = append(out, c)
		seen[c.Entry.ID] = struct{}{}
	}
	return out
}

func classifyRequestyError(err error) (statusCode int, isNetworkErr bool) {
	var ue *proxy.UpstreamError
	if errors.As(err, &ue) {
		return ue.StatusCode, false
	}
	if errors.Is(err, context.Canceled) {
		return 0, false
	}
	return 0, true
}

func isRetryableRequestyError(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	status, isNet := classifyRequestyError(err)
	return isRequestyCooldownStatus(status, isNet)
}

func extractModelFromBody(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var head struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &head); err != nil {
		return ""
	}
	return strings.TrimSpace(head.Model)
}

func rewriteModelInBody(body []byte, newModel string) []byte {
	if len(body) == 0 || newModel == "" {
		return body
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return body
	}
	encoded, err := json.Marshal(newModel)
	if err != nil {
		return body
	}
	obj["model"] = encoded
	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return out
}

// extractRequestyRequirements inspects the outgoing OpenAI chat body to
// determine which model capabilities and prompt token tier are required.
func extractRequestyRequirements(body []byte) providers.RequestyRequestRequirements {
	reqs := providers.RequestyRequestRequirements{
		EstimatedPromptTokens: len(body) / 4,
	}
	if len(body) == 0 {
		return reqs
	}
	var payload struct {
		Tools           []json.RawMessage `json:"tools"`
		Functions       []json.RawMessage `json:"functions"`
		Reasoning       json.RawMessage   `json:"reasoning"`
		ReasoningEffort string            `json:"reasoning_effort"`
		Thinking        json.RawMessage   `json:"thinking"`
		ResponseFormat  *struct {
			Type string `json:"type"`
		} `json:"response_format"`
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return reqs
	}
	reqs.NeedsTools = len(payload.Tools) > 0 || len(payload.Functions) > 0
	if payload.ResponseFormat != nil {
		switch strings.ToLower(strings.TrimSpace(payload.ResponseFormat.Type)) {
		case "json_schema":
			reqs.NeedsJSONSchema = true
		case "json_object":
			reqs.NeedsJSONObject = true
		}
	}
	if strings.TrimSpace(payload.ReasoningEffort) != "" && strings.ToLower(strings.TrimSpace(payload.ReasoningEffort)) != "none" {
		reqs.NeedsReasoning = true
	} else if len(payload.Reasoning) > 0 && string(payload.Reasoning) != "null" {
		reqs.NeedsReasoning = true
	} else if len(payload.Thinking) > 0 && string(payload.Thinking) != "null" {
		reqs.NeedsReasoning = true
	}
	for _, msg := range payload.Messages {
		if len(msg.Content) > 0 && msg.Content[0] == '[' {
			if bytes.Contains(msg.Content, []byte(`"image_url"`)) ||
				bytes.Contains(msg.Content, []byte(`"input_image"`)) ||
				bytes.Contains(msg.Content, []byte(`"type":"image"`)) ||
				bytes.Contains(msg.Content, []byte(`"type": "image"`)) {
				reqs.NeedsVision = true
				break
			}
		}
	}
	return reqs
}

// cappedWriter keeps a bounded tail/prefix buffer for extracting usage tokens
// from streaming or non-streaming responses without unbounded memory growth.
type cappedWriter struct {
	w     *bytes.Buffer
	limit int
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	// Keep the tail when over limit because OpenAI SSE usage arrives in the
	// final chunk!
	if c.w.Len()+len(p) > c.limit {
		if len(p) >= c.limit {
			c.w.Reset()
			_, _ = c.w.Write(p[len(p)-c.limit:])
			return len(p), nil
		}
		excess := c.w.Len() + len(p) - c.limit
		b := c.w.Bytes()
		c.w.Reset()
		_, _ = c.w.Write(b[excess:])
	}
	_, _ = c.w.Write(p)
	return len(p), nil
}

// parseUsageCacheTokens scans a captured JSON or SSE tail for prompt_tokens and
// cached_tokens (OpenAI prompt_tokens_details.cached_tokens or Anthropic
// cache_read_input_tokens).
func parseUsageCacheTokens(buf []byte) (promptTokens, cachedTokens int) {
	if len(buf) == 0 || !bytes.Contains(buf, []byte(`"usage"`)) {
		return 0, 0
	}
	// Scan lines in reverse (SSE puts usage on one of the last data: lines).
	lines := bytes.Split(buf, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		line = bytes.TrimPrefix(line, []byte("data:"))
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var chunk struct {
			Usage *struct {
				PromptTokens         int `json:"prompt_tokens"`
				InputTokens          int `json:"input_tokens"`
				CacheReadInputTokens int `json:"cache_read_input_tokens"`
				PromptTokensDetails  *struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(line, &chunk); err == nil && chunk.Usage != nil {
			p := chunk.Usage.PromptTokens
			if p == 0 {
				p = chunk.Usage.InputTokens
			}
			c := chunk.Usage.CacheReadInputTokens
			if chunk.Usage.PromptTokensDetails != nil && chunk.Usage.PromptTokensDetails.CachedTokens > c {
				c = chunk.Usage.PromptTokensDetails.CachedTokens
			}
			if p > 0 {
				return p, c
			}
		}
	}
	return 0, 0
}
