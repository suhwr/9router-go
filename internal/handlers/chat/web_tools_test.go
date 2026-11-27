package chat

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"9router/proxy/internal/db"
	"9router/proxy/internal/providers"
)

type stubWebToolExecutor struct {
	searchCalls atomic.Int32
	fetchCalls  atomic.Int32
	onSearch    func(ctx context.Context, query string, maxResults int) (string, error)
	onFetch     func(ctx context.Context, rawURL string) (string, error)
}

func (s *stubWebToolExecutor) ExecuteWebSearch(ctx context.Context, query string, maxResults int) (string, error) {
	s.searchCalls.Add(1)
	if s.onSearch != nil {
		return s.onSearch(ctx, query, maxResults)
	}
	return "Summary:\nBitcoin price is $99,500 USD today.", nil
}

func (s *stubWebToolExecutor) ExecuteWebFetch(ctx context.Context, rawURL string) (string, error) {
	s.fetchCalls.Add(1)
	if s.onFetch != nil {
		return s.onFetch(ctx, rawURL)
	}
	return "Title: Example\nURL: " + rawURL + "\n\nFetched page body.", nil
}

func TestShouldActivateWebTools_PolicyMatrix(t *testing.T) {
	sqlDB, cleanup := setupChatTestDB(t)
	defer cleanup()

	repo := db.NewRepo(sqlDB)
	if err := repo.UpdateSettingsRaw(map[string]any{
		"comboStrategies": map[string]any{
			"shrn-gemini": map[string]any{
				"fallbackStrategy": "fallback",
				"webToolsEnabled":  true,
			},
			"shrn-plain": map[string]any{
				"fallbackStrategy": "fallback",
				"webToolsEnabled":  false,
			},
		},
	}); err != nil {
		t.Fatalf("seed settings: %v", err)
	}

	h := NewChatHandler(repo)
	h.WebTools = &stubWebToolExecutor{}

	plainBody := []byte(`{"model":"shrn-gemini","messages":[{"role":"user","content":"harga btc hari ini"}]}`)
	clientToolsBody := []byte(`{"model":"shrn-gemini","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"read_file"}}]}`)

	t.Run("combo_setting_enables_web_tools", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(plainBody))
		if !h.shouldActivateWebTools(req, plainBody, "shrn-gemini") {
			t.Fatalf("expected combo with webToolsEnabled=true to activate web tools")
		}
	})

	t.Run("combo_without_flag_stays_off", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(plainBody))
		if h.shouldActivateWebTools(req, plainBody, "shrn-plain") {
			t.Fatalf("expected combo with webToolsEnabled=false to stay off")
		}
	})

	t.Run("header_auto_enables_even_without_combo_flag", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(plainBody))
		req.Header.Set("X-9Router-Web-Tools", "auto")
		if !h.shouldActivateWebTools(req, plainBody, "shrn-plain") {
			t.Fatalf("expected X-9Router-Web-Tools: auto to activate web tools")
		}
	})

	t.Run("header_off_overrides_combo_flag", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(plainBody))
		req.Header.Set("X-9Router-Web-Tools", "off")
		if h.shouldActivateWebTools(req, plainBody, "shrn-gemini") {
			t.Fatalf("expected X-9Router-Web-Tools: off to disable web tools")
		}
	})

	t.Run("client_tools_never_hijacked", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(clientToolsBody))
		req.Header.Set("X-9Router-Web-Tools", "on")
		if h.shouldActivateWebTools(req, clientToolsBody, "shrn-gemini") {
			t.Fatalf("requests carrying client tools must NEVER activate server-side web tools")
		}
	})

	t.Run("nil_executor_stays_off", func(t *testing.T) {
		hNoExec := NewChatHandler(repo)
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(plainBody))
		req.Header.Set("X-9Router-Web-Tools", "on")
		if hNoExec.shouldActivateWebTools(req, plainBody, "shrn-gemini") {
			t.Fatalf("handler with nil WebTools must not activate")
		}
	})
}

