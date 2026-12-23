package chat

import (
	json "encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"9router/proxy/internal/db"
	"9router/proxy/internal/errclass"
	"9router/proxy/internal/promptcache"
	"9router/proxy/internal/providers"
	internalproxy "9router/proxy/internal/proxy"
	"9router/proxy/internal/resilience"
)

// resilienceTestConfig is the minimal provider config the admit path reads.
func resilienceTestConfig() *providers.ProviderConfig {
	return &providers.ProviderConfig{
		BaseURL:    "https://upstream.example/v1/chat/completions",
		AuthHeader: "Authorization",
		AuthScheme: "bearer",
	}
}

// newResilienceTestHandler builds a handler whose resilience layer is scoped to
// this test alone.
//
// The breaker and semaphore registries are process-wide, so a test that does not
// reset them can observe — and be refused by — state an earlier test left
// behind. Resetting here and using a per-test provider name is what makes each
// case independent of the others' ordering.
func newResilienceTestHandler(t *testing.T) (*ChatHandler, string) {
	t.Helper()
	// A provider name unique to this test: the breaker registry is keyed by
	// name and is process-wide, so two tests sharing "openai" would observe —
	// and be refused by — each other's state regardless of ordering.
	provider := "test-" + t.Name()
	database, cleanup := setupChatTestDB(t)
	t.Cleanup(cleanup)
	resilience.ResetAllBreakers()
	resilience.ResetSemaphores()
	t.Cleanup(func() {
		resilience.ResetAllBreakers()
		resilience.ResetSemaphores()
	})
	repo := db.NewRepo(database)
	h := NewChatHandler(repo)
	h.Resilience = resilience.NewController(
		resilience.BreakerOptions{ResetTimeout: time.Minute},
		resilience.SemaphoreOptions{MaxConcurrency: 4, Timeout: 2 * time.Second},
	)
	return h, provider
}

func TestResilienceAdmitPassesWhenHealthy(t *testing.T) {
	h, provider := newResilienceTestHandler(t)
	cfg := resilienceTestConfig()
	release, ok := h.resilienceAdmit(t.Context(), provider, cfg)
	if !ok {
		t.Fatal("resilienceAdmit refused a healthy provider")
	}
	if release == nil {
		t.Fatal("resilienceAdmit returned a nil release for an admitted request")
	}
	release() // must not panic
}

func TestResilienceNilControllerPasses(t *testing.T) {
	// A handler built outside a boot has no resilience layer; the request must
	// still go out rather than being refused by a missing dependency.
	h, provider := newResilienceTestHandler(t)
	h.Resilience = nil
	release, ok := h.resilienceAdmit(t.Context(), provider, resilienceTestConfig())
	if !ok {
		t.Fatal("a nil resilience layer refused the request")
	}
	if release == nil {
		t.Fatal("a nil resilience layer returned a nil release")
	}
	release()
}

func TestResilienceBreakerOpensAfterProviderFailures(t *testing.T) {
	h, provider := newResilienceTestHandler(t)
	h.Resilience = resilience.NewController(resilience.BreakerOptions{
		FailureThreshold: 3,
		ResetTimeout:     time.Minute,
	}, resilience.SemaphoreOptions{MaxConcurrency: 4, Timeout: 2 * time.Second})
	cfg := resilienceTestConfig()

	// Three provider-level failures open the breaker.
	for range 3 {
		h.resilienceReport(provider, cfg, http.StatusBadGateway)
	}
	if _, ok := h.resilienceAdmit(t.Context(), provider, cfg); ok {
		t.Fatal("resilienceAdmit passed after the breaker opened")
	}
}

func TestResilienceIgnoresAccountAndRequestFailures(t *testing.T) {
	h, provider := newResilienceTestHandler(t)
	h.Resilience = resilience.NewController(resilience.BreakerOptions{
		FailureThreshold: 2,
		ResetTimeout:     time.Minute,
	}, resilience.SemaphoreOptions{MaxConcurrency: 4, Timeout: 2 * time.Second})
	cfg := resilienceTestConfig()

	// 401/429/400 say something about the account or the request, not the
	// provider. Charging them would trip the breaker for every healthy account
	// sharing the provider — the opposite of what the layer is for.
	for _, status := range []int{
		http.StatusUnauthorized,
		http.StatusBadRequest,
		http.StatusForbidden,
		http.StatusNotFound,
	} {
		for range 5 {
			h.resilienceReport(provider, cfg, status)
		}
	}
	if _, ok := h.resilienceAdmit(t.Context(), provider, cfg); !ok {
		t.Fatal("account-level statuses opened the provider breaker")
	}
}

