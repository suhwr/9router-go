package chat

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"9router/proxy/internal/db"
)

const (
	undatedPauseBody = `{"error":{"code":"request_blocked","message":"this model is temporarily unavailable for this account after a blocked request. this request was not billed. other models still work."}}`
	limitedBody      = `{"error":{"code":"rate_limit_exceeded","message":"rate limit exceeded","type":"rate_limit_error"}}`
	noImagesBody     = `{"error":{"code":"bad_request","message":"model solar-mini-4-5:free does not accept images","param":null,"type":"bad_request"}}`
)

type countedUpstream struct {
	*httptest.Server
	calls int
}

func newCountedUpstream(t *testing.T, status int, body string) *countedUpstream {
	t.Helper()
	u := &countedUpstream{}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		u.calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(u.Close)
	return u
}

func postCombo(h *ChatHandler, endpoint, model string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	body := `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}],"max_tokens":64,"stream":false}`
	if endpoint == "messages" {
		h.HandleMessages(rec, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body)))
	} else {
		h.HandleChatCompletions(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
	}
	return rec
}

func modelLock(t *testing.T, repo *db.Repo, connID, provider, model string) time.Duration {
	t.Helper()
	conns, err := repo.GetProviderConnections(provider, true)
	if err != nil {
		t.Fatalf("read connections: %v", err)
	}
	for _, c := range conns {
		if c.ID == connID {
			until, locked := connectionModelLockUntil(c, provider, model)
			if !locked {
				return 0
			}
			return time.Until(until)
		}
	}
	t.Fatalf("connection %s not found", connID)
	return 0
}

// A provider that paused one model for the account must not be asked again on
// every turn, and its 400 must not be reported as the client's mistake while
// the other member is only rate-limited.
func TestComboParksModelPausedForAccount(t *testing.T) {
	until := time.Now().UTC().Add(5 * 24 * time.Hour)
	datedBody := `{"error":{"code":"request_blocked","message":"This model is paused for your account until ` +
		until.Format("2 Jan 2006, 15:04") + ` UTC because of a blocked request. Other models work now."}}`

	for _, endpoint := range []string{"chat", "messages"} {
		for _, tt := range []struct {
			name, body string
			min, max   time.Duration
		}{
			{"undated", undatedPauseBody, 10 * time.Minute, 20 * time.Minute},
			{"dated", datedBody, 5*24*time.Hour - 2*time.Minute, 5*24*time.Hour + time.Minute},
		} {
			t.Run(endpoint+"/"+tt.name, func(t *testing.T) {
				paused := newCountedUpstream(t, http.StatusBadRequest, tt.body)
				limited := newCountedUpstream(t, http.StatusTooManyRequests, limitedBody)
				repo := seedComboWithTwoUpstreams(t, "combo-pause", paused.URL, limited.URL, "pause-combo")
				h := NewChatHandler(repo)

				rec := postCombo(h, endpoint, "pause-combo")
				if rec.Code != http.StatusTooManyRequests && rec.Code != http.StatusServiceUnavailable {
					t.Fatalf("status = %d, want a retryable 429/503; body: %s", rec.Code, rec.Body.String())
				}
				if limited.calls != 1 {
					t.Errorf("second member received %d requests, want 1", limited.calls)
				}
				if got := modelLock(t, repo, "mock-a", "deepseek", "deepseek-chat"); got < tt.min || got > tt.max {
					t.Errorf("model lock = %s, want between %s and %s", got, tt.min, tt.max)
				}
				if got := modelLock(t, repo, "mock-a", "deepseek", "deepseek-reasoner"); got != 0 {
					t.Errorf("sibling model locked for %s, want it to stay available", got)
				}

				postCombo(h, endpoint, "pause-combo")
				if paused.calls != 1 {
					t.Errorf("paused member received %d requests over two turns, want 1", paused.calls)
				}
			})
		}
	}
}

// With nothing else to serve the turn, the caller learns when the pause ends.
func TestDirectModelPausedForAccountIsRetryable(t *testing.T) {
	until := time.Now().UTC().Add(48 * time.Hour)
	paused := newCountedUpstream(t, http.StatusBadRequest,
		`{"error":{"code":"request_blocked","message":"This model is paused for your account until `+until.Format("2 Jan 2006, 15:04")+` UTC."}}`)
	repo := seedComboWithTwoUpstreams(t, "combo-direct", paused.URL, paused.URL, "unused-combo")

	rec := postCombo(NewChatHandler(repo), "chat", "deepseek/deepseek-chat")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "paused for your account") {
		t.Errorf("body = %s, want the provider's own reason", rec.Body.String())
	}
	if got := modelLock(t, repo, "mock-a", "deepseek", "deepseek-chat"); got < 47*time.Hour {
		t.Errorf("model lock = %s, want about 48h", got)
	}
}

// One member that cannot take the request says nothing about the others: when
// another member is merely busy, the client has to hear "try again".
func TestComboMemberLimitDoesNotHideBusyMember(t *testing.T) {
	for _, endpoint := range []string{"chat", "messages"} {
		for _, tt := range []struct {
			name                 string
			firstCode            int
			firstBody            string
			secondCode, wantCode int
			secondBody           string
		}{
			{"no images then rate limited", 400, noImagesBody, 429, 429, limitedBody},
			{"rate limited then no images", 429, limitedBody, 400, 429, noImagesBody},
			{"body too large then rate limited", 413, `{"error":{"message":"length limit exceeded"}}`, 429, 429, limitedBody},
			{"every member refuses images", 400, noImagesBody, 400, 400, noImagesBody},
			{"bad parameter still wins", 400, `{"error":{"message":"custom param rejected","code":"bad_param"}}`, 429, 400, limitedBody},
		} {
			t.Run(endpoint+"/"+tt.name, func(t *testing.T) {
				first := newCountedUpstream(t, tt.firstCode, tt.firstBody)
				second := newCountedUpstream(t, tt.secondCode, tt.secondBody)
				repo := seedComboWithTwoUpstreams(t, "combo-limit", first.URL, second.URL, "limit-combo")
				if rec := postCombo(NewChatHandler(repo), endpoint, "limit-combo"); rec.Code != tt.wantCode {
					t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.wantCode, rec.Body.String())
				}
			})
		}
	}
}

// A member skipped because it is already locked is busy too, even though no
// request reached it this turn.
func TestComboMemberLimitDoesNotHideLockedMember(t *testing.T) {
	noImages := newCountedUpstream(t, http.StatusBadRequest, noImagesBody)
	idle := newCountedUpstream(t, http.StatusOK, `{}`)
	repo := seedComboWithTwoUpstreams(t, "combo-locked", noImages.URL, idle.URL, "locked-combo")
	if err := repo.LockConnectionModel(t.Context(), "mock-b", canonicalLockModel("groq", "qwen3-32b"), 300, 0); err != nil {
		t.Fatal(err)
	}
	rec := postCombo(NewChatHandler(repo), "chat", "locked-combo")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 (Retry-After %s); body: %s", rec.Code, strconv.Quote(rec.Header().Get("Retry-After")), rec.Body.String())
	}
	if idle.calls != 0 {
		t.Errorf("locked member received %d requests, want 0", idle.calls)
	}
}
