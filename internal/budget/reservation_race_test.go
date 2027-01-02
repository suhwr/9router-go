package budget

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type atomicBudgetReader struct {
	spend Spend
	calls atomic.Int64
}

func (a *atomicBudgetReader) SpendForKeySince(_ context.Context, _, _ string) (Spend, error) {
	a.calls.Add(1)
	return a.spend, nil
}

func TestReservationConcurrentReserveAndSettleRace(t *testing.T) {
	const workers = 32
	const holdMicros = int64(50_000)
	raw := "sk-race-audit-key-0001"
	dim := KeyDim(raw)
	now := time.Now().UTC()
	limits := Limits{LimitMicros: 500_000, Period: PeriodMonthly, HardCutoff: true}
	reader := &atomicBudgetReader{spend: Spend{Micros: 100_000}}

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			id := Reserve([]string{dim}, holdMicros)
			_ = Check(context.Background(), reader, raw, limits, now)
			Settle(id)
			// Duplicate settle must be a safe no-op under concurrency.
			Settle(id)
		}()
	}
	wg.Wait()

	if got := HeldMicros(dim); got != 0 {
		t.Fatalf("leaked held micros after concurrent reserve/settle: got %d, want 0", got)
	}
}