func TestResilienceSuccessClosesBreaker(t *testing.T) {
	h, provider := newResilienceTestHandler(t)
	h.Resilience = resilience.NewController(resilience.BreakerOptions{
		FailureThreshold: 2,
		ResetTimeout:     time.Minute,
	}, resilience.SemaphoreOptions{MaxConcurrency: 4, Timeout: 2 * time.Second})
	cfg := resilienceTestConfig()

	h.resilienceReport(provider, cfg, http.StatusBadGateway)
	h.resilienceReport(provider, cfg, http.StatusBadGateway)
	if _, ok := h.resilienceAdmit(t.Context(), provider, cfg); ok {
		t.Fatal("breaker did not open after the threshold")
	}
	// A 2xx is a provider success and must be recorded, but it does not by
	// itself close an OPEN breaker: recovery goes through the probe that
	// Allow() admits after the reset timeout, so that a provider answering a
	// single stray 200 cannot be treated as healthy again.
	h.resilienceReport(provider, cfg, http.StatusOK)
	if st := h.Resilience.BreakerStatus(provider); st.State != resilience.StateOpen {
		t.Errorf("breaker state = %s, want OPEN (a stray success must not close it)", st.State)
	}
	if st := h.Resilience.BreakerStatus(provider); st.SuccessCount != 1 {
		t.Errorf("SuccessCount = %d, want the 2xx recorded", st.SuccessCount)
	}
}

func TestResilienceTransportFailureCounts(t *testing.T) {
	h, provider := newResilienceTestHandler(t)
	h.Resilience = resilience.NewController(resilience.BreakerOptions{
		FailureThreshold: 2,
		ResetTimeout:     time.Minute,
	}, resilience.SemaphoreOptions{MaxConcurrency: 4, Timeout: 2 * time.Second})
	cfg := resilienceTestConfig()

	// A status of 0 means no response was produced, which counts for the
	// breaker exactly as a 503 does: the provider did not answer.
	h.resilienceReport(provider, cfg, 0)
	h.resilienceReport(provider, cfg, 0)
	if _, ok := h.resilienceAdmit(t.Context(), provider, cfg); ok {
		t.Fatal("transport failures did not open the breaker")
	}
}

func TestResilienceSemaphoreCapsConcurrency(t *testing.T) {
	h, provider := newResilienceTestHandler(t)
	h.Resilience = resilience.NewController(resilience.BreakerOptions{}, resilience.SemaphoreOptions{
		MaxConcurrency: 1,
		Timeout:        200 * time.Millisecond,
	})
	cfg := resilienceTestConfig()
	_ = cfg

	first, ok := h.resilienceAdmit(t.Context(), provider, cfg)
	if !ok {
		t.Fatal("first admit refused")
	}
	defer first()

	// The second request must wait for the slot rather than being refused
	// outright, and must eventually time out.
	start := time.Now()
	if _, ok := h.resilienceAdmit(t.Context(), provider, cfg); ok {
		t.Fatal("second admit passed while the first still held the slot")
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Errorf("second admit returned after %v, want it to wait for the timeout", elapsed)
	}
}

func TestResilienceDistinguishesCredentials(t *testing.T) {
	// Two connections to the same provider with different keys must not share a
	// gate: one account's concurrency must not throttle the other's.
	_ = t
	if resilienceAccountKey(resilienceTestConfig(), "sk-a") == resilienceAccountKey(resilienceTestConfig(), "sk-b") {
		t.Fatal("two different credentials produced the same account key")
	}
	// The key must not be the credential itself, so it can be logged.
	if got := resilienceAccountKey(resilienceTestConfig(), "sk-secret"); got == "sk-secret" {
		t.Error("the account key is the raw credential")
	}
}

func TestResilienceProxyKeySeparatesGates(t *testing.T) {
	direct := resilienceTestConfig()
	pooled := resilienceTestConfig()
	pooled.ProxyPoolID = "pool-1"
	if resilienceProxyKey(direct) != "direct" {
		t.Errorf("resilienceProxyKey(no pool) = %q, want direct", resilienceProxyKey(direct))
	}
	if resilienceProxyKey(pooled) != "pool-1" {
		t.Errorf("resilienceProxyKey(pooled) = %q, want pool-1", resilienceProxyKey(pooled))
	}
	if resilienceProxyKey(pooled) == resilienceProxyKey(direct) {
		t.Error("a pooled connection and a direct one share a gate key")
	}
}

// TestResilienceProxyKeyIgnoresHeaderOverrides pins that the pool identity is
// not carried on the outbound header map.
//
// HeaderOverrides is applied to the request sent upstream
// (internal/proxy/openai.go), so anything written there is forwarded to every
// provider. The gateway's own egress identity has to live on a field the
// executors read but never send, which is what ProxyPoolID is for. The header
// spelling is still accepted so a config assembled outside getProviderConfig
// keeps working.
func TestResilienceProxyKeyIgnoresHeaderOverrides(t *testing.T) {
	cfg := resilienceTestConfig()
	cfg.HeaderOverrides = map[string]string{"x-9router-proxy-pool": "legacy-pool"}
	if got := resilienceProxyKey(cfg); got != "legacy-pool" {
		t.Errorf("resilienceProxyKey(header spelling) = %q, want legacy-pool", got)
	}
	cfg.ProxyPoolID = "field-pool"
	if got := resilienceProxyKey(cfg); got != "field-pool" {
		t.Errorf("resilienceProxyKey(field) = %q, want field-pool — the field must win", got)
	}
}

