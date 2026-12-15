package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"9router/proxy/internal/providers"
	"9router/proxy/internal/proxy"
)

func seedTestRequestyCatalog() *requestyCatalogStore {
	raw := []byte(`{
		"data": [
			{
				"id": "deepseek/deepseek-v4.1-flash-1017",
				"model_canonical_name": "deepseek-v4.1-flash-1017",
				"model_lab": "deepseek",
				"api": "chat",
				"input_price": 3e-7,
				"output_price": 1.2e-6,
				"cached_price": 6e-9,
				"caching_price": 1.2e-6,
				"supports_caching": true,
				"supports_tool_calling": true,
				"supports_vision": true,
				"context_window": 1000000
			},
			{
				"id": "deepinfra/deepseek-v4.1-flash-1017",
				"model_canonical_name": "deepseek-v4.1-flash-1017",
				"model_lab": "deepseek",
				"api": "chat",
				"input_price": 9.8e-8,
				"output_price": 2.94e-7,
				"cached_price": 2.94e-9,
				"supports_caching": true,
				"supports_tool_calling": true,
				"supports_vision": false,
				"context_window": 1000000
			},
			{
				"id": "relace/deepseek-v4.1-flash-1017",
				"model_canonical_name": "deepseek-v4.1-flash-1017",
				"model_lab": "deepseek",
				"api": "chat",
				"input_price": 7e-8,
				"output_price": 5e-7,
				"cached_price": 8e-9,
				"caching_price": 7e-8,
				"supports_caching": true,
				"supports_tool_calling": true,
				"supports_vision": true,
				"context_window": 1000000
			}
		]
	}`)
	cat, err := providers.ParseRequestyCatalog(raw)
	if err != nil {
		panic(err)
	}
	return &requestyCatalogStore{
		catalog:   cat,
		fetchedAt: time.Now(),
	}
}

