package chat

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"9router/proxy/internal/db"
	"9router/proxy/internal/models"
)

const (
	highDemandBody = `[{"error":{"code":503,"message":"This model is currently experiencing high demand. Spikes in demand are usually temporary. Please try again later.","status":"UNAVAILABLE"}}]`
	dailyQuotaBody = `[{"error":{"code":429,"message":"You exceeded your current quota. Quota exceeded for metric: generativelanguage.googleapis.com/generate_content_free_tier_requests, limit: 500, model: gemini-3.5-flash-lite. Please retry in 34s.","status":"RESOURCE_EXHAUSTED","details":[{"violations":[{"quotaId":"GenerateRequestsPerDayPerProjectPerModel-FreeTier"}]},{"retryDelay":"34s"}]}}]`
	okCompletion   = `{"id":"x","choices":[{"message":{"role":"assistant","content":"served"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1}}`
)

// geminiCombo wires a combo whose first member is Gemini on two keys and whose
// second member is another provider.
func geminiCombo(t *testing.T, key1, key2, second http.HandlerFunc) (*ChatHandler, *db.Repo) {
	t.Helper()
	database, cleanup := setupChatTestDB(t)
	t.Cleanup(cleanup)
	if _, err := database.Exec(`DELETE FROM providerConnections`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		provider, id string
		h            http.HandlerFunc
	}{{"gemini", "gem-1", key1}, {"gemini", "gem-2", key2}, {"deepseek", "ds-1", second}} {
		srv := httptest.NewServer(c.h)
		t.Cleanup(srv.Close)
		seedConnDB(t, database, c.provider, c.id, "sk-"+c.id, srv.URL)
	}
	repo := db.NewRepo(database)
	if err := repo.CreateCombo("load-combo", "load-combo", "chat", `["gemini/gemini-3.5-flash-lite","deepseek/deepseek-chat"]`, "fallback", ""); err != nil {
		t.Fatal(err)
	}
	return NewChatHandler(repo), repo
}

func answer(hits *atomic.Int32, status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func sendCombo(ctx context.Context, h *ChatHandler, text string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	body := fmt.Sprintf(`{"model":"load-combo","stream":false,"messages":[{"role":"user","content":%q}]}`, text)
	h.HandleChatCompletions(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)).WithContext(ctx))
	return rec
}

func TestCombo_OverloadedModelRetriesOnAnotherKeyWithoutLocking(t *testing.T) {
	var k1, k2, second atomic.Int32
	h, repo := geminiCombo(t, answer(&k1, 503, highDemandBody), answer(&k2, 200, okCompletion), answer(&second, 200, okCompletion))
	if rec := sendCombo(t.Context(), h, "hi"); rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if k1.Load() != 1 || k2.Load() != 1 || second.Load() != 0 {
		t.Fatalf("hits key1=%d key2=%d second=%d, want 1/1/0", k1.Load(), k2.Load(), second.Load())
	}
	for _, id := range []string{"gem-1", "gem-2"} {
		if locked, _ := repo.IsConnectionModelLocked(t.Context(), id, "gemini-3.5-flash-lite"); locked {
			t.Errorf("%s was locked for a shed request", id)
		}
	}
}

