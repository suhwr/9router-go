package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"9router/proxy/internal/db"
	"9router/proxy/internal/handlerutil"
)

func TestFallback_PreservesAffinityOn429Failover(t *testing.T) {
	// srv1 returns 429 Too Many Requests
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"Rate limit exceeded","type":"requests","code":"rate_limit_exceeded"}}`))
	}))
	defer srv1.Close()

	// srv2 returns 200 OK
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"chatcmpl-test","choices":[{"message":{"role":"assistant","content":"hello"}}]}`))
	}))
	defer srv2.Close()

	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	_, _ = database.Exec("DELETE FROM providerConnections")

	repo := db.NewRepo(database)
	h := NewChatHandler(repo)

	seedConnDB(t, database, "deepseek", "conn-fo-1", "sk-1", srv1.URL)
	seedConnDB(t, database, "deepseek", "conn-fo-2", "sk-2", srv2.URL)

	if err := repo.SetProviderStrategy("deepseek", db.ProviderStrategy{
		RotateStrategy: "round-robin",
	}); err != nil {
		t.Fatalf("SetProviderStrategy: %v", err)
	}

	sessionID := "sess-failover-429"
	model := "deepseek-chat"

	// Pre-bind to conn-fo-1
	h.getSessionAffinity().Bind("deepseek", model, sessionID, "conn-fo-1")
	if bound, ok := h.getSessionAffinity().Get("deepseek", model, sessionID); !ok || bound != "conn-fo-1" {
		t.Fatalf("initial binding expected conn-fo-1, got %q", bound)
	}

	ctx := handlerutil.WithSessionID(context.Background(), sessionID)
	rec := httptest.NewRecorder()
	reqBody := []byte(`{"model":"deepseek-chat","messages":[{"role":"user","content":"hi"}]}`)

	err := h.handleAccountFallback(ctx, rec, "deepseek", model, "", reqBody, false, false, "/v1/chat/completions")
	if err != nil {
		t.Fatalf("handleAccountFallback failed: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from fallback, got %d: %s", rec.Code, rec.Body.String())
	}

	// A transient 429 cooldown must not permanently re-pin the conversation to
	// the failover account; the original binding stays so the session returns to
	// its warm cache account once the cooldown clears.
	boundAfter, ok := h.getSessionAffinity().Get("deepseek", model, sessionID)
	if !ok || boundAfter != "conn-fo-1" {
		t.Errorf("affinity after 429 failover = %q, want preserved conn-fo-1", boundAfter)
	}
}

