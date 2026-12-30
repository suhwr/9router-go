package keikey

import (
	"sync"
	"testing"
	"time"

	"9router/proxy/internal/models"
)

func TestCache_SetIfGenPreventsRevocationRace(t *testing.T) {
	c := NewCache(60*time.Second, 16)
	lookup := LookupHash("sk-race-test-key-123456")
	keyObj := &models.APIKey{ID: "key-race-1", IsActive: 1}

	genBefore := c.Gen()
	// Simulate admin revoking the key while Argon2id verification is in-flight.
	c.InvalidateByID("key-race-1")
	if c.Gen() == genBefore {
		t.Fatal("InvalidateByID must increment cache generation")
	}
	if stored := c.SetIfGen(lookup, keyObj, genBefore); stored {
		t.Fatal("SetIfGen stored revoked key despite generation change")
	}
	if _, ok := c.Get(lookup); ok {
		t.Fatal("revoked key unexpectedly appeared in cache")
	}

	// Same check for Clear().
	gen2 := c.Gen()
	c.Clear()
	if stored := c.SetIfGen(lookup, keyObj, gen2); stored {
		t.Fatal("SetIfGen stored key after Clear()")
	}

	// Normal path: unchanged generation succeeds.
	gen3 := c.Gen()
	if stored := c.SetIfGen(lookup, keyObj, gen3); !stored {
		t.Fatal("SetIfGen failed when generation was unchanged")
	}
	if got, ok := c.Get(lookup); !ok || got.(*models.APIKey).ID != "key-race-1" {
		t.Fatalf("Get() = (%v, %v), want key-race-1", got, ok)
	}
}

func TestCache_ConcurrentReadWriteAndInvalidate(t *testing.T) {
	c := NewCache(60*time.Second, 64)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				h := LookupHash("sk-concurrent-key")
				gen := c.Gen()
				c.SetIfGen(h, &models.APIKey{ID: "k-conc", IsActive: 1}, gen)
				_, _ = c.Get(h)
				if j%17 == 0 {
					c.InvalidateByID("k-conc")
				}
				if j%53 == 0 {
					c.Clear()
				}
			}
		}(i)
	}
	wg.Wait()
}
