package chat

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestFaultWindow(t *testing.T) {
	tests := []struct {
		streak int
		want   time.Duration
	}{
		{0, 0},
		{1, 30 * time.Second},
		{2, time.Minute},
		{3, 2 * time.Minute},
		{5, 8 * time.Minute},
		{6, 10 * time.Minute},
		{40, 10 * time.Minute},
	}
	for _, tt := range tests {
		if got := faultWindow(tt.streak); got != tt.want {
			t.Errorf("faultWindow(%d) = %v, want %v", tt.streak, got, tt.want)
		}
	}
}

func TestMemberHealthDemote(t *testing.T) {
	s := &memberHealthStore{faults: map[string]memberFault{}}
	now := time.Now()
	models := []string{"a/x", "b/y", "c/z"}

	if got := s.demote(models, now); !slices.Equal(got, models) {
		t.Fatalf("no faults reordered %v", got)
	}

	s.fault("a/x", now)
	if got := s.demote(models, now); !slices.Equal(got, []string{"b/y", "c/z", "a/x"}) {
		t.Fatalf("faulty member not moved back: %v", got)
	}
	// The window is over: the member leads again.
	if got := s.demote(models, now.Add(31*time.Second)); !slices.Equal(got, models) {
		t.Fatalf("expired window still demotes: %v", got)
	}

	// A second consecutive fault doubles the window.
	f := s.fault("a/x", now.Add(40*time.Second))
	if f.streak != 2 || f.until.Sub(now.Add(40*time.Second)) != time.Minute {
		t.Fatalf("streak %d window %v, want 2 and 1m", f.streak, f.until.Sub(now.Add(40*time.Second)))
	}

	// A fault long after the last one starts a fresh streak.
	f = s.fault("a/x", now.Add(2*time.Hour))
	if f.streak != 1 {
		t.Fatalf("stale streak continued: %d", f.streak)
	}

	// A success clears it.
	s.ok("a/x")
	if got := s.demote(models, now.Add(2*time.Hour)); !slices.Equal(got, models) {
		t.Fatalf("success did not clear the demotion: %v", got)
	}

	// Every member faulty: the order is kept, nothing is dropped.
	for _, m := range models {
		s.fault(m, now)
	}
	if got := s.demote(models, now); !slices.Equal(got, models) {
		t.Fatalf("all-faulty order changed: %v", got)
	}
}

func TestNoteComboMemberOutcome(t *testing.T) {
	h := &ChatHandler{}

	attempt := func(ctx context.Context, status int) {
		RecordAttemptFromContext(ctx, "conn", "acct", "prov", "model", status, errors.New("upstream"), 10)
	}

	t.Run("gateway faults extend the streak", func(t *testing.T) {
		ctx := WithFallbackAttemptRecorder(context.Background(), NewFallbackAttemptRecorder())
		mark := comboAttemptMark(ctx)
		attempt(ctx, 502)
		attempt(ctx, 503)
		h.noteComboMemberOutcome(ctx, "p/busy", mark, false)
		if got := h.demoteFaultyMembers([]string{"p/busy", "p/ok"}); got[0] != "p/ok" {
			t.Fatalf("faulted member still leads: %v", got)
		}
	})

	t.Run("rate limit and dead model are demoted faster", func(t *testing.T) {
		ctx := WithFallbackAttemptRecorder(context.Background(), NewFallbackAttemptRecorder())
		mark := comboAttemptMark(ctx)
		attempt(ctx, 429)
		h.noteComboMemberOutcome(ctx, "p/limited", mark, false)
		if got := h.demoteFaultyMembers([]string{"p/limited", "p/ok"}); got[0] != "p/ok" {
			t.Fatalf("rate-limited member was not demoted: %v", got)
		}
		ctx2 := WithFallbackAttemptRecorder(context.Background(), NewFallbackAttemptRecorder())
		mark2 := comboAttemptMark(ctx2)
		attempt2 := func(status int) {
			RecordAttemptFromContext(ctx2, "conn", "acct", "prov", "dead-model", status, errors.New("upstream"), 10)
		}
		attempt2(410)
		h.noteComboMemberOutcome(ctx2, "p/dead-model", mark2, false)
		if got := h.demoteFaultyMembers([]string{"p/dead-model", "p/ok"}); got[0] != "p/ok" {
			t.Fatalf("dead model member was not demoted: %v", got)
		}
	})
	t.Run("request-scoped 4xx is not a member fault", func(t *testing.T) {
		ctx := WithFallbackAttemptRecorder(context.Background(), NewFallbackAttemptRecorder())
		mark := comboAttemptMark(ctx)
		attempt(ctx, 400)
		h.noteComboMemberOutcome(ctx, "p/badreq", mark, false)
		if got := h.demoteFaultyMembers([]string{"p/badreq", "p/ok"}); got[0] != "p/badreq" {
			t.Fatalf("400 request-scoped member was demoted: %v", got)
		}
	})

	t.Run("a member that was never tried is left alone", func(t *testing.T) {
		ctx := WithFallbackAttemptRecorder(context.Background(), NewFallbackAttemptRecorder())
		attempt(ctx, 502) // belongs to the previous member
		mark := comboAttemptMark(ctx)
		h.noteComboMemberOutcome(ctx, "p/skipped", mark, false)
		if got := h.demoteFaultyMembers([]string{"p/skipped", "p/ok"}); got[0] != "p/skipped" {
			t.Fatalf("skipped member inherited a fault: %v", got)
		}
	})

	t.Run("success clears the streak", func(t *testing.T) {
		ctx := WithFallbackAttemptRecorder(context.Background(), NewFallbackAttemptRecorder())
		h.noteComboMemberOutcome(ctx, "p/busy", comboAttemptMark(ctx), true)
		if got := h.demoteFaultyMembers([]string{"p/busy", "p/ok"}); got[0] != "p/busy" {
			t.Fatalf("recovered member still demoted: %v", got)
		}
	})
}
