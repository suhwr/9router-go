package chat

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// comboResponseTimeout serializes timeout expiry with response commitment. A
// canceled candidate can never write into the next candidate's response. Once
// committed, the timer is disarmed without canceling the live upstream stream.
type comboResponseTimeout struct {
	http.ResponseWriter
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	timer     *time.Timer
	committed bool
	expired   bool
	header    http.Header
}

func newComboResponseTimeout(ctx context.Context, w http.ResponseWriter, timeout time.Duration) *comboResponseTimeout {
	ctx, cancel := context.WithCancel(ctx)
	t := &comboResponseTimeout{ResponseWriter: w, ctx: ctx, cancel: cancel, header: make(http.Header)}
	t.timer = time.AfterFunc(timeout, t.expire)
	return t
}

func (t *comboResponseTimeout) expire() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.committed {
		t.expired = true
		t.cancel()
	}
}

func (t *comboResponseTimeout) Header() http.Header {
	return t.header
}

func (t *comboResponseTimeout) commitLocked() bool {
	if t.expired {
		return false
	}
	if !t.committed {
		for key, values := range t.header {
			t.ResponseWriter.Header()[key] = values
		}
	}
	t.committed = true
	t.timer.Stop()
	return true
}

func (t *comboResponseTimeout) WriteHeader(code int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.commitLocked() {
		t.ResponseWriter.WriteHeader(code)
	}
}

func (t *comboResponseTimeout) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.commitLocked() {
		return 0, context.DeadlineExceeded
	}
	if t.ResponseWriter.Header().Get("Content-Type") == "" {
		t.ResponseWriter.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	return t.ResponseWriter.Write(b)
}

func (t *comboResponseTimeout) Flush() {
	t.mu.Lock()
	defer t.mu.Unlock()
	// Flush alone is not usable output and must not disarm the timer.
	if t.committed {
		if f, ok := t.ResponseWriter.(http.Flusher); ok {
			f.Flush()
		}
	}
}

func (t *comboResponseTimeout) finish() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.timer.Stop()
	t.cancel()
	return t.expired
}

func (t *comboResponseTimeout) disarm() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.expired {
		return false
	}
	t.timer.Stop()
	return true
}

func (t *comboResponseTimeout) timedOut() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.expired
}

// comboFirstResponseWindow bounds a streaming member's wait for its first byte
// while another member is still behind it.
var comboFirstResponseWindow = 60 * time.Second

// comboWholeAnswerWindow is the same bound for a non-streaming member, whose
// answer arrives whole, so it covers the full generation. Under 0.1% of
// successful answers took longer, while a hung model used up the client's own
// deadline before the next member was ever tried.
var comboWholeAnswerWindow = 60 * time.Second

// comboMemberWindow is the wait one member gets: the operator's own timeout
// for the combo, or the default for the response shape.
func comboMemberWindow(configured time.Duration, isStream bool) time.Duration {
	switch {
	case configured > 0:
		return configured
	case isStream:
		return comboFirstResponseWindow
	default:
		return comboWholeAnswerWindow
	}
}

// comboDefaultTimeoutGrace benches a silent member when the operator set no
// timeout for the combo, so one hung model costs one request and not every
// request routed to it.
const comboDefaultTimeoutGrace = 5 * time.Minute

// comboHangupBenchAfter is how long a member must stay silent before the
// client hanging up counts against it. A shorter wait is the user's own cancel.
var comboHangupBenchAfter = 45 * time.Second

func (h *ChatHandler) comboTimeoutPolicy(ctx context.Context, comboName string) (timeout, grace time.Duration) {
	settings := h.settingsForRequest(ctx)
	if settings == nil {
		return 0, comboDefaultTimeoutGrace
	}
	cfg := settings.ComboStrategies[comboName]
	if cfg.FirstTokenTimeoutMs <= 0 {
		return 0, comboDefaultTimeoutGrace
	}
	return time.Duration(cfg.FirstTokenTimeoutMs) * time.Millisecond,
		time.Duration(cfg.FirstTokenGrace()) * time.Millisecond
}

func comboBenchKey(comboName, entry string) string {
	return comboName + "\x00" + entry
}

func (h *ChatHandler) benchTimedOutModel(comboName, entry string, grace time.Duration) {
	if grace <= 0 {
		return
	}
	now := time.Now()
	h.timeoutBenchMu.Lock()
	defer h.timeoutBenchMu.Unlock()
	if h.timeoutBench == nil {
		h.timeoutBench = make(map[string]time.Time)
	}
	for k, until := range h.timeoutBench {
		if !until.After(now) {
			delete(h.timeoutBench, k)
		}
	}
	h.timeoutBench[comboBenchKey(comboName, entry)] = now.Add(grace)
}

func (h *ChatHandler) withoutBenchedModels(comboName string, models []string, grace time.Duration) []string {
	if grace <= 0 {
		return models
	}
	now := time.Now()
	h.timeoutBenchMu.Lock()
	defer h.timeoutBenchMu.Unlock()
	if len(h.timeoutBench) == 0 {
		return models
	}
	kept := make([]string, 0, len(models))
	for _, m := range models {
		if until, ok := h.timeoutBench[comboBenchKey(comboName, m)]; ok && until.After(now) {
			continue
		}
		kept = append(kept, m)
	}
	if len(kept) == 0 {
		return models
	}
	return kept
}

func comboTimeoutError() *upstreamError {
	return &upstreamError{StatusCode: http.StatusGatewayTimeout, Body: []byte(`{"error":{"message":"model response timeout","type":"timeout_error","code":504}}`)}
}
