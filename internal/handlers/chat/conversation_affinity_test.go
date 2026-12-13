package chat

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"9router/proxy/internal/db"
	"9router/proxy/internal/handlerutil"
)

// turnBody builds turn n of one conversation: the same opening prompt, then n
// assistant/user exchanges, the way an agentic client resends its history.
func turnBody(model, opening string, n int) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, `{"model":%q,"stream":false,"messages":[{"role":"user","content":%q}`, model, opening)
	for i := 1; i < n; i++ {
		fmt.Fprintf(&b, `,{"role":"assistant","content":"answer %d"},{"role":"user","content":"follow-up %d"}`, i, i)
	}
	b.WriteString("]}")
	return []byte(b.String())
}

func TestComboConversationPin(t *testing.T) {
	seats := []string{"deepseek/model-a", "deepseek/model-b", "deepseek/model-c"}
	h := &ChatHandler{}

	order := func(combo, opening string, turn int) (context.Context, []string) {
		body := turnBody(combo, opening, turn)
		ctx := h.withConversationAffinity(context.Background(), body)
		return h.orderComboForConversation(ctx, "round-robin", seats, combo, 1, body, seats)
	}

	t.Run("every turn of one conversation stays on the member that served it", func(t *testing.T) {
		comboConversationPins.reset()
		ctx, first := order("pin-rr", "refactor the parser", 1)
		noteComboServed(ctx, first[0])
		for turn := 2; turn <= 5; turn++ {
			ctx, next := order("pin-rr", "refactor the parser", turn)
			if next[0] != first[0] {
				t.Fatalf("turn %d led with %q, the conversation is pinned to %q", turn, next[0], first[0])
			}
			noteComboServed(ctx, next[0])
		}
	})

	t.Run("new conversations still spread across members", func(t *testing.T) {
		comboConversationPins.reset()
		leads := map[string]bool{}
		for i := range 3 {
			ctx, o := order("pin-spread", fmt.Sprintf("task number %d", i), 1)
			noteComboServed(ctx, o[0])
			leads[o[0]] = true
		}
		if len(leads) < 2 {
			t.Fatalf("three new conversations all started on %v; round-robin must spread them", leads)
		}
	})

	t.Run("a failover re-pins to the member that served", func(t *testing.T) {
		comboConversationPins.reset()
		ctx, first := order("pin-failover", "write the migration", 1)
		// The first member failed; the second one answered.
		noteComboServed(ctx, first[1])
		_, next := order("pin-failover", "write the migration", 2)
		if next[0] != first[1] {
			t.Fatalf("after failover the next turn led with %q, want the serving member %q", next[0], first[1])
		}
	})

	t.Run("priority strategies keep the operator's order", func(t *testing.T) {
		comboConversationPins.reset()
		body := turnBody("pin-fallback", "hello", 1)
		ctx := h.withConversationAffinity(context.Background(), body)
		ctx, o := h.orderComboForConversation(ctx, "fallback", seats, "pin-fallback", 1, body, seats)
		noteComboServed(ctx, seats[2])
		_, again := h.orderComboForConversation(ctx, "fallback", seats, "pin-fallback", 1, turnBody("pin-fallback", "hello", 2), seats)
		if o[0] != seats[0] || again[0] != seats[0] {
			t.Fatalf("fallback order moved: %v then %v", o, again)
		}
	})
}

func TestAffinitySessionID(t *testing.T) {
	h := &ChatHandler{}
	body := turnBody("m", "explain the cache", 1)

	derived := h.withConversationAffinity(context.Background(), body)
	if got := affinitySessionID(derived); !strings.HasPrefix(got, "conv:") {
		t.Fatalf("derived identity = %q, want a conv: key", got)
	}
	// The derived key must not reach the session slot: that slot also scopes
	// the per-model rate limiter.
	if sid := handlerutil.GetSessionID(derived); sid != "" {
		t.Fatalf("session slot = %q, want empty", sid)
	}

	explicit := handlerutil.WithSessionID(context.Background(), "sess-from-header")
	explicit = h.withConversationAffinity(explicit, body)
	if got := affinitySessionID(explicit); got != "sess-from-header" {
		t.Fatalf("explicit session lost: got %q", got)
	}
}

// TestConversationAffinity_AccountStaysAcrossTurns drives the real handler:
// with round-robin across three accounts and no session header, every turn
// of one conversation reaches the same account, and switching the setting off
// restores per-request rotation.
func TestConversationAffinity_AccountStaysAcrossTurns(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	var servers []*httptest.Server
	newServer := func(id string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			hits[id]++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"x","choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":5,"completion_tokens":1}}`))
		}))
		servers = append(servers, srv)
		return srv
	}
	defer func() {
		for _, s := range servers {
			s.Close()
		}
	}()

	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	if _, err := database.Exec(`DELETE FROM providerConnections`); err != nil {
		t.Fatalf("clear connections: %v", err)
	}
	repo := db.NewRepo(database)
	for _, id := range []string{"aff-1", "aff-2", "aff-3"} {
		seedConnDB(t, database, "deepseek", id, "sk-"+id, newServer(id).URL)
	}
	if err := repo.SetProviderStrategy("deepseek", db.ProviderStrategy{RotateStrategy: "round-robin"}); err != nil {
		t.Fatalf("SetProviderStrategy: %v", err)
	}
	h := NewChatHandler(repo)

	send := func(body []byte) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.HandleChatCompletions(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body))))
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
	}
	reset := func() {
		mu.Lock()
		defer mu.Unlock()
		hits = map[string]int{}
	}
	used := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(hits)
	}

	for turn := 1; turn <= 4; turn++ {
		send(turnBody("deepseek/deepseek-chat", "plan the release", turn))
	}
	if n := used(); n != 1 {
		t.Fatalf("one conversation reached %d accounts, want 1 (hits %v)", n, hits)
	}

	if err := repo.UpdateSettingsRaw(map[string]any{"conversationAffinity": false}); err != nil {
		t.Fatalf("UpdateSettingsRaw: %v", err)
	}
	reset()
	for turn := 1; turn <= 4; turn++ {
		send(turnBody("deepseek/deepseek-chat", "audit the logs", turn))
	}
	if n := used(); n < 2 {
		t.Fatalf("with affinity off, round-robin reached %d account(s), want rotation (hits %v)", n, hits)
	}
}
