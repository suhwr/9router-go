package chat

import (
	"context"
	"database/sql"
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"9router/proxy/internal/db"
)

// insertRateLimitConn seeds one connection with arbitrary provider/data.
func insertRateLimitConn(t *testing.T, database *sql.DB, id, provider, data string) {
	t.Helper()
	if _, err := database.Exec(
		`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt)
		 VALUES (?, ?, 'apikey', ?, 1, 1, ?, '2026-12-15T00:00:00Z', '2026-12-15T00:00:00Z')`,
		id, provider, id, data); err != nil {
		t.Fatalf("insert %s: %v", id, err)
	}
}

// newRateLimitServer returns a server that always answers with the given status,
// Retry-After and body.
func newRateLimitServer(t *testing.T, status int, retryAfter, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func mustConnectData(t *testing.T, payload map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal connection data: %v", err)
	}
	return string(raw)
}

// TestRequesty429CoolsOnlyTheModel pins the reported regression: a Requesty
// 429 is per model, so it must lock the requested model (capped to the model
// mode ceiling) and must not set the account-wide rateLimitedUntil that froze
// the key for every other model.
func TestRequesty429CoolsOnlyTheModel(t *testing.T) {
	srv := newRateLimitServer(t, http.StatusTooManyRequests, "3600", `{"error":{"message":"rate limit exceeded for model"}}`)
	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	dropSeededConn(t, database)
	insertRateLimitConn(t, database, "conn-rq", "requesty",
		mustConnectData(t, map[string]any{"apiKey": "sk-rq", "baseUrl": srv.URL}))

	repo := db.NewRepo(database)
	h := NewChatHandler(repo)
	model := "deepseek/deepseek-v4.1-flash-1017"
	body := []byte(`{"model":"deepseek/deepseek-v4.1-flash-1017","messages":[{"role":"user","content":"hi"}]}`)
	if err := h.handleAccountFallback(context.Background(), httptest.NewRecorder(),
		"requesty", model, "", body, false, false, "/v1/chat/completions"); err == nil {
		t.Fatal("expected the 429 error to surface")
	}

	conn, err := repo.GetProviderConnectionByID("conn-rq")
	if err != nil || conn == nil {
		t.Fatalf("read connection: %v", err)
	}
	if _, parked := db.ConnectionCooldownUntil(conn.Data); parked {
		t.Fatal("Requesty 429 set account-wide rateLimitedUntil; sibling models would be frozen")
	}
	locked, err := repo.IsConnectionModelLocked(context.Background(), "conn-rq", model)
	if err != nil || !locked {
		t.Fatalf("expected %s to be model-locked, locked=%v err=%v", model, locked, err)
	}
	left := modelLockRemaining(t, conn.Data, model)
	if left <= 0 || left > 62*time.Second {
		t.Fatalf("model lock remaining = %v, want >0 and <= the 60s model-mode cap", left)
	}
	if got := repo.GetConnectionBackoffLevel(context.Background(), "conn-rq"); got != 0 {
		t.Errorf("shared backoffLevel = %d, want 0 (model mode uses per-model backoff)", got)
	}

	sibling, _, err := h.getBestConnection("requesty", "", nil, "openai/gpt-4o")
	if err != nil || sibling == nil || sibling.ID != "conn-rq" {
		t.Fatalf("sibling model selection = (%v, %v), want conn-rq selectable", sibling, err)
	}
}

func TestRequesty429InComboLocksModelOnly(t *testing.T) {
	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	dropSeededConn(t, database)
	insertRateLimitConn(t, database, "conn-rq-combo", "requesty", `{"apiKey":"sk-rq"}`)

	repo := db.NewRepo(database)
	h := NewChatHandler(repo)
	model := "deepseek/deepseek-v4.1-flash-1017"
	ue := &upstreamError{
		StatusCode: http.StatusTooManyRequests,
		Body:       []byte(`{"error":{"message":"rate limit exceeded"}}`),
		Header:     http.Header{"Retry-After": []string{"3600"}},
	}
	var exclude []string
	h.comboLockRetryable(context.Background(), &exclude, "conn-rq-combo", "requesty", model, ue)

	conn, _ := repo.GetProviderConnectionByID("conn-rq-combo")
	if _, parked := db.ConnectionCooldownUntil(conn.Data); parked {
		t.Fatal("combo Requesty 429 set account-wide rateLimitedUntil")
	}
	left := modelLockRemaining(t, conn.Data, model)
	if left <= 0 || left > 62*time.Second {
		t.Fatalf("combo model lock remaining = %v, want >0 and <=60s", left)
	}
	if len(exclude) != 1 || exclude[0] != "conn-rq-combo" {
		t.Errorf("excludeIDs = %v, want [conn-rq-combo]", exclude)
	}
}

