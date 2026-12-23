package chat

import (
	"slices"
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

type cacheWarmTracker struct {
	mu   sync.Mutex
	uses map[string][]time.Time
}

var cacheWarm = &cacheWarmTracker{uses: make(map[string][]time.Time)}

func cacheWarmKey(connID, model string) string { return connID + "\x00" + model }

func (t *cacheWarmTracker) note(connID, model string, now time.Time) {
	if connID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.uses) >= cacheWarmMaxKeys {
		for k, u := range t.uses {
			if now.Sub(u[len(u)-1]) > cacheWarmWindow {
				delete(t.uses, k)
			}
		}
	}
	key := cacheWarmKey(connID, model)
	kept := slices.DeleteFunc(t.uses[key], func(u time.Time) bool { return now.Sub(u) > time.Minute })
	t.uses[key] = append(kept, now)
}

// state reports the key's last use for the model and its uses this minute.
func (t *cacheWarmTracker) state(connID, model string, now time.Time) (last time.Time, perMinute int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	uses := t.uses[cacheWarmKey(connID, model)]
	for _, u := range uses {
		if now.Sub(u) <= time.Minute {
			perMinute++
		}
	}
	if len(uses) > 0 {
		last = uses[len(uses)-1]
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