func TestHandleChatCompletions_ServerSideWebSearchLoopAndFallback(t *testing.T) {
	sqlDB, cleanup := setupChatTestDB(t)
	defer cleanup()

	var upstreamRound atomic.Int32
	var receivedAssistantToolCalls atomic.Bool
	var receivedToolMessage atomic.Bool
	var mode atomic.Value
	mode.Store("search")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(bodyBytes, &req)

		round := upstreamRound.Add(1)
		curMode := mode.Load().(string)

		if curMode == "reject_tools" {
			if _, hasTools := req["tools"]; hasTools {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"tools are not supported by this model"}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-plain","object":"chat.completion","model":"deepseek-chat","choices":[{"index":0,"message":{"role":"assistant","content":"Fallback plain reply works!"},"finish_reason":"stop"}]}`))
			return
		}

		if round == 1 {
			if _, hasTools := req["tools"]; !hasTools {
				t.Errorf("expected injected built-in web tools on round 1")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"id": "chatcmpl-r1",
				"object": "chat.completion",
				"model": "deepseek-chat",
				"choices": [{
					"index": 0,
					"finish_reason": "tool_calls",
					"message": {
						"role": "assistant",
						"content": null,
						"thought_signature": "sig-preserve-me",
						"tool_calls": [{
							"id": "call_1",
							"type": "function",
							"function": {
								"name": "web_search",
								"arguments": "{\"query\":\"bitcoin price today\"}"
							}
						}]
					}
				}]
			}`))
			return
		}

		// Round 2: verify assistant tool_calls + tool result message arrived cleanly.
		if msgs, ok := req["messages"].([]any); ok {
			for _, m := range msgs {
				mm, _ := m.(map[string]any)
				if mm["role"] == "assistant" {
					if tcs, ok := mm["tool_calls"].([]any); ok && len(tcs) == 1 {
						receivedAssistantToolCalls.Store(true)
					}
				}
				if mm["role"] == "tool" && mm["tool_call_id"] == "call_1" && strings.Contains(mm["content"].(string), "$99,500") {
					receivedToolMessage.Store(true)
				}
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "chatcmpl-r2",
			"object": "chat.completion",
			"model": "deepseek-chat",
			"choices": [{
				"index": 0,
				"finish_reason": "stop",
				"message": {
					"role": "assistant",
					"content": "Harga Bitcoin hari ini sekitar $99,500 USD."
				}
			}]
		}`))
	}))
	defer upstream.Close()

	// Point deepseek provider to local mock upstream for this test
	origCfg := providers.KnownProviders["deepseek"]
	mockCfg := origCfg
	mockCfg.BaseURL = upstream.URL + "/v1/chat/completions"
	providers.KnownProviders["deepseek"] = mockCfg
	defer func() { providers.KnownProviders["deepseek"] = origCfg }()

	repo := db.NewRepo(sqlDB)
	h := NewChatHandler(repo)
	stub := &stubWebToolExecutor{}
	h.WebTools = stub

	t.Run("non_stream_executes_web_search_and_returns_final_answer", func(t *testing.T) {
		upstreamRound.Store(0)
		receivedAssistantToolCalls.Store(false)
		receivedToolMessage.Store(false)
		mode.Store("search")

		body := []byte(`{"model":"deepseek/deepseek-chat","stream":false,"messages":[{"role":"user","content":"harga bitcoin hari ini?"}]}`)
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-9Router-Web-Tools", "auto")
		rec := httptest.NewRecorder()

		h.HandleChatCompletions(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if stub.searchCalls.Load() != 1 {
			t.Fatalf("expected 1 ExecuteWebSearch call, got %d", stub.searchCalls.Load())
		}
		if !receivedAssistantToolCalls.Load() {
			t.Fatalf("expected round 2 upstream request to include assistant tool_calls")
		}
		if !receivedToolMessage.Load() {
			t.Fatalf("expected round 2 upstream request to include tool result message")
		}
		if got := rec.Header().Get("X-9Router-Web-Tools-Used"); got != "web_search" {
			t.Fatalf("expected X-9Router-Web-Tools-Used=web_search, got %q", got)
		}
		if !strings.Contains(rec.Body.String(), "$99,500") {
			t.Fatalf("expected synthesized final answer, got: %s", rec.Body.String())
		}
	})

	t.Run("extract_preserves_thought_signature_for_gemini_turns", func(t *testing.T) {
		raw := []byte(`{"choices":[{"message":{"role":"assistant","content":null,"thought_signature":"sig-gemini-123","tool_calls":[{"id":"call_g1","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"test\"}"}}]}}]}`)
		msg, calls := extractBuiltInToolCalls(raw)
		if len(calls) != 1 || calls[0].Name != "web_search" {
			t.Fatalf("expected 1 web_search call, got %+v", calls)
		}
		if msg["thought_signature"] != "sig-gemini-123" {
			t.Fatalf("expected thought_signature preserved on assistant msg, got %+v", msg)
		}
	})

	t.Run("stream_client_receives_sse_after_tool_loop", func(t *testing.T) {
		upstreamRound.Store(0)
		mode.Store("search")

		body := []byte(`{"model":"deepseek/deepseek-chat","stream":true,"messages":[{"role":"user","content":"harga bitcoin hari ini?"}]}`)
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-9Router-Web-Tools", "auto")
		rec := httptest.NewRecorder()

		h.HandleChatCompletions(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
			t.Fatalf("expected SSE Content-Type, got %q", ct)
		}
		out := rec.Body.String()
		if !strings.Contains(out, "$99,500") || !strings.Contains(out, "data: [DONE]") {
			t.Fatalf("expected SSE chunks with final answer + [DONE], got: %s", out)
		}
	})

	t.Run("upstream_rejecting_tools_falls_back_cleanly_to_plain_chat", func(t *testing.T) {
		upstreamRound.Store(0)
		mode.Store("reject_tools")

		body := []byte(`{"model":"deepseek/deepseek-chat","stream":false,"messages":[{"role":"user","content":"halo"}]}`)
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-9Router-Web-Tools", "auto")
		rec := httptest.NewRecorder()

		h.HandleChatCompletions(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected graceful fallback 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "Fallback plain reply works!") {
			t.Fatalf("unexpected fallback body: %s", rec.Body.String())
		}
	})
}

