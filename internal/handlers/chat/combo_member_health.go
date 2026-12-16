package chat

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// Adaptive member ordering. A combo member whose upstream keeps answering
// with a gateway fault (5xx, 529) is moved to the back of the order for a
// window that doubles with each consecutive fault, and is trusted again on
// its first success.
//
// The DB model lock for a gateway fault is deliberately short (30 s,
// providers.GatewayFaultModelLockSec), so one busy moment cannot bench a
// provider for minutes. That window has no memory, though: a member that
// stays broken is tried again every half minute, and each try can cost a
// slow upstream timeout (11 s per try was measured in production, hundreds
// of times in an afternoon). The streak supplies the memory the lock lacks.
//
// A demoted member is moved, never removed: when every other member fails,
// it is still tried. The state is per member entry ("prefix/model") and
// shared across combos, since an upstream that is down is down for every
// combo that lists it. It lives in memory: a restart starts fresh.

const (
	memberFaultBaseWindow = 30 * time.Second
	memberFaultMaxWindow  = 10 * time.Minute
	// A fault this long after the previous one starts a new streak.
	memberFaultStreakReset = 30 * time.Minute
	memberHealthMaxEntries = 4096
)

type memberFault struct {
	streak    int
	lastFault time.Time
	until     time.Time
}

type memberHealthStore struct {
	mu     sync.Mutex
	faults map[string]memberFault
}

// memberHealthStores holds one store per handler. Production runs a single
// handler; tests build one per case, which keeps their state apart.
var memberHealthStores sync.Map // *ChatHandler -> *memberHealthStore

func (h *ChatHandler) memberHealth() *memberHealthStore {
	if v, ok := memberHealthStores.Load(h); ok {
		return v.(*memberHealthStore)
	}
	v, _ := memberHealthStores.LoadOrStore(h, &memberHealthStore{faults: map[string]memberFault{}})
	return v.(*memberHealthStore)
}

// faultWindow is how long a member with this streak stays demoted:
// 30 s, 60 s, 120 s, ... capped at memberFaultMaxWindow.
func faultWindow(streak int) time.Duration {
	if streak <= 0 {
		return 0
	}
	w := memberFaultBaseWindow
	for i := 1; i < streak; i++ {
		w *= 2
		if w >= memberFaultMaxWindow {
			return memberFaultMaxWindow
		}
	}
	return w
}

func (s *memberHealthStore) fault(entry string, now time.Time) memberFault {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.faults[entry]
	if !f.lastFault.IsZero() && now.Sub(f.lastFault) > memberFaultStreakReset {
		f.streak = 0
	}
	f.streak++
	f.lastFault = now
	f.until = now.Add(faultWindow(f.streak))
	if _, ok := s.faults[entry]; !ok && len(s.faults) >= memberHealthMaxEntries {
		s.pruneLocked(now)
	}
	s.faults[entry] = f
	return f
}

func (s *memberHealthStore) ok(entry string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.faults, entry)
}

// pruneLocked drops entries whose streak has expired; failing that, it
// clears the store rather than grow it.
func (s *memberHealthStore) pruneLocked(now time.Time) {
	for k, f := range s.faults {
		if now.Sub(f.lastFault) > memberFaultStreakReset {
			delete(s.faults, k)
		}
	}
	if len(s.faults) >= memberHealthMaxEntries {
		s.faults = map[string]memberFault{}
	}
}

// demote moves members still inside their fault window to the back, keeping
// the relative order of both groups.
func (s *memberHealthStore) demote(models []string, now time.Time) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.faults) == 0 || len(models) < 2 {
		return models
	}
	healthy := make([]string, 0, len(models))
	var faulty []string
	for _, m := range models {
		if f, ok := s.faults[m]; ok && f.until.After(now) {
			faulty = append(faulty, m)
			continue
		}
		healthy = append(healthy, m)
	}
	if len(faulty) == 0 || len(healthy) == 0 {
		return models
	}
	return append(healthy, faulty...)
}

// demoteFaultyMembers is the ordering step the combo loops call.
func (h *ChatHandler) demoteFaultyMembers(models []string) []string {
	return h.memberHealth().demote(models, time.Now())
}

// comboAttemptMark is the attempt count before a member is tried, so the
// member's outcome reads only its own attempts.
func comboAttemptMark(ctx context.Context) int {
	return len(FallbackAttemptRecorderFrom(ctx).Snapshot())
}

// noteComboMemberOutcome folds one member's attempts into its health. A
// success clears the streak. A member whose every attempt was a gateway
// fault extends it. Anything else (a skipped member, a 4xx, a rate limit, a
// client cancel) leaves it alone: those have their own handling and say
// nothing about the upstream being down.
func (h *ChatHandler) noteComboMemberOutcome(ctx context.Context, entry string, mark int, success bool) {
	if entry == "" {
		return
	}
	if success {
		h.memberHealth().ok(entry)
		return
	}
	if ctx.Err() != nil {
		return
	}
	attempts := FallbackAttemptRecorderFrom(ctx).Snapshot()
	if mark >= len(attempts) {
		return
	}
	for _, a := range attempts[mark:] {
		if !isMemberFaultStatus(a.StatusCode) {
			return
		}
	}
	h.memberHealth().fault(entry, time.Now())
}

func isGatewayFaultStatus(code int) bool {
	return (code >= http.StatusInternalServerError && code <= http.StatusGatewayTimeout) || code == 529
}

// isMemberFaultStatus extends member demotion to rate-limited and dead-model
// members: a member that keeps answering 429 or 404/410 is as cold-cache
// wasting as a gateway-faulting one, so it moves behind healthy members faster.
func isMemberFaultStatus(code int) bool {
	return isGatewayFaultStatus(code) ||
		code == http.StatusTooManyRequests ||
		code == http.StatusNotFound ||
		code == http.StatusGone
}