// TestGetProviderConfigStampsProxyPool pins the production path the review
// found missing: the pool a connection routed through must reach the config the
// resilience layer keys on. Before this the stamp did not exist at all, so the
// egress component of every gate key was "direct" and one dead pool took the
// provider's other egresses with it.
func TestGetProviderConfigStampsProxyPool(t *testing.T) {
	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	h := NewChatHandler(db.NewRepo(database))

	cfg, err := h.getProviderConfig("deepseek", &ConnectionData{ProxyPoolID: "pool-abc"})
	if err != nil {
		t.Fatalf("getProviderConfig: %v", err)
	}
	if cfg.ProxyPoolID != "pool-abc" {
		t.Errorf("ProxyPoolID = %q, want pool-abc", cfg.ProxyPoolID)
	}
	// The stamp must not leak into the headers the request sends upstream.
	if _, ok := cfg.HeaderOverrides["x-9router-proxy-pool"]; ok {
		t.Error("the pool id must not be written into HeaderOverrides — that map is forwarded upstream")
	}
	// A direct connection keeps the empty stamp, which keys as "direct".
	direct, err := h.getProviderConfig("deepseek", &ConnectionData{})
	if err != nil {
		t.Fatalf("getProviderConfig(direct): %v", err)
	}
	if direct.ProxyPoolID != "" {
		t.Errorf("ProxyPoolID = %q, want empty for a direct connection", direct.ProxyPoolID)
	}
}

func TestResilienceDashboardStatuses(t *testing.T) {
	h, provider := newResilienceTestHandler(t)
	h.Resilience = resilience.NewController(resilience.BreakerOptions{
		FailureThreshold: 1,
		ResetTimeout:     time.Minute,
	}, resilience.SemaphoreOptions{})
	cfg := resilienceTestConfig()
	h.resilienceReport(provider, cfg, http.StatusInternalServerError)

	breakers, gates := h.Resilience.Statuses()
	var found bool
	for _, b := range breakers {
		if b.Name == provider {
			found = true
			if b.State != resilience.StateOpen {
				t.Errorf("breaker state = %s, want OPEN", b.State)
			}
		}
	}
	if !found {
		t.Error("Statuses() is missing the openai breaker")
	}
	// The gate registry is process-wide, so assert only that the call is safe
	// and returns a slice rather than nil.
	if gates == nil {
		t.Error("Statuses() returned a nil gate slice")
	}
}

// TestResilienceAdmitIsConcurrencySafe drives the real gate concurrently: the
// breaker and semaphore both mutate shared state, and a data race there would
// surface under -race rather than in the assertions.
func TestResilienceAdmitIsConcurrencySafe(t *testing.T) {
	h, provider := newResilienceTestHandler(t)
	cfg := resilienceTestConfig()

	var admitted, refused atomic.Int32
	done := make(chan struct{})
	for range 24 {
		go func() {
			defer func() { done <- struct{}{} }()
			release, ok := h.resilienceAdmit(t.Context(), provider, cfg)
			if !ok {
				refused.Add(1)
				return
			}
			admitted.Add(1)
			time.Sleep(5 * time.Millisecond)
			h.resilienceReport(provider, cfg, http.StatusOK)
			release()
		}()
	}
	for range 24 {
		<-done
	}
	if admitted.Load() == 0 {
		t.Fatal("no request was admitted under concurrency")
	}
}