func TestForwardRequesty_SmartResolutionAndExplicitPassthrough(t *testing.T) {
	catStore := seedTestRequestyCatalog()
	tel := &requestyTelemetryStore{stats: map[string]providers.RequestyRuntimeStats{}}
	aff := &requestyAffinityStore{entries: map[string]requestyAffinityEntry{}}

	var seenModels []string
	fakeForward := func(w http.ResponseWriter, req *Request) error {
		seenModels = append(seenModels, extractModelFromBody(req.Body))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"ok","usage":{"prompt_tokens":1000,"prompt_tokens_details":{"cached_tokens":800}}}`))
		if req.ResponseBuf != nil {
			_, _ = req.ResponseBuf.Write([]byte(`{"id":"ok","usage":{"prompt_tokens":1000,"prompt_tokens_details":{"cached_tokens":800}}}`))
		}
		return nil
	}

	// 1. Bare canonical model -> resolves to cheapest cache-aware host (deepinfra).
	rec := httptest.NewRecorder()
	req := &Request{
		Ctx:       context.Background(),
		Provider:  "requesty",
		SessionID: "sess-1",
		ModelName: "deepseek-v4.1-flash-1017",
		Body:      []byte(`{"model":"deepseek-v4.1-flash-1017","messages":[{"role":"user","content":"hi"}]}`),
	}
	if err := forwardRequestyWithStores(rec, req, catStore, tel, aff, fakeForward); err != nil {
		t.Fatalf("smart forward failed: %v", err)
	}
	if len(seenModels) != 1 || seenModels[0] != "deepinfra/deepseek-v4.1-flash-1017" {
		t.Fatalf("seenModels = %v, want [deepinfra/deepseek-v4.1-flash-1017]", seenModels)
	}
	if st := tel.snapshot("deepinfra/deepseek-v4.1-flash-1017"); st.Samples != 1 || !st.CacheObserved || st.CacheHitRate < 0.79 {
		t.Fatalf("unexpected telemetry after success: %+v", st)
	}

	// 2. Explicit host/model -> untouched passthrough.
	rec2 := httptest.NewRecorder()
	req2 := &Request{
		Ctx:       context.Background(),
		Provider:  "requesty",
		ModelName: "deepseek/deepseek-v4.1-flash-1017",
		Body:      []byte(`{"model":"deepseek/deepseek-v4.1-flash-1017","messages":[{"role":"user","content":"hi"}]}`),
	}
	if err := forwardRequestyWithStores(rec2, req2, catStore, tel, aff, fakeForward); err != nil {
		t.Fatalf("explicit forward failed: %v", err)
	}
	if seenModels[1] != "deepseek/deepseek-v4.1-flash-1017" {
		t.Fatalf("explicit model mutated to %q", seenModels[1])
	}
}

func TestForwardRequesty_VisionCapabilityRouting(t *testing.T) {
	catStore := seedTestRequestyCatalog()
	tel := &requestyTelemetryStore{stats: map[string]providers.RequestyRuntimeStats{}}
	aff := &requestyAffinityStore{entries: map[string]requestyAffinityEntry{}}

	var picked string
	fakeForward := func(w http.ResponseWriter, req *Request) error {
		picked = extractModelFromBody(req.Body)
		w.WriteHeader(http.StatusOK)
		return nil
	}

	// Request includes an image_url -> deepinfra lacks vision, so relace (cheapest vision host) must win!
	body := `{"model":"deepseek-v4.1-flash-1017","messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`
	rec := httptest.NewRecorder()
	req := &Request{
		Ctx:       context.Background(),
		Provider:  "requesty",
		ModelName: "deepseek-v4.1-flash-1017",
		Body:      []byte(body),
	}
	if err := forwardRequestyWithStores(rec, req, catStore, tel, aff, fakeForward); err != nil {
		t.Fatalf("vision forward failed: %v", err)
	}
	if picked != "relace/deepseek-v4.1-flash-1017" {
		t.Fatalf("vision picked = %q, want relace/deepseek-v4.1-flash-1017", picked)
	}
}

func TestForwardRequesty_BudgetCappedAutoFailover(t *testing.T) {
	catStore := seedTestRequestyCatalog()
	tel := &requestyTelemetryStore{stats: map[string]providers.RequestyRuntimeStats{}}
	aff := &requestyAffinityStore{entries: map[string]requestyAffinityEntry{}}

	var tried []string
	// deepinfra returns 429; relace (within 1.75x budget) succeeds.
	fakeForward := func(w http.ResponseWriter, req *Request) error {
		m := extractModelFromBody(req.Body)
		tried = append(tried, m)
		if m == "deepinfra/deepseek-v4.1-flash-1017" {
			return fmt.Errorf("ForwardOpenAI upstream: %w", &proxy.UpstreamError{StatusCode: http.StatusTooManyRequests, Body: []byte("rate limited")})
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"ok"}`))
		return nil
	}

	rec := httptest.NewRecorder()
	req := &Request{
		Ctx:       context.Background(),
		Provider:  "requesty",
		SessionID: "sess-failover",
		ModelName: "deepseek-v4.1-flash-1017",
		Body:      []byte(`{"model":"deepseek-v4.1-flash-1017","messages":[{"role":"user","content":"hi"}]}`),
	}
	if err := forwardRequestyWithStores(rec, req, catStore, tel, aff, fakeForward); err != nil {
		t.Fatalf("failover should have succeeded on relace, got err: %v", err)
	}
	if len(tried) != 2 || tried[0] != "deepinfra/deepseek-v4.1-flash-1017" || tried[1] != "relace/deepseek-v4.1-flash-1017" {
		t.Fatalf("tried = %v, want [deepinfra, relace]", tried)
	}
}

func TestForwardRequesty_RefusesOverBudgetFailover(t *testing.T) {
	catStore := seedTestRequestyCatalog()
	tel := &requestyTelemetryStore{stats: map[string]providers.RequestyRuntimeStats{}}
	aff := &requestyAffinityStore{entries: map[string]requestyAffinityEntry{}}

	var tried []string
	// Both budget-safe hosts (deepinfra + relace) return 429.
	// The 4x expensive deepseek/ host MUST NOT be tried automatically!
	fakeForward := func(w http.ResponseWriter, req *Request) error {
		m := extractModelFromBody(req.Body)
		tried = append(tried, m)
		return fmt.Errorf("ForwardOpenAI upstream: %w", &proxy.UpstreamError{StatusCode: http.StatusTooManyRequests, Body: []byte("rate limited")})
	}

	rec := httptest.NewRecorder()
	req := &Request{
		Ctx:       context.Background(),
		Provider:  "requesty",
		ModelName: "deepseek-v4.1-flash-1017",
		Body:      []byte(`{"model":"deepseek-v4.1-flash-1017","messages":[{"role":"user","content":"hi"}]}`),
	}
	err := forwardRequestyWithStores(rec, req, catStore, tel, aff, fakeForward)
	if err == nil {
		t.Fatal("expected error when all budget-safe variants fail")
	}
	for _, m := range tried {
		if m == "deepseek/deepseek-v4.1-flash-1017" {
			t.Fatalf("anti-boncos violated: tried expensive 4x variant %q! tried=%v", m, tried)
		}
	}
	if len(tried) != 2 {
		t.Fatalf("tried = %v, want exactly 2 budget-safe variants", tried)
	}
}

func TestForwardRequesty_StickySessionAffinity(t *testing.T) {
	catStore := seedTestRequestyCatalog()
	tel := &requestyTelemetryStore{stats: map[string]providers.RequestyRuntimeStats{}}
	aff := &requestyAffinityStore{entries: map[string]requestyAffinityEntry{}}

	// Pre-pin session to relace (which is healthy and within budget).
	aff.set("sess-sticky", "deepseek-v4.1-flash-1017", "relace/deepseek-v4.1-flash-1017", time.Now())

	var picked string
	fakeForward := func(w http.ResponseWriter, req *Request) error {
		picked = extractModelFromBody(req.Body)
		w.WriteHeader(http.StatusOK)
		return nil
	}

	rec := httptest.NewRecorder()
	req := &Request{
		Ctx:       context.Background(),
		Provider:  "requesty",
		SessionID: "sess-sticky",
		ModelName: "deepseek-v4.1-flash-1017",
		Body:      []byte(`{"model":"deepseek-v4.1-flash-1017","messages":[{"role":"user","content":"turn 2"}]}`),
	}
	if err := forwardRequestyWithStores(rec, req, catStore, tel, aff, fakeForward); err != nil {
		t.Fatalf("sticky forward failed: %v", err)
	}
	if picked != "relace/deepseek-v4.1-flash-1017" {
		t.Fatalf("sticky session broken: picked %q, want relace/deepseek-v4.1-flash-1017", picked)
	}

	// Verify body preservation on rewrite.
	rewritten := rewriteModelInBody([]byte(`{"model":"a","temperature":0.2,"stream":true}`), "b/c")
	var parsed map[string]any
	if err := json.Unmarshal(rewritten, &parsed); err != nil {
		t.Fatalf("unmarshal rewritten: %v", err)
	}
	if parsed["model"] != "b/c" || parsed["temperature"] != 0.2 || parsed["stream"] != true {
		t.Fatalf("rewritten body lost fields: %+v", parsed)
	}
}
