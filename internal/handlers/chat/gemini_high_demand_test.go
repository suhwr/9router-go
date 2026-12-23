package chat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"9router/proxy/internal/db"
)

// A Gemini model that keeps shedding load must not cost one attempt per key:
// the walk stops at the cap, and no key is parked because the next request
// usually succeeds on the same keys.
func TestHandleAccountFallback_GeminiHighDemandStopsAtCapWithoutLocking(t *testing.T) {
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
	s3 := newServer("gem-3")
	defer s3.Close()
	s4 := newServer("gem-4")
	defer s4.Close()

	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	if _, err := database.Exec(`DELETE FROM providerConnections`); err != nil {
		t.Fatalf("clear connections: %v", err)
	}
	repo := db.NewRepo(database)
	seedConnDB(t, database, "gemini", "gem-1", "key-1", s1.URL)
	seedConnDB(t, database, "gemini", "gem-2", "key-2", s2.URL)
	seedConnDB(t, database, "gemini", "gem-3", "key-3", s3.URL)
	seedConnDB(t, database, "gemini", "gem-4", "key-4", s4.URL)

	h := NewChatHandler(repo)
	body := []byte(`{"model":"gemini-3.8-flash","messages":[{"role":"user","content":"hi"}]}`)
	rec := httptest.NewRecorder()
	err := h.handleAccountFallback(context.Background(), rec, "gemini", "gemini-3.8-flash", "", body, false, false, "/v1/chat/completions")
	if err == nil {
		t.Fatal("expected the high-demand 503 to be returned as an error")
	}
	mu.Lock()
	total := hits["gem-1"] + hits["gem-2"] + hits["gem-3"] + hits["gem-4"]
	mu.Unlock()
	if total != overloadAttemptCap {
		t.Fatalf("high-demand model was tried %d times, want %d", total, overloadAttemptCap)
	}
	for _, id := range []string{"gem-1", "gem-2", "gem-3", "gem-4"} {
		locked, lerr := repo.IsConnectionModelLocked(context.Background(), id, "gemini-3.8-flash")
		if lerr != nil {
			t.Fatalf("check lock %s: %v", id, lerr)
		}
		if locked {
			t.Errorf("connection %s was parked for a request the model shed", id)
		}
	}
}