func TestCombo_SpentDailyQuotaParksKeyUntilReset(t *testing.T) {
	var k1, k2, second atomic.Int32
	h, repo := geminiCombo(t, answer(&k1, 429, dailyQuotaBody), answer(&k2, 200, okCompletion), answer(&second, 200, okCompletion))
	for i := range 3 {
		if rec := sendCombo(t.Context(), h, fmt.Sprintf("question %d", i)); rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
	}
	if k1.Load() != 1 || k2.Load() != 3 {
		t.Fatalf("hits key1=%d key2=%d, want the spent key dialled once and 3 served", k1.Load(), k2.Load())
	}
	conns, err := repo.GetProviderConnections("gemini", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range conns {
		if c.ID != "gem-1" {
			continue
		}
		until, locked := connectionModelLockUntil(c, "gemini", "gemini-3.5-flash-lite")
		loc, err := time.LoadLocation("America/Los_Angeles")
		if err != nil {
			t.Skip("no tzdata")
		}
		if local := until.In(loc); !locked || local.Hour() != 0 || local.Minute() > 2 {
			t.Fatalf("lock = %v (locked %v), want just after midnight Pacific", local, locked)
		}
	}
}

func TestCombo_SilentNonStreamingMemberIsAbandonedAndBenched(t *testing.T) {
	old := comboWholeAnswerWindow
	comboWholeAnswerWindow = 100 * time.Millisecond
	t.Cleanup(func() { comboWholeAnswerWindow = old })
	var hung, second atomic.Int32
	silent := func(_ http.ResponseWriter, r *http.Request) { hung.Add(1); silence(r) }
	h, _ := geminiCombo(t, silent, silent, answer(&second, 200, okCompletion))
	for i := range 3 {
		if rec := sendCombo(t.Context(), h, fmt.Sprintf("question %d", i)); rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
	}
	if hung.Load() != 1 || second.Load() != 3 {
		t.Fatalf("hits silent=%d second=%d, want 1/3", hung.Load(), second.Load())
	}
}

// silence holds a request open without a byte until the caller goes away.
func silence(r *http.Request) {
	select {
	case <-r.Context().Done():
	case <-time.After(5 * time.Second):
	}
}

func TestCombo_ClientHangupOnSilentMemberBenchesIt(t *testing.T) {
	old := comboHangupBenchAfter
	comboHangupBenchAfter = 50 * time.Millisecond
	t.Cleanup(func() { comboHangupBenchAfter = old })
	var hung, second atomic.Int32
	silent := func(_ http.ResponseWriter, r *http.Request) { hung.Add(1); silence(r) }
	h, _ := geminiCombo(t, silent, silent, answer(&second, 200, okCompletion))
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	sendCombo(ctx, h, "first")
	if rec := sendCombo(t.Context(), h, "second"); rec.Code != http.StatusOK || hung.Load() != 1 {
		t.Fatalf("status %d, silent member dialled %d times, want 200 and 1", rec.Code, hung.Load())
	}
}

func TestCombo_BusyBadRequestReachesClientAsUnavailable(t *testing.T) {
	var hits atomic.Int32
	busy := answer(&hits, 400, `{"error":{"message":"Server sedang sibuk. Silakan ulangi request Anda.","type":"server_busy","code":"wz_upstream_busy"}}`)
	h, _ := geminiCombo(t, busy, busy, busy)
	if rec := sendCombo(t.Context(), h, "hi"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503: %s", rec.Code, rec.Body.String())
	}
}

func TestCacheWarmOrder(t *testing.T) {
	now := time.Now()
	tr := &cacheWarmTracker{uses: map[string][]time.Time{}}
	conns := []*models.ProviderConnection{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	ids := func() string {
		var b strings.Builder
		for _, c := range tr.order(conns, "m", now) {
			b.WriteString(c.ID)
		}
		return b.String()
	}
	if got := ids(); got != "abc" {
		t.Fatalf("unused keys = %s, want priority order", got)
	}
	tr.note("b", "m", now)
	if got := ids(); got != "bac" {
		t.Fatalf("after one use = %s, want the warm key first", got)
	}
	tr.note("b", "m", now)
	tr.note("c", "m", now.Add(time.Millisecond))
	if got := ids(); got != "bca" {
		t.Fatalf("after one retry on c = %s, want traffic to stay on b", got)
	}
	tr.uses = map[string][]time.Time{}
	for range cacheWarmPerMinute {
		tr.note("b", "m", now)
	}
	if got := ids(); got != "acb" {
		t.Fatalf("full key = %s, want it last", got)
	}
	if tr.isWarm("b", "m", now) || tr.isWarm("a", "m", now) {
		t.Error("a full key and an unused key must not count as warm")
	}
	tr.note("c", "m", now)
	if !tr.isWarm("c", "m", now) || tr.isWarm("c", "m", now.Add(cacheWarmWindow+time.Second)) {
		t.Error("a key must be warm inside the window and cold after it")
	}
	if tr.isWarm("c", "other", now) {
		t.Error("warmth must be per model")
	}
}

func TestCacheWarmStrategyConcentratesNewConversations(t *testing.T) {
	cacheWarm = &cacheWarmTracker{uses: make(map[string][]time.Time)}
	var k1, k2, second atomic.Int32
	h, repo := geminiCombo(t, answer(&k1, 200, okCompletion), answer(&k2, 200, okCompletion), answer(&second, 200, okCompletion))
	if err := repo.SetProviderStrategy("gemini", db.ProviderStrategy{RotateStrategy: "cache-warm"}); err != nil {
		t.Fatal(err)
	}
	h = NewChatHandler(repo)
	for i := range cacheWarmPerMinute + 2 {
		if rec := sendCombo(t.Context(), h, fmt.Sprintf("user %d", i)); rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
	}
	lo, hi := min(k1.Load(), k2.Load()), max(k1.Load(), k2.Load())
	if hi != cacheWarmPerMinute || lo != 2 {
		t.Fatalf("hits %d/%d, want %d on one key and the overflow on the other", hi, lo, cacheWarmPerMinute)
	}
}