// A compatible API node is also configurable: mode=model with an explicit
// 20s ceiling keeps sibling models alive and caps the lock.
func TestCompatibleNodeModelModeCapsLock(t *testing.T) {
	srv := newRateLimitServer(t, http.StatusTooManyRequests, "3600", `{"error":{"message":"rate limit exceeded"}}`)
	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	dropSeededConn(t, database)
	provider := "openai-compatible-chat-acme"
	insertRateLimitConn(t, database, "conn-compat", provider,
		mustConnectData(t, map[string]any{
			"apiKey": "sk-compat", "baseUrl": srv.URL,
			"rateLimitMode": "model", "rateLimitMaxCooldownSec": 20,
		}))

	repo := db.NewRepo(database)
	h := NewChatHandler(repo)
	model := "acme-model"
	body := []byte(`{"model":"acme-model","messages":[{"role":"user","content":"hi"}]}`)
	if err := h.handleAccountFallback(context.Background(), httptest.NewRecorder(),
		provider, model, "", body, false, false, "/v1/chat/completions"); err == nil {
		t.Fatal("expected the 429 error to surface")
	}

	conn, _ := repo.GetProviderConnectionByID("conn-compat")
	if _, parked := db.ConnectionCooldownUntil(conn.Data); parked {
		t.Fatal("compatible node model mode set account-wide rateLimitedUntil")
	}
	left := modelLockRemaining(t, conn.Data, model)
	if left <= 0 || left > 22*time.Second {
		t.Fatalf("compatible node model lock remaining = %v, want <=20s", left)
	}
	sibling, _, err := h.getBestConnection(provider, "", nil, "acme-sibling")
	if err != nil || sibling == nil || sibling.ID != "conn-compat" {
		t.Fatalf("sibling model selection = (%v, %v), want conn-compat", sibling, err)
	}
}

// mode=off writes no cooldown (neither model nor account) and keeps the
// connection selectable on the next request.
func TestCompatibleNodeOffModeWritesNoCooldown(t *testing.T) {
	srv := newRateLimitServer(t, http.StatusTooManyRequests, "3600", `{"error":{"message":"rate limit exceeded"}}`)
	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	dropSeededConn(t, database)
	provider := "openai-compatible-chat-off"
	insertRateLimitConn(t, database, "conn-off", provider,
		mustConnectData(t, map[string]any{"apiKey": "sk-off", "baseUrl": srv.URL, "rateLimitMode": "off"}))

	repo := db.NewRepo(database)
	h := NewChatHandler(repo)
	model := "off-model"
	body := []byte(`{"model":"off-model","messages":[{"role":"user","content":"hi"}]}`)
	if err := h.handleAccountFallback(context.Background(), httptest.NewRecorder(),
		provider, model, "", body, false, false, "/v1/chat/completions"); err == nil {
		t.Fatal("expected the 429 error to surface")
	}

	conn, _ := repo.GetProviderConnectionByID("conn-off")
	if _, parked := db.ConnectionCooldownUntil(conn.Data); parked {
		t.Fatal("off mode set account-wide rateLimitedUntil")
	}
	if left := modelLockRemaining(t, conn.Data, model); left > 0 {
		t.Fatalf("off mode set model lock for %v, want none", left)
	}
	selected, _, err := h.getBestConnection(provider, "", nil, model)
	if err != nil || selected == nil || selected.ID != "conn-off" {
		t.Fatalf("next selection = (%v, %v), want conn-off", selected, err)
	}
}

// account mode with an explicit cap preserves the old account-wide lock but
// respects the operator's ceiling.
func TestAccountModeRespectsExplicitCooldownCap(t *testing.T) {
	srv := newRateLimitServer(t, http.StatusTooManyRequests, "3600", `{"error":{"message":"rate limit exceeded"}}`)
	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	dropSeededConn(t, database)
	insertRateLimitConn(t, database, "conn-acct", "deepseek",
		mustConnectData(t, map[string]any{
			"apiKey": "sk-acct", "baseUrl": srv.URL,
			"rateLimitMode": "account", "rateLimitMaxCooldownSec": 15,
		}))

	repo := db.NewRepo(database)
	h := NewChatHandler(repo)
	model := "deepseek-chat"
	body := []byte(`{"model":"deepseek-chat","messages":[{"role":"user","content":"hi"}]}`)
	if err := h.handleAccountFallback(context.Background(), httptest.NewRecorder(),
		"deepseek", model, "", body, false, false, "/v1/chat/completions"); err == nil {
		t.Fatal("expected the 429 error to surface")
	}

	conn, _ := repo.GetProviderConnectionByID("conn-acct")
	until, parked := db.ConnectionCooldownUntil(conn.Data)
	if !parked {
		t.Fatal("account mode did not set rateLimitedUntil")
	}
	left := time.Until(until)
	if left <= 0 || left > 17*time.Second {
		t.Fatalf("account cooldown remaining = %v, want <=15s", left)
	}
}

// A model-mode connection that carries an old 429 rateLimitedUntil written
// before the policy existed must not stay frozen for the full old window; a
// 401/402 park still binds.
func TestModelModeIgnoresLegacy429AccountParkOnly(t *testing.T) {
	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	dropSeededConn(t, database)
	until := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	insertRateLimitConn(t, database, "conn-legacy-429", "requesty",
		`{"apiKey":"sk-x","rateLimitMode":"model","rateLimitedUntil":"`+until+`","lastError":{"status":429,"message":"rate limited","timestamp":"`+time.Now().UTC().Format(time.RFC3339)+`"}}`)
	insertRateLimitConn(t, database, "conn-legacy-401", "requesty",
		`{"apiKey":"sk-y","rateLimitMode":"model","rateLimitedUntil":"`+until+`","lastError":{"status":401,"message":"invalid api key","timestamp":"`+time.Now().UTC().Format(time.RFC3339)+`"}}`)

	h := NewChatHandler(db.NewRepo(database))
	// Same provider/model: the 401 row is skipped, the 429 row is selectable.
	selected, _, err := h.getBestConnection("requesty", "", nil, "deepseek/chat")
	if err != nil || selected == nil || selected.ID != "conn-legacy-429" {
		t.Fatalf("selection = (%v, %v), want conn-legacy-429", selected, err)
	}
}
