package chat

import (
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"9router/proxy/internal/models"
	"9router/proxy/internal/providers"
)

// Cache-warm rotation keeps traffic on the keys that served a model most
// recently. Prompt caches live per key and go cold within minutes: on Gemini a
// key idle for under two minutes hit its cache on 80% of requests, a key idle
// for longer on about 30%. Round-robin over many keys keeps them all cold.
const (
	cacheWarmWindow = 2 * time.Minute
	// cacheWarmPerMinute is the load one key takes before the next one warms
	// up. It stays under the 15 requests a minute of the free Gemini tier.
	cacheWarmPerMinute = 8
	cacheWarmMaxKeys   = 4096
)

func isCacheWarmStrategy(strategy string) bool {
	switch strings.ToLower(strings.TrimSpace(strategy)) {
	case "cache-warm", "cachewarm":
		return true
	default:
		return false
	}
}

const (
	cacheWarmShards  = 64
	cacheWarmBuckets = 64
)

type cacheWarmBucket struct {
	sec   int64
	count int
}

type cacheWarmEntry struct {
	last    time.Time
	buckets [cacheWarmBuckets]cacheWarmBucket
}

type cacheWarmShard struct {
	mu      sync.Mutex
	entries map[string]*cacheWarmEntry
}

type cacheWarmTracker struct {
	mu     sync.Mutex
	uses   map[string][]time.Time
	shards *[cacheWarmShards]cacheWarmShard
}

func newShardedCacheWarmTracker() *cacheWarmTracker {
	var shards [cacheWarmShards]cacheWarmShard
	for i := range shards {
		shards[i].entries = make(map[string]*cacheWarmEntry, 16)
	}
	return &cacheWarmTracker{shards: &shards}
}

var cacheWarm = newShardedCacheWarmTracker()

func cacheWarmKey(connID, model string) string { return connID + "\x00" + model }

func cacheWarmShardIndex(connID, model string) uint32 {
	// FNV-1a over connID + NUL + model without allocating a combined string.
	var h uint32 = 2166136261
	for i := 0; i < len(connID); i++ {
		h ^= uint32(connID[i])
		h *= 16777619
	}
	h ^= 0
	h *= 16777619
	for i := 0; i < len(model); i++ {
		h ^= uint32(model[i])
		h *= 16777619
	}
	return h & (cacheWarmShards - 1)
}

func (t *cacheWarmTracker) note(connID, model string, now time.Time) {
	if connID == "" {
		return
	}
	if t.shards != nil {
		sh := &t.shards[cacheWarmShardIndex(connID, model)]
		key := cacheWarmKey(connID, model)
		sec := now.Unix()
		sh.mu.Lock()
		if len(sh.entries) >= cacheWarmMaxKeys/cacheWarmShards {
			for k, e := range sh.entries {
				if now.Sub(e.last) > cacheWarmWindow {
					delete(sh.entries, k)
				}
			}
		}
		e := sh.entries[key]
		if e == nil {
			e = &cacheWarmEntry{}
			sh.entries[key] = e
		}
		if now.After(e.last) {
			e.last = now
		}
		slot := &e.buckets[sec&(cacheWarmBuckets-1)]
		if slot.sec == sec {
			slot.count++
		} else {
			slot.sec = sec
			slot.count = 1
		}
		sh.mu.Unlock()
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.uses) >= cacheWarmMaxKeys {
		for k, u := range t.uses {
			if len(u) == 0 || now.Sub(u[len(u)-1]) > cacheWarmWindow {
				delete(t.uses, k)
			}
		}
	}
	key := cacheWarmKey(connID, model)
	u := t.uses[key]
	cutoff := now.Add(-time.Minute)
	if len(u) > 0 {
		if !now.Before(u[len(u)-1]) {
			if u[0].Before(cutoff) {
				idx := sort.Search(len(u), func(i int) bool { return !u[i].Before(cutoff) })
				u = u[idx:]
				if cap(u) > 64 && len(u)*2 < cap(u) {
					compacted := make([]time.Time, len(u), len(u)+16)
					copy(compacted, u)
					u = compacted
				}
			}
		} else {
			u = slices.DeleteFunc(u, func(ts time.Time) bool { return now.Sub(ts) > time.Minute })
		}
	}
	t.uses[key] = append(u, now)
}

// state reports the key's last use for the model and its uses this minute.
func (t *cacheWarmTracker) state(connID, model string, now time.Time) (last time.Time, perMinute int) {
	if t.shards != nil {
		sh := &t.shards[cacheWarmShardIndex(connID, model)]
		key := cacheWarmKey(connID, model)
		nowSec := now.Unix()
		sh.mu.Lock()
		e := sh.entries[key]
		if e != nil {
			last = e.last
			for i := range e.buckets {
				b := e.buckets[i]
				if b.count > 0 && b.sec <= nowSec && nowSec-b.sec < 60 {
					perMinute += b.count
				}
			}
		}
		sh.mu.Unlock()
		return last, perMinute
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	uses := t.uses[cacheWarmKey(connID, model)]
	n := len(uses)
	if n == 0 {
		return time.Time{}, 0
	}
	last = uses[n-1]
	cutoff := now.Add(-time.Minute)
	if !uses[0].Before(cutoff) {
		return last, n
	}
	if n > 16 && !uses[n-1].Before(uses[0]) {
		idx := sort.Search(n, func(i int) bool { return !uses[i].Before(cutoff) })
		return last, n - idx
	}
	for _, u := range uses {
		if now.Sub(u) <= time.Minute {
			perMinute++
		}
	}
	return last, perMinute
}

// isWarm reports whether the key is still worth returning to.
func (t *cacheWarmTracker) isWarm(connID, model string, now time.Time) bool {
	last, perMinute := t.state(connID, model, now)
	return !last.IsZero() && now.Sub(last) <= cacheWarmWindow && perMinute < cacheWarmPerMinute
}

// order puts the busiest key with spare capacity first, then the most recently
// used. Load leads so that one retry on another key does not move the traffic
// there. Unused keys keep their priority order behind, and full keys go last
// with the least loaded leading.
func (t *cacheWarmTracker) order(conns []*models.ProviderConnection, model string, now time.Time) []*models.ProviderConnection {
	type ranked struct {
		conn *models.ProviderConnection
		last time.Time
		load int
	}
	rows := make([]ranked, 0, len(conns))
	for _, c := range conns {
		if c == nil {
			continue
		}
		last, load := t.state(c.ID, model, now)
		rows = append(rows, ranked{c, last, load})
	}
	slices.SortStableFunc(rows, func(a, b ranked) int {
		aFull, bFull := a.load >= cacheWarmPerMinute, b.load >= cacheWarmPerMinute
		switch {
		case aFull && bFull:
			return a.load - b.load
		case aFull:
			return 1
		case bFull:
			return -1
		case a.load != b.load:
			return b.load - a.load
		default:
			return b.last.Compare(a.last)
		}
	})
	out := make([]*models.ProviderConnection, len(rows))
	for i, r := range rows {
		out[i] = r.conn
	}
	return out
}

// coldBinding reports whether a conversation should leave the key it is bound
// to: under cache-warm a cold or full key has no cache worth returning for.
// Providers that own their conversations keep the binding whatever its age.
func (h *ChatHandler) coldBinding(strategy, provider, model, connID string) bool {
	return isCacheWarmStrategy(strategy) && !providers.BindsConversations(provider) &&
		!cacheWarm.isWarm(connID, model, time.Now())
}
