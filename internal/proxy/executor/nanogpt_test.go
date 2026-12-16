package executor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9router/proxy/internal/providers"
)

func newNanoGPTTestReq(t *testing.T, body string) (*Request, *providers.ProviderConfig, *[]map[string]any, *httptest.Server, *int) {
	t.Helper()
	var seen []map[string]any
	attempt := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got map[string]any
		_ = json.NewDecoder(r.Body).Decode(&got)
		got["_attempt"] = attempt
		seen = append(seen, got)
		attempt++
		if attempt == 1 && strings.Contains(body, `"fallback"`) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"fallback_blocked_for_cache_consistency","message":"fallback blocked for cache consistency"}}`))
			return
		}
		if attempt <= strings.Count(body, "degrade") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"no_cache_capable_provider","message":"no cache-capable provider available"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":80}}}`))
	}))
	t.Cleanup(srv.Close)
	cfg := &providers.ProviderConfig{BaseURL: srv.URL, AuthHeader: "Authorization", AuthScheme: "bearer"}
	req := &Request{
		Ctx:      t.Context(),
		Client:   srv.Client(),
		Config:   cfg,
		Provider: "nanogpt",
		APIKey:   "sk-test",
		Body:     []byte(body),
	}
	return req, cfg, &seen, srv, &attempt
}

func TestForwardNanoGPTInjectsCachingStickyAndStripsSuffix(t *testing.T) {
	req, _, seen, _, _ := newNanoGPTTestReq(t, `{"model":"google/gemma-4-26b-a4b-it:caching","messages":[{"role":"user","content":"hi"}]}`)
	rec := httptest.NewRecorder()
	if err := ForwardNanoGPT(rec, req); err != nil {
		t.Fatalf("ForwardNanoGPT: %v", err)
	}
	if len(*seen) != 1 {
		t.Fatalf("attempts = %d, want 1", len(*seen))
	}
	got := (*seen)[0]
	if got["model"] != "google/gemma-4-26b-a4b-it" {
		t.Errorf("model = %v, suffix should be stripped", got["model"])
	}
	if got["caching"] != true {
		t.Errorf("caching = %v, want true", got["caching"])
	}
	if got["stickyprovider"] != true {
		t.Errorf("stickyprovider = %v, want true", got["stickyprovider"])
	}
	if got["include_usage"] != true {
		t.Errorf("include_usage = %v, want true", got["include_usage"])
	}
}

func TestForwardNanoGPTDefaultsCachingForPlainModel(t *testing.T) {
	req, _, seen, _, _ := newNanoGPTTestReq(t, `{"model":"qwen/qwen3.7-flash","messages":[{"role":"user","content":"hi"}],"stream":true}`)
	rec := httptest.NewRecorder()
	if err := ForwardNanoGPT(rec, req); err != nil {
		t.Fatalf("ForwardNanoGPT: %v", err)
	}
	got := (*seen)[0]
	if got["caching"] != true || got["stickyprovider"] != true {
		t.Errorf("default caching/sticky not injected: %+v", got)
	}
	so, _ := got["stream_options"].(map[string]any)
	if so == nil || so["include_usage"] != true {
		t.Errorf("stream_options.include_usage missing: %+v", got["stream_options"])
	}
}

func TestForwardNanoGPTDegradesCacheModes(t *testing.T) {
	req, _, seen, _, _ := newNanoGPTTestReq(t, `{"model":"qwen/qwen3.7-flash","messages":[{"role":"user","content":"hi"}],"x":"degrade","y":"degrade"}`)
	rec := httptest.NewRecorder()
	// Make first attempt return no-cache-capable; second also fails to force plain.
	// emulate by wrapping server? Instead check that plain retry eventually happens.
	// The test server returns 2 failures then success.
	if err := ForwardNanoGPT(rec, req); err != nil {
		t.Fatalf("ForwardNanoGPT: %v", err)
	}
	if len(*seen) < 2 {
		t.Fatalf("expected retries, got %d attempt(s)", len(*seen))
	}
	last := (*seen)[len(*seen)-1]
	if _, has := last["caching"]; has {
		t.Errorf("plain retry should not carry caching: %+v", last)
	}
	if _, has := last["stickyprovider"]; has {
		t.Errorf("plain retry should not carry stickyprovider: %+v", last)
	}
}

func TestForwardNanoGPTRespectsExplicitCachingFalse(t *testing.T) {
	body := `{"model":"qwen/qwen3.7-flash","messages":[{"role":"user","content":"hi"}],"caching":false}`
	req, _, seen, _, _ := newNanoGPTTestReq(t, body)
	rec := httptest.NewRecorder()
	if err := ForwardNanoGPT(rec, req); err != nil {
		t.Fatalf("ForwardNanoGPT: %v", err)
	}
	got := (*seen)[0]
	if got["caching"] != false {
		t.Errorf("explicit caching:false was overridden: %+v", got)
	}
	if _, has := got["stickyprovider"]; has {
		t.Errorf("stickyprovider should not be injected when caching is false: %+v", got)
	}
}