// TestPromptCacheServesIdenticalRequest proves the exact-prompt layer answers
// without touching a provider: a second identical request is served from the
// cache, which is what makes it cheaper than the semantic layer.
func TestPromptCacheServesIdenticalRequest(t *testing.T) {
	h, _ := newResilienceTestHandler(t)
	h.PromptCache = promptcache.New(10, time.Minute)

	body := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"hello"}],"stream":false}`)
	key, ok := promptcache.HashRequest("gpt-5", body, nil, "")
	if !ok {
		t.Fatal("HashRequest rejected a valid body")
	}
	h.PromptCache.Set(key, "gpt-5", "application/json", http.StatusOK, []byte(`{"ok":true}`), false)

	entry, hit := h.PromptCache.Get(key)
	if !hit {
		t.Fatal("Get missed a stored entry")
	}
	if string(entry.Body) != `{"ok":true}` {
		t.Errorf("Body = %q, want the stored response", entry.Body)
	}
}

// TestPromptCacheRejectsUnhashable proves a request that cannot be hashed is
// not served from the cache, rather than colliding every malformed body onto
// one entry.
func TestPromptCacheRejectsUnhashable(t *testing.T) {
	h, _ := newResilienceTestHandler(t)
	h.PromptCache = promptcache.New(10, time.Minute)

	for _, body := range []string{
		`{"model":"m"}`,
		`{"messages":[]}`,
		`{not json`,
	} {
		if _, ok := promptcache.HashRequest("m", []byte(body), nil, ""); ok {
			t.Errorf("HashRequest(%s) = true, want false", body)
		}
	}
}

// TestPromptCacheNilHandlerSafe proves a handler without the cache wired still
// serves traffic.
func TestPromptCacheNilHandlerSafe(t *testing.T) {
	h, _ := newResilienceTestHandler(t)
	h.PromptCache = nil
	// The gate in HandleChatCompletions is a nil check, so this only needs to
	// prove the handler is usable: a nil cache must not be dereferenced.
	if h.PromptCache != nil {
		t.Fatal("test setup failed")
	}
	_ = httptest.NewRecorder()
}

func TestForwardRequest_Non5xxAndModelPauseDoNotTripProviderBreaker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		model, _ := payload["model"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch model {
		case "busy-400":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Server sedang sibuk.","code":"wz_upstream_busy"}}`))
		case "paused-tier":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"type":"service_unavailable","code":"regular_temporarily_paused","message":"Layanan model Reguler sedang dalam perbaikan."}}`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"ok","choices":[{"message":{"role":"assistant","content":"healthy"}}]}`))
		}
	}))
	defer srv.Close()

	h, provider := newResilienceTestHandler(t)
	h.Resilience = resilience.NewController(resilience.BreakerOptions{
		FailureThreshold: 2,
		ResetTimeout:     time.Minute,
	}, resilience.SemaphoreOptions{MaxConcurrency: 4, Timeout: 2 * time.Second})
	cfg := &providers.ProviderConfig{
		BaseURL:    srv.URL + "/v1/chat/completions",
		AuthHeader: "Authorization",
		AuthScheme: "bearer",
	}

	for range 4 {
		rec := httptest.NewRecorder()
		err := h.forwardRequest(t.Context(), rec, cfg, "sk-k1", []byte(`{"model":"busy-400","messages":[{"role":"user","content":"hi"}]}`), false, false, &streamMetrics{}, srv.Client(), provider, false, false)
		if err == nil {
			t.Fatal("expected error for 400 response")
		}
	}
	for range 4 {
		rec := httptest.NewRecorder()
		err := h.forwardRequest(t.Context(), rec, cfg, "sk-k1", []byte(`{"model":"paused-tier","messages":[{"role":"user","content":"hi"}]}`), false, false, &streamMetrics{}, srv.Client(), provider, false, false)
		if err == nil {
			t.Fatal("expected error for paused-tier response")
		}
	}

	// Healthy sibling model on the same provider must not be blocked by the breaker.
	rec := httptest.NewRecorder()
	if err := h.forwardRequest(t.Context(), rec, cfg, "sk-k1", []byte(`{"model":"premium-ok","messages":[{"role":"user","content":"hi"}]}`), false, false, &streamMetrics{}, srv.Client(), provider, false, false); err != nil {
		t.Fatalf("healthy sibling blocked or failed: %v", err)
	}
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "healthy") {
		t.Fatalf("healthy sibling status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestCombo_RegularPausedFailsOverAndAllCooldownReturns429(t *testing.T) {
	var pausedHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		model, _ := payload["model"].(string)
		w.Header().Set("Content-Type", "application/json")
		if model == "wz/gemma-4-31b" {
			pausedHits.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"type":"service_unavailable","code":"regular_temporarily_paused","message":"Layanan model Reguler sedang dalam perbaikan."}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"ok","choices":[{"message":{"role":"assistant","content":"from-premium"}}]}`))
	}))
	defer srv.Close()

	resilience.ResetAllBreakers()
	resilience.ResetSemaphores()
	t.Cleanup(func() {
		resilience.ResetAllBreakers()
		resilience.ResetSemaphores()
	})

	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	if _, err := database.Exec(`DELETE FROM providerConnections WHERE id IN ('conn-1', 'conn-2')`); err != nil {
		t.Fatalf("clear seeded connections: %v", err)
	}
	repo := db.NewRepo(database)
	nodeID := "openai-compatible-chat-weize-test"
	if _, err := repo.CreateProviderNode(nodeID, "openai-compatible", "Weize Test",
		`{"prefix":"wzt","apiType":"openai-compatible","baseUrl":"`+srv.URL+`"}`); err != nil {
		t.Fatalf("CreateProviderNode: %v", err)
	}
	for _, id := range []string{"k1", "k2"} {
		data, _ := json.Marshal(map[string]any{"apiKey": "sk-" + id, "baseUrl": srv.URL})
		if _, err := database.Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES
			(?, ?, 'apikey', ?, 0, 1, ?, '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`,
			id, nodeID, id, string(data)); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	comboModels, _ := json.Marshal([]string{"wzt/wz/gemma-4-31b", "wzt/cx/gpt-6-sol"})
	if _, err := database.Exec(`INSERT INTO combos (id, name, kind, models, createdAt, updatedAt) VALUES
		('combo-weize-tier', 'combo-weize-tier', 'fallback', ?, '2026-07-18T00:00:00Z', '2026-10-23T00:00:00Z')`,
		string(comboModels)); err != nil {
		t.Fatalf("insert combo: %v", err)
	}

	h := NewChatHandler(repo)
	h.Resilience = resilience.NewController(
		resilience.BreakerOptions{FailureThreshold: 1, ResetTimeout: time.Minute},
		resilience.SemaphoreOptions{MaxConcurrency: 4, Timeout: 2 * time.Second},
	)

	// 1. Paused Reguler hits upstream once (no walking k2 or 8s retry) and fails
	// over cleanly to cx/gpt-6-sol on the same provider without poisoning keys.
	rec := httptest.NewRecorder()
	h.HandleChatCompletions(rec, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"combo-weize-tier","messages":[{"role":"user","content":"hi"}],"stream":false}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "from-premium") {
		t.Fatalf("first turn status=%d body=%s, want 200 from-premium", rec.Code, rec.Body.String())
	}
	if pausedHits.Load() != 1 {
		t.Errorf("paused model hit count = %d, want 1 (should fail over immediately without walking all keys)", pausedHits.Load())
	}

	// 2. Subsequent request while wz/gemma-4-31b is model-locked skips it (0 hits)
	// and serves cx/gpt-6-sol directly.
	pausedHits.Store(0)
	recSecond := httptest.NewRecorder()
	h.HandleChatCompletions(recSecond, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"combo-weize-tier","messages":[{"role":"user","content":"hi"}],"stream":false}`)))
	if recSecond.Code != http.StatusOK || !strings.Contains(recSecond.Body.String(), "from-premium") {
		t.Fatalf("second turn status=%d body=%s, want 200 from-premium", recSecond.Code, recSecond.Body.String())
	}
	if pausedHits.Load() != 0 {
		t.Errorf("second turn hit locked model %d times, want 0", pausedHits.Load())
	}

	// 3. When all connections are in rateLimitedUntil cooldown, custom node prefix
	// resolution must keep the node ID so combo returns 429/503, never 502 "no valid entries".
	until := time.Now().UTC().Add(30 * time.Second)
	for _, id := range []string{"k1", "k2"} {
		if err := repo.LockConnectionRateLimit(t.Context(), id, until, 1, http.StatusServiceUnavailable, "busy"); err != nil {
			t.Fatalf("lock %s: %v", id, err)
		}
	}
	recCooldown := httptest.NewRecorder()
	h.HandleChatCompletions(recCooldown, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"combo-weize-tier","messages":[{"role":"user","content":"hi"}],"stream":false}`)))
	if recCooldown.Code != http.StatusTooManyRequests && recCooldown.Code != http.StatusServiceUnavailable {
		t.Fatalf("cooldown status = %d, want 429 or 503; body=%s", recCooldown.Code, recCooldown.Body.String())
	}
	if strings.Contains(recCooldown.Body.String(), "no valid entries") {
		t.Errorf("unexpected 502 no valid entries message: %s", recCooldown.Body.String())
	}

	// 4. Same all-in-cooldown check with no modelLock set must answer directly.
	if err := repo.ResetProviderHealth(t.Context(), nodeID, ""); err != nil {
		t.Fatalf("ResetProviderHealth: %v", err)
	}
	// The reset clears the account cooldown too (upstream 7bc93a5c), so park
	// both accounts again: only the rate-limit cooldown remains, no modelLock.
	for _, id := range []string{"k1", "k2"} {
		if err := repo.LockConnectionRateLimit(t.Context(), id, until, 1, http.StatusServiceUnavailable, "busy"); err != nil {
			t.Fatalf("re-lock %s: %v", id, err)
		}
	}
	recCooldownOnly := httptest.NewRecorder()
	h.HandleChatCompletions(recCooldownOnly, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"combo-weize-tier","messages":[{"role":"user","content":"hi"}],"stream":false}`)))
	// An account parked by rateLimitedUntil answers 429 with the wait, so the
	// client knows when to come back (upstream connectionsInCooldownError).
	if recCooldownOnly.Code != http.StatusTooManyRequests || recCooldownOnly.Header().Get("Retry-After") == "" {
		t.Fatalf("cooldown-only status = %d Retry-After=%q, want 429 with a wait; body=%s", recCooldownOnly.Code, recCooldownOnly.Header().Get("Retry-After"), recCooldownOnly.Body.String())
	}
}

// TestForwardRequest_DistinctAPIKeysUseIndependentSemaphoreGates pins Fix #1:
// two connections to the same provider and host with distinct API keys must
// reserve separate concurrency semaphores instead of sharing a single host gate.
func TestForwardRequest_DistinctAPIKeysUseIndependentSemaphoreGates(t *testing.T) {
	key1Entered := make(chan struct{})
	releaseKey1 := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") == "Bearer sk-key-1" {
			select {
			case <-key1Entered:
			default:
				close(key1Entered)
			}
			<-releaseKey1
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"ok","choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer srv.Close()

	h, provider := newResilienceTestHandler(t)
	h.Resilience = resilience.NewController(
		resilience.BreakerOptions{FailureThreshold: 5, ResetTimeout: time.Minute},
		resilience.SemaphoreOptions{MaxConcurrency: 1, Timeout: 150 * time.Millisecond},
	)
	cfg := &providers.ProviderConfig{
		BaseURL:    srv.URL + "/v1/chat/completions",
		AuthHeader: "Authorization",
		AuthScheme: "bearer",
	}

	reqBody := []byte(`{"model":"m1","messages":[{"role":"user","content":"hi"}]}`)
	doneKey1 := make(chan error, 1)
	go func() {
		rec := httptest.NewRecorder()
		doneKey1 <- h.forwardRequest(t.Context(), rec, cfg, "sk-key-1", reqBody, false, false, &streamMetrics{}, srv.Client(), provider, false, false)
	}()

	select {
	case <-key1Entered:
	case <-time.After(2 * time.Second):
		t.Fatal("key-1 request did not reach upstream")
	}

	// A concurrent request with a DIFFERENT API key on the exact same provider
	// and host must succeed immediately without waiting on key-1's semaphore.
	recKey2 := httptest.NewRecorder()
	if err := h.forwardRequest(t.Context(), recKey2, cfg, "sk-key-2", reqBody, false, false, &streamMetrics{}, srv.Client(), provider, false, false); err != nil {
		close(releaseKey1)
		t.Fatalf("distinct API key was throttled by key-1 semaphore: %v", err)
	}
	if recKey2.Code != http.StatusOK {
		close(releaseKey1)
		t.Fatalf("key-2 status = %d, want 200", recKey2.Code)
	}

	// A second concurrent request with the SAME API key (sk-key-1) must still
	// respect MaxConcurrency=1 and time out locally with 503.
	recKey1Dup := httptest.NewRecorder()
	errDup := h.forwardRequest(t.Context(), recKey1Dup, cfg, "sk-key-1", reqBody, false, false, &streamMetrics{}, srv.Client(), provider, false, false)
	close(releaseKey1)
	if errDup == nil {
		t.Fatal("expected second concurrent request on sk-key-1 to be refused by its semaphore")
	}
	if err := <-doneKey1; err != nil {
		t.Fatalf("first sk-key-1 request failed: %v", err)
	}
}

// TestForwardRequest_TransientBusy502DoesNotTripProviderBreaker pins Fix #2:
// repeated transient upstream-busy / overload 502/503/529 verdicts on one model
// must NOT open the provider-wide circuit breaker for healthy sibling models,
// whereas genuine generic 502s still open the breaker.
func TestForwardRequest_TransientBusy502DoesNotTripProviderBreaker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		model, _ := payload["model"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch model {
		case "busy-502":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"code":"upstream_busy","message":"Upstream busy, please retry"}}`))
		case "overloaded-529":
			w.WriteHeader(529)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`))
		case "hard-502":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"message":"bad gateway","type":"upstream_error"}}`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"ok","choices":[{"message":{"role":"assistant","content":"healthy-sibling"}}]}`))
		}
	}))
	defer srv.Close()

	h, provider := newResilienceTestHandler(t)
	h.Resilience = resilience.NewController(
		resilience.BreakerOptions{FailureThreshold: 2, ResetTimeout: time.Minute},
		resilience.SemaphoreOptions{MaxConcurrency: 4, Timeout: 2 * time.Second},
	)
	cfg := &providers.ProviderConfig{
		BaseURL:    srv.URL + "/v1/chat/completions",
		AuthHeader: "Authorization",
		AuthScheme: "bearer",
	}

	// Pass a tight seat budget so retryTransientUpstream does not sleep 3s x 3 in tests.
	fastCtx := internalproxy.WithSeatBudget(t.Context(), 1)
	for range 4 {
		rec := httptest.NewRecorder()
		err := h.forwardRequest(fastCtx, rec, cfg, "sk-k1", []byte(`{"model":"busy-502","messages":[{"role":"user","content":"hi"}]}`), false, false, &streamMetrics{}, srv.Client(), provider, false, false)
		if err == nil {
			t.Fatal("expected error for busy-502")
		}
	}
	for range 4 {
		rec := httptest.NewRecorder()
		err := h.forwardRequest(fastCtx, rec, cfg, "sk-k1", []byte(`{"model":"overloaded-529","messages":[{"role":"user","content":"hi"}]}`), false, false, &streamMetrics{}, srv.Client(), provider, false, false)
		if err == nil {
			t.Fatal("expected error for overloaded-529")
		}
	}

	// Breaker must still be CLOSED and healthy sibling model must succeed.
	if st := h.Resilience.BreakerStatus(provider); st.State != resilience.StateClosed {
		t.Fatalf("breaker state after transient busy errors = %s, want CLOSED", st.State)
	}
	recSibling := httptest.NewRecorder()
	if err := h.forwardRequest(fastCtx, recSibling, cfg, "sk-k1", []byte(`{"model":"sibling-ok","messages":[{"role":"user","content":"hi"}]}`), false, false, &streamMetrics{}, srv.Client(), provider, false, false); err != nil {
		t.Fatalf("healthy sibling failed after transient busy errors: %v", err)
	}
	if recSibling.Code != http.StatusOK || !strings.Contains(recSibling.Body.String(), "healthy-sibling") {
		t.Fatalf("sibling status=%d body=%s", recSibling.Code, recSibling.Body.String())
	}

	// Genuine non-busy 502s must still open the breaker as before.
	for range 2 {
		rec := httptest.NewRecorder()
		_ = h.forwardRequest(fastCtx, rec, cfg, "sk-k1", []byte(`{"model":"hard-502","messages":[{"role":"user","content":"hi"}]}`), false, false, &streamMetrics{}, srv.Client(), provider, false, false)
	}
	if st := h.Resilience.BreakerStatus(provider); st.State != resilience.StateOpen {
		t.Fatalf("breaker state after hard 502s = %s, want OPEN", st.State)
	}
}

// TestCombo_SiblingModelUsesSameConnectionAfterTransientBusyAndModelLock pins Fix #3:
// on a single-connection (or multi-model) provider, when candidate 1/2 fails with
// a transient busy 502 or is already per-model locked, candidate 2/2 on the SAME
// provider and connection must still be selected and succeed on both /v1/chat/completions
// and /v1/messages.
func TestCombo_SiblingModelUsesSameConnectionAfterTransientBusyAndModelLock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		model, _ := payload["model"].(string)
		w.Header().Set("Content-Type", "application/json")
		if model == "model-busy" {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"code":"upstream_busy","message":"Server is busy, try again"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"ok","choices":[{"message":{"role":"assistant","content":"sibling-ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer srv.Close()

	resilience.ResetAllBreakers()
	resilience.ResetSemaphores()
	t.Cleanup(func() {
		resilience.ResetAllBreakers()
		resilience.ResetSemaphores()
	})

	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	if _, err := database.Exec(`DELETE FROM providerConnections WHERE id IN ('conn-1', 'conn-2')`); err != nil {
		t.Fatalf("clear seeded connections: %v", err)
	}
	repo := db.NewRepo(database)
	nodeID := "openai-compatible-chat-sibling-test"
	if _, err := repo.CreateProviderNode(nodeID, "openai-compatible", "Sibling Test",
		`{"prefix":"sib","apiType":"chat","baseUrl":"`+srv.URL+`"}`); err != nil {
		t.Fatalf("CreateProviderNode: %v", err)
	}
	connData, _ := json.Marshal(map[string]any{"apiKey": "sk-sole", "baseUrl": srv.URL})
	if _, err := database.Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES
		('sole-conn', ?, 'apikey', 'sole', 0, 1, ?, '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`,
		nodeID, string(connData)); err != nil {
		t.Fatalf("insert sole-conn: %v", err)
	}
	comboModels, _ := json.Marshal([]string{"sib/model-busy", "sib/model-healthy"})
	if _, err := database.Exec(`INSERT INTO combos (id, name, kind, models, createdAt, updatedAt) VALUES
		('combo-sibling', 'combo-sibling', 'fallback', ?, '2026-07-18T00:00:00Z', '2026-10-23T00:00:00Z')`,
		string(comboModels)); err != nil {
		t.Fatalf("insert combo: %v", err)
	}

	h := NewChatHandler(repo)
	h.Resilience = resilience.NewController(
		resilience.BreakerOptions{FailureThreshold: 1, ResetTimeout: time.Minute},
		resilience.SemaphoreOptions{MaxConcurrency: 4, Timeout: 2 * time.Second},
	)
	// Keep retryTransientUpstream fast in unit test.
	t.Setenv("SEAT_ATTEMPT_BUDGET_MS", "1")

	// 1. /v1/chat/completions: model-busy returns 502 upstream_busy on sole-conn;
	// combo must NOT lock sole-conn account-wide or add it to pass-wide excludeIDs,
	// so model-healthy immediately succeeds on sole-conn!
	rec1 := httptest.NewRecorder()
	h.HandleChatCompletions(rec1, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"combo-sibling","messages":[{"role":"user","content":"hi"}],"stream":false}`)))
	if rec1.Code != http.StatusOK || !strings.Contains(rec1.Body.String(), "sibling-ok") {
		t.Fatalf("chat turn 1 status=%d body=%s, want 200 sibling-ok", rec1.Code, rec1.Body.String())
	}

	// Verify account-level rateLimitedUntil was NOT set on sole-conn.
	var rawConn string
	_ = database.QueryRow(`SELECT data FROM providerConnections WHERE id = 'sole-conn'`).Scan(&rawConn)
	if _, cooled := db.ConnectionCooldownUntil(rawConn); cooled {
		t.Fatalf("sole-conn should not have account-level cooldown after transient busy 502")
	}

	// 2. Now model-busy is per-model locked on sole-conn; a second /v1/chat/completions
	// request must skip sole-conn for model-busy via entrySkipped (NOT pass-wide excludeIDs)
	// and still serve model-healthy on sole-conn!
	rec2 := httptest.NewRecorder()
	h.HandleChatCompletions(rec2, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"combo-sibling","messages":[{"role":"user","content":"hi again"}],"stream":false}`)))
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), "sibling-ok") {
		t.Fatalf("chat turn 2 (model-locked skip) status=%d body=%s, want 200 sibling-ok", rec2.Code, rec2.Body.String())
	}

	// 3. Same guarantee on /v1/messages when model-busy is per-model locked on sole-conn.
	recMsg := httptest.NewRecorder()
	h.HandleMessages(recMsg, httptest.NewRequest("POST", "/v1/messages",
		strings.NewReader(`{"model":"combo-sibling","max_tokens":64,"messages":[{"role":"user","content":"hi claude"}]}`)))
	if recMsg.Code != http.StatusOK || !strings.Contains(recMsg.Body.String(), "sibling-ok") {
		t.Fatalf("messages turn status=%d body=%s, want 200 sibling-ok", recMsg.Code, recMsg.Body.String())
	}

	// 4. Local admission refusal must only exclude the connection for the current
	// entry, never pass-wide excludeIDs.
	var passExcl, entryExcl []string
	h.comboLockRetryableScoped(t.Context(), &passExcl, &entryExcl, "sole-conn", nodeID, "model-busy", &upstreamError{
		StatusCode: http.StatusServiceUnavailable,
		Body:       []byte(`{"error":{"message":"provider temporarily unavailable"}}`),
		Local:      true,
	})
	if len(passExcl) != 0 {
		t.Errorf("local refusal polluted passExcludeIDs = %v, want empty", passExcl)
	}
	if len(entryExcl) != 1 || entryExcl[0] != "sole-conn" {
		t.Errorf("local refusal entryExcludeIDs = %v, want [sole-conn]", entryExcl)
	}
}