func TestFallback_RetriesPinnedAccountOn503BeforeFailover(t *testing.T) {
	var conn1Calls, conn2Calls int
	var mu sync.Mutex
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		conn1Calls++
		n := conn1Calls
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"service temporarily unavailable"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"chatcmpl-retry","choices":[{"message":{"role":"assistant","content":"hello"}}]}`))
	}))
	defer srv1.Close()
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		conn2Calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"chatcmpl-fallback","choices":[{"message":{"role":"assistant","content":"fallback"}}]}`))
	}))
	defer srv2.Close()

	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	_, _ = database.Exec("DELETE FROM providerConnections")
	repo := db.NewRepo(database)
	h := NewChatHandler(repo)
	seedConnDB(t, database, "deepseek", "conn-pin-1", "sk-1", srv1.URL)
	seedConnDB(t, database, "deepseek", "conn-pin-2", "sk-2", srv2.URL)
	if err := repo.SetProviderStrategy("deepseek", db.ProviderStrategy{RotateStrategy: "round-robin"}); err != nil {
		t.Fatalf("SetProviderStrategy: %v", err)
	}
	sessionID := "sess-failover-503"
	model := "deepseek-chat"
	h.getSessionAffinity().Bind("deepseek", model, sessionID, "conn-pin-1")
	ctx := handlerutil.WithSessionID(context.Background(), sessionID)
	rec := httptest.NewRecorder()
	reqBody := []byte(`{"model":"deepseek-chat","messages":[{"role":"user","content":"hi"}]}`)
	if err := h.handleAccountFallback(ctx, rec, "deepseek", model, "", reqBody, false, false, "/v1/chat/completions"); err != nil {
		t.Fatalf("handleAccountFallback failed: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from pinned retry, got %d: %s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	c1, c2 := conn1Calls, conn2Calls
	mu.Unlock()
	if c1 != 2 || c2 != 0 {
		t.Fatalf("calls conn1=%d conn2=%d, want conn1=2 conn2=0 (retry pinned account before failover)", c1, c2)
	}
	if bound, ok := h.getSessionAffinity().Get("deepseek", model, sessionID); !ok || bound != "conn-pin-1" {
		t.Fatalf("affinity after retry success = %q (%v), want conn-pin-1", bound, ok)
	}
}

func TestHandleAccountFallback_MultiTurnSessionAffinity(t *testing.T) {
	var conn1Calls, conn2Calls, conn3Calls int
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn1Calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"c1","choices":[{"message":{"role":"assistant","content":"hello 1"}}]}`))
	}))
	defer srv1.Close()

	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn2Calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"c2","choices":[{"message":{"role":"assistant","content":"hello 2"}}]}`))
	}))
	defer srv2.Close()

	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn3Calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"c3","choices":[{"message":{"role":"assistant","content":"hello 3"}}]}`))
	}))
	defer srv3.Close()

	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	_, _ = database.Exec("DELETE FROM providerConnections")

	repo := db.NewRepo(database)
	h := NewChatHandler(repo)

	seedConnDB(t, database, "deepseek", "conn-at-1", "sk-1", srv1.URL)
	seedConnDB(t, database, "deepseek", "conn-at-2", "sk-2", srv2.URL)
	seedConnDB(t, database, "deepseek", "conn-at-3", "sk-3", srv3.URL)

	if err := repo.SetProviderStrategy("deepseek", db.ProviderStrategy{
		RotateStrategy: "round-robin",
	}); err != nil {
		t.Fatalf("SetProviderStrategy: %v", err)
	}

	model := "deepseek-chat"
	reqBody := []byte(`{"model":"deepseek-chat","messages":[{"role":"user","content":"hi"}]}`)

	ctxA := handlerutil.WithSessionID(context.Background(), "session-live-A")
	ctxB := handlerutil.WithSessionID(context.Background(), "session-live-B")

	// Session A Turn 1 -> conn1
	recA1 := httptest.NewRecorder()
	if err := h.handleAccountFallback(ctxA, recA1, "deepseek", model, "", reqBody, false, false, "/v1/chat/completions"); err != nil {
		t.Fatalf("session A turn 1 failed: %v", err)
	}
	// Session B Turn 1 -> conn2
	recB1 := httptest.NewRecorder()
	if err := h.handleAccountFallback(ctxB, recB1, "deepseek", model, "", reqBody, false, false, "/v1/chat/completions"); err != nil {
		t.Fatalf("session B turn 1 failed: %v", err)
	}

	if conn1Calls != 1 || conn2Calls != 1 || conn3Calls != 0 {
		t.Fatalf("initial turns: expected 1 on conn1, 1 on conn2, 0 on conn3, got conn1=%d, conn2=%d, conn3=%d", conn1Calls, conn2Calls, conn3Calls)
	}

	// Session A Turn 2 -> MUST route to conn1 (pinned)
	recA2 := httptest.NewRecorder()
	if err := h.handleAccountFallback(ctxA, recA2, "deepseek", model, "", reqBody, false, false, "/v1/chat/completions"); err != nil {
		t.Fatalf("session A turn 2 failed: %v", err)
	}
	if conn1Calls != 2 {
		t.Errorf("session A turn 2 did not route to conn-at-1 (pinned), conn1Calls=%d, conn2Calls=%d, conn3Calls=%d", conn1Calls, conn2Calls, conn3Calls)
	}

	// Session B Turn 2 -> MUST route to conn2 (pinned)
	recB2 := httptest.NewRecorder()
	if err := h.handleAccountFallback(ctxB, recB2, "deepseek", model, "", reqBody, false, false, "/v1/chat/completions"); err != nil {
		t.Fatalf("session B turn 2 failed: %v", err)
	}
	if conn2Calls != 2 {
		t.Errorf("session B turn 2 did not route to conn-at-2 (pinned), conn1Calls=%d, conn2Calls=%d, conn3Calls=%d", conn1Calls, conn2Calls, conn3Calls)
	}
}

func TestComboRetriesPinnedAccountOn503(t *testing.T) {
	var mu sync.Mutex
	var openaiCalls, deepseekCalls int
	openaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		openaiCalls++
		n := openaiCalls
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"service temporarily unavailable"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"chatcmpl-combo-retry","choices":[{"message":{"role":"assistant","content":"pinned combo answer"}}]}`))
	}))
	defer openaiSrv.Close()
	deepseekSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		deepseekCalls++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"chatcmpl-combo-fallback","choices":[{"message":{"role":"assistant","content":"fallback member"}}]}`))
	}))
	defer deepseekSrv.Close()

	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	_, _ = database.Exec("DELETE FROM providerConnections")
	_, _ = database.Exec("DELETE FROM combos")
	repo := db.NewRepo(database)
	h := NewChatHandler(repo)
	seedConnDB(t, database, "openai", "conn-combo-openai", "sk-openai", openaiSrv.URL)
	seedConnDB(t, database, "deepseek", "conn-combo-deepseek", "sk-deepseek", deepseekSrv.URL)
	if err := repo.SetProviderStrategy("openai", db.ProviderStrategy{RotateStrategy: "round-robin"}); err != nil {
		t.Fatalf("SetProviderStrategy: %v", err)
	}
	models, _ := json.Marshal([]string{"openai/gpt-4o", "deepseek/deepseek-chat"})
	if _, err := database.Exec(`INSERT INTO combos (id, name, kind, models, createdAt, updatedAt) VALUES ('combo-503', 'combo-503', 'fallback', ?, '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`, string(models)); err != nil {
		t.Fatalf("insert combo: %v", err)
	}
	sessionID := "sess-combo-503"
	h.getSessionAffinity().Bind("openai", "gpt-4o", sessionID, "conn-combo-openai")

	ctx := handlerutil.WithSessionID(context.Background(), sessionID)
	rec := httptest.NewRecorder()
	body := []byte(`{"model":"combo-503","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	h.handleComboFallback(ctx, rec, body, []string{"openai/gpt-4o", "deepseek/deepseek-chat"}, "fallback", false, false, "combo-503", 0)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	o, d := openaiCalls, deepseekCalls
	mu.Unlock()
	if o != 2 || d != 0 {
		t.Fatalf("combo calls openai=%d deepseek=%d, want openai=2 deepseek=0 (retry pinned account)", o, d)
	}
	if bound, ok := h.getSessionAffinity().Get("openai", "gpt-4o", sessionID); !ok || bound != "conn-combo-openai" {
		t.Fatalf("affinity = %q (%v), want conn-combo-openai", bound, ok)
	}
}
