package chat

import (
	"sync"
	"testing"
	"time"
)

func TestCacheWarmShardedTracker_AccuracyAndConcurrency(t *testing.T) {
	tr := newShardedCacheWarmTracker()
	base := time.Now().Truncate(time.Second)

	for i := 0; i < 5; i++ {
		tr.note("c1", "gpt-4o", base.Add(time.Duration(i)*time.Second))
	}
	last, perMin := tr.state("c1", "gpt-4o", base.Add(10*time.Second))
	if perMin != 5 {
		t.Fatalf("perMin = %d, want 5", perMin)
	}
	if !last.Equal(base.Add(4 * time.Second)) {
		t.Fatalf("last = %v, want %v", last, base.Add(4*time.Second))
	}
	if !tr.isWarm("c1", "gpt-4o", base.Add(10*time.Second)) {
		t.Fatal("expected c1 to be warm")
	}
	// After 65s, perMin must expire to 0, while still inside 2m warmth window.
	_, perMinAfter := tr.state("c1", "gpt-4o", base.Add(65*time.Second))
	if perMinAfter != 0 {
		t.Fatalf("perMin after 65s = %d, want 0", perMinAfter)
	}

	// Hammer concurrently under -race across many goroutines.
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				now := base.Add(time.Duration(j%30) * time.Second)
				tr.note("c-hot", "model-hot", now)
				if j%20 == 0 {
					_, _ = tr.state("c-hot", "model-hot", now)
				}
			}
		}(g)
	}
	wg.Wait()
}