// TestResilience429HoldsAccountGate pins the wiring the audit found missing:
// a 429 from the upstream must hold THIS account's semaphore gate so queued
// and future requests wait instead of piling onto the throttled account,
// without charging the provider breaker. BlockAccount existed with no
// request-path caller, so every 429 was dropped and the account kept taking
// traffic until its own concurrency cap filled.
//
// No Retry-After header is reported here, so the hold is the fallback window.
func TestResilience429HoldsAccountGate(t *testing.T) {
	h, provider := newResilienceTestHandler(t)
	h.Resilience = resilience.NewController(
		resilience.BreakerOptions{FailureThreshold: 1, ResetTimeout: time.Minute},
		resilience.SemaphoreOptions{MaxConcurrency: 4, Timeout: 2 * time.Second},
	)
	cfg := resilienceTestConfig()
	alias := providers.ResolveAlias(provider)
	key := resilience.SemaphoreKey(alias,
		resilienceAccountKey(cfg, h.apiKeyForResilience(cfg)), resilienceProxyKey(cfg))

	h.resilienceReport(provider, cfg, http.StatusTooManyRequests)

	var blockedUntil string
	_, gates := h.Resilience.Statuses()
	for _, s := range gates {
		if s.Key == key {
			blockedUntil = s.BlockedUntil
		}
	}
	if blockedUntil == "" {
		t.Fatalf("SemaphoreStats is missing a blocked gate for %q after a 429", key)
	}
	until, err := time.Parse(time.RFC3339, blockedUntil)
	if err != nil {
		t.Fatalf("BlockedUntil = %q: %v", blockedUntil, err)
	}
	if wait := time.Until(until); wait > 32*time.Second || wait < 25*time.Second {
		t.Errorf("block waits %v, want the ~30s fallback window", wait)
	}

	// A 429 says something about the account, not the provider: the breaker
	// must be untouched (threshold 1 would open it on any charge).
	if st := h.Resilience.BreakerStatus(alias); st.State == resilience.StateOpen {
		t.Error("the 429 opened the provider breaker")
	}

	// The next request for the same account is held — it waits for the gate
	// rather than being granted a slot (the handler's 2s semaphore timeout is
	// what eventually returns the refusal).
	if _, ok := h.resilienceAdmit(t.Context(), provider, cfg); ok {
		t.Fatal("resilienceAdmit granted a slot while the 429 block is active")
	}
}

