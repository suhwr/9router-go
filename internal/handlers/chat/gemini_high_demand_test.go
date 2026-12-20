package chat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"9router/proxy/internal/db"
)

// A Gemini model under load answers every API key with the same 503 "high
// demand" body. Walking the whole account pool only burns the client's
// deadline, so the single-provider fallback stops on the first refusal and
// parks the model for the short pause window.
func TestHandleAccountFallback_GeminiHighDemandStopsAfterFirstAccount(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	newServer := func(id string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			hits[id]++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`[{"error":{"code":503,"message":"This model is currently experiencing high demand. Spikes in demand are usually temporary. Please try again later.","status":"UNAVAILABLE"}}]`))
		}))
	}
	s1 := newServer("gem-1")
	defer s1.Close()
	s2 := newServer("gem-2")
	defer s2.Close()

	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	if _, err := database.Exec(`DELETE FROM providerConnections`); err != nil {
		t.Fatalf("clear connections: %v", err)
	}
	repo := db.NewRepo(database)
	seedConnDB(t, database, "gemini", "gem-1", "key-1", s1.URL)
	seedConnDB(t, database, "gemini", "gem-2", "key-2", s2.URL)

	h := NewChatHandler(repo)
	body := []byte(`{"model":"gemini-3.8-flash","messages":[{"role":"user","content":"hi"}]}`)
	rec := httptest.NewRecorder()
	err := h.handleAccountFallback(context.Background(), rec, "gemini", "gemini-3.8-flash", "", body, false, false, "/v1/chat/completions")
	if err == nil {
		t.Fatal("expected the high-demand 503 to be returned as an error")
	}
	mu.Lock()
	total := hits["gem-1"] + hits["gem-2"]
	mu.Unlock()
	if total != 1 {
		t.Fatalf("high-demand model was tried %d times, want 1 (single model-wide refusal)", total)
	}
	for _, id := range []string{"gem-1", "gem-2"} {
		locked, lerr := repo.IsConnectionModelLocked(context.Background(), id, "gemini-3.8-flash")
		if lerr != nil {
			t.Fatalf("check lock %s: %v", id, lerr)
		}
		if !locked {
			t.Errorf("connection %s was not parked for the high-demand model", id)
		}
	}
}