func TestHandleChatCompletions_WebToolsPinsWinningComboCandidateAndSkipsPausedModel(t *testing.T) {
	sqlDB, cleanup := setupChatTestDB(t)
	defer cleanup()

	var pausedHits atomic.Int32
	pausedUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pausedHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"type":"service_unavailable","code":"model_temporarily_paused","message":"Model ini dijeda sementara. Silakan pilih model lain."}}`))
	}))
	defer pausedUpstream.Close()

	var healthyRound atomic.Int32
	healthyUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		round := healthyRound.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if round == 1 {
			_, _ = w.Write([]byte(`{
				"id":"chatcmpl-h1","object":"chat.completion","model":"deepseek-chat",
				"choices":[{"index":0,"finish_reason":"tool_calls","message":{
					"role":"assistant","content":null,
					"tool_calls":[{"id":"call_news","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"berita terkini\"}"}}]
				}}]
			}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"id":"chatcmpl-h2","object":"chat.completion","model":"deepseek-chat",
			"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"Berita terkini hari ini berhasil diringkas."}}]
		}`))
	}))
	defer healthyUpstream.Close()

	origOA := providers.KnownProviders["openai"]
	mockOA := origOA
	mockOA.BaseURL = pausedUpstream.URL + "/v1/chat/completions"
	providers.KnownProviders["openai"] = mockOA
	defer func() { providers.KnownProviders["openai"] = origOA }()

	origDS := providers.KnownProviders["deepseek"]
	mockDS := origDS
	mockDS.BaseURL = healthyUpstream.URL + "/v1/chat/completions"
	providers.KnownProviders["deepseek"] = mockDS
	defer func() { providers.KnownProviders["deepseek"] = origDS }()

	// Seed a SECOND openai account so we prove model_temporarily_paused breaks out
	// after 1 account (not walking all accounts) AND Round 2 pins directly to deepseek.
	if _, err := sqlDB.Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES
		('conn-oa-2', 'openai', 'apikey', 'OpenAI 2', 2, 1, '{"apiKey":"sk-test-2"}', '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`); err != nil {
		t.Fatalf("seed second openai conn: %v", err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO combos (id, name, models, createdAt, updatedAt) VALUES
		('combo-pin-test', 'shrn-pin-test', '["openai/paused-model","deepseek/deepseek-chat"]', '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`); err != nil {
		t.Fatalf("seed combo: %v", err)
	}

	h := NewChatHandler(db.NewRepo(sqlDB))
	h.WebTools = &stubWebToolExecutor{}

	body := []byte(`{"model":"shrn-pin-test","stream":false,"messages":[{"role":"user","content":"berita terkini"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-9Router-Web-Tools", "auto")
	rec := httptest.NewRecorder()

	h.HandleChatCompletions(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := pausedHits.Load(); got != 1 {
		t.Fatalf("expected paused model to be hit at most ONCE (skipped extra accounts & skipped on synthesis round), got %d hits", got)
	}
	if got := healthyRound.Load(); got != 2 {
		t.Fatalf("expected healthy candidate to serve both Round 0 and pinned Round 1, got %d hits", got)
	}
	if !strings.Contains(rec.Body.String(), "Berita terkini hari ini berhasil diringkas.") {
		t.Fatalf("unexpected final answer: %s", rec.Body.String())
	}
}