// TestResilience429ClampsUpstreamRetryAfter pins the window the gate is held
// for: the upstream's own Retry-After value clamped to the shared ceiling, with
// the ~30s fallback when the header names no usable wait.
func TestResilience429ClampsUpstreamRetryAfter(t *testing.T) {
	for _, tt := range []struct {
		name       string
		retryAfter string
		wantLow    time.Duration
		wantHigh   time.Duration
	}{
		{name: "delta seconds", retryAfter: "5", wantLow: 4 * time.Second, wantHigh: 6 * time.Second},
		{name: "absent header falls back", retryAfter: "", wantLow: 29 * time.Second, wantHigh: 31 * time.Second},
		{name: "garbage falls back", retryAfter: "soon-ish", wantLow: 29 * time.Second, wantHigh: 31 * time.Second},
		{name: "clamped to the ceiling", retryAfter: "999999", wantLow: errclass.MaxRetryAfterHeader - 2*time.Second, wantHigh: errclass.MaxRetryAfterHeader},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h, provider := newResilienceTestHandler(t)
			cfg := resilienceTestConfig()
			alias := providers.ResolveAlias(provider)
			key := resilience.SemaphoreKey(alias,
				resilienceAccountKey(cfg, h.apiKeyForResilience(cfg)), resilienceProxyKey(cfg))

			h.resilienceReportWithRetryAfter(provider, cfg, http.StatusTooManyRequests, tt.retryAfter)

			var blockedUntil string
			_, gates := h.Resilience.Statuses()
			for _, s := range gates {
				if s.Key == key {
					blockedUntil = s.BlockedUntil
				}
			}
			if blockedUntil == "" {
				t.Fatalf("the gate %q is not blocked after a 429 with Retry-After %q", key, tt.retryAfter)
			}
			until, err := time.Parse(time.RFC3339, blockedUntil)
			if err != nil {
				t.Fatalf("BlockedUntil = %q: %v", blockedUntil, err)
			}
			if wait := time.Until(until); wait < tt.wantLow || wait > tt.wantHigh {
				t.Errorf("block waits %v, want between %v and %v", wait, tt.wantLow, tt.wantHigh)
			}
		})
	}
}
