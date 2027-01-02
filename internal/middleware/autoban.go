package middleware

import (
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"9router/proxy/internal/auth"
)

const (
	autoBanMaxEntries      = 1024
	autoBanBurstWindow     = 5 * time.Minute
	autoBanUnauthorizedCap = 8
	autoBanInitialDuration = 1 * time.Hour
	autoBanRepeatDuration  = 6 * time.Hour
	autoBanStrikeMemory    = 24 * time.Hour
)

// AutoBanEntry describes one currently active automatic temporary IP ban.
type AutoBanEntry struct {
	Key       string    `json:"key"`
	IP        string    `json:"ip"`
	Reason    string    `json:"reason"`
	Strikes   int       `json:"strikes"`
	BannedAt  time.Time `json:"bannedAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type autoBanRecord struct {
	key        string
	lastIP     string
	reason     string
	strikes    int
	bannedAt   time.Time
	expiresAt  time.Time
	lastStrike time.Time
	failCount  int
	windowFrom time.Time
}

// AutoBan tracks repeat unauthenticated attackers (login brute-force 429
// lockouts and 401 endpoint scanning bursts) in strictly bounded memory and
// temporarily refuses their traffic via EnforceBlockedIP.
type AutoBan struct {
	mu      sync.Mutex
	records map[string]*autoBanRecord
}

var defaultAutoBan = NewAutoBan()

// DefaultAutoBan returns the process-wide automatic temporary ban store.
func DefaultAutoBan() *AutoBan { return defaultAutoBan }

// NewAutoBan constructs an empty bounded AutoBan store.
func NewAutoBan() *AutoBan {
	return &AutoBan{records: make(map[string]*autoBanRecord)}
}

// Reset clears all auto-ban records (used by tests).
func (b *AutoBan) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.records = make(map[string]*autoBanRecord)
}

// autoBanKey normalizes an IP address for ban bucketing. Non-loopback IPv6
// addresses collapse to their /64 prefix so host-bit rotation inside a /64
// cannot evade a temporary ban. When proxy trust is configured, loopback
// addresses stay exempt (""); when proxy trust is empty, loopback collapses to
// a stable "loopback" key so brute-force/scanning bursts still trigger an
// active ban entry instead of leaving autoban inert.
func autoBanKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "unknown" {
		return ""
	}
	if raw == "loopback" {
		return "loopback"
	}
	if strings.Contains(raw, "/") {
		p, err := netip.ParsePrefix(raw)
		if err != nil {
			return ""
		}
		if p.Addr().Unmap().IsLoopback() {
			if !auth.HasTrustedProxy() {
				return "loopback"
			}
			return ""
		}
		return p.Masked().String()
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return ""
	}
	addr = addr.Unmap()
	if addr.IsLoopback() {
		if !auth.HasTrustedProxy() {
			return "loopback"
		}
		return ""
	}
	if addr.Is6() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return addr.String()
}

func (b *AutoBan) pruneLocked(now time.Time) {
	for k, r := range b.records {
		banExpired := r.expiresAt.IsZero() || !now.Before(r.expiresAt)
		windowExpired := r.windowFrom.IsZero() || now.Sub(r.windowFrom) > autoBanBurstWindow
		strikeExpired := r.lastStrike.IsZero() || now.Sub(r.lastStrike) > autoBanStrikeMemory
		if banExpired && windowExpired && strikeExpired {
			delete(b.records, k)
		}
	}
	for len(b.records) >= autoBanMaxEntries {
		// Evict only non-banned entries first so an attacker flooding 401s from
		// distinct IPs cannot evict actively banned entries.
		var oldestKey string
		var oldestTime time.Time
		for k, r := range b.records {
			if !r.expiresAt.IsZero() && now.Before(r.expiresAt) {
				continue
			}
			t := r.windowFrom
			if r.bannedAt.After(t) {
				t = r.bannedAt
			}
			if oldestKey == "" || t.Before(oldestTime) {
				oldestKey = k
				oldestTime = t
			}
		}
		if oldestKey == "" {
			// Fallback only if every single entry in the table is actively banned.
			for k, r := range b.records {
				if oldestKey == "" || r.expiresAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = r.expiresAt
				}
			}
		}
		if oldestKey == "" {
			break
		}
		delete(b.records, oldestKey)
	}
}

func (b *AutoBan) applyBanLocked(rec *autoBanRecord, ip, reason string, now time.Time) bool {
	if !rec.expiresAt.IsZero() && now.Before(rec.expiresAt) {
		return false // already actively banned
	}
	if !rec.lastStrike.IsZero() && now.Sub(rec.lastStrike) > autoBanStrikeMemory {
		rec.strikes = 0
	}
	rec.strikes++
	rec.lastIP = ip
	rec.reason = reason
	rec.bannedAt = now
	rec.lastStrike = now
	rec.failCount = 0
	dur := autoBanInitialDuration
	if rec.strikes >= 2 {
		dur = autoBanRepeatDuration
	}
	rec.expiresAt = now.Add(dur)
	return true
}

// RecordLoginLockout immediately applies a temporary ban when a client hits a
// login brute-force lockout (429). Returns true when a new ban is enacted.
func (b *AutoBan) RecordLoginLockout(ip string, now time.Time) bool {
	key := autoBanKey(ip)
	if key == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneLocked(now)
	rec, ok := b.records[key]
	if !ok {
		rec = &autoBanRecord{key: key}
		b.records[key] = rec
	}
	return b.applyBanLocked(rec, ip, "login brute-force lockout", now)
}

// RecordUnauthorized counts unauthorized 401 hits on protected backend routes
// and enacts a temporary ban once a client reaches autoBanUnauthorizedCap
// within autoBanBurstWindow. Returns true when a new ban is enacted.
func (b *AutoBan) RecordUnauthorized(ip string, now time.Time) bool {
	key := autoBanKey(ip)
	if key == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneLocked(now)
	rec, ok := b.records[key]
	if !ok {
		rec = &autoBanRecord{key: key, windowFrom: now}
		b.records[key] = rec
	}
	if !rec.expiresAt.IsZero() && now.Before(rec.expiresAt) {
		return false
	}
	if rec.windowFrom.IsZero() || now.Sub(rec.windowFrom) > autoBanBurstWindow {
		rec.windowFrom = now
		rec.failCount = 0
	}
	rec.lastIP = ip
	rec.failCount++
	if rec.failCount >= autoBanUnauthorizedCap {
		return b.applyBanLocked(rec, ip, "repeated unauthorized endpoint scanning", now)
	}
	return false
}

// Lookup returns the active temporary ban entry for ip (or its IPv6 /64 prefix).
func (b *AutoBan) Lookup(ip string, now time.Time) (AutoBanEntry, bool) {
	key := autoBanKey(ip)
	if key == "" {
		return AutoBanEntry{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.records[key]
	if !ok || rec.expiresAt.IsZero() || !now.Before(rec.expiresAt) {
		return AutoBanEntry{}, false
	}
	return AutoBanEntry{
		Key:       rec.key,
		IP:        rec.lastIP,
		Reason:    rec.reason,
		Strikes:   rec.strikes,
		BannedAt:  rec.bannedAt.UTC(),
		ExpiresAt: rec.expiresAt.UTC(),
	}, true
}

// IsBanned reports whether ip (or its IPv6 /64 prefix) currently holds an
// active temporary ban.
func (b *AutoBan) IsBanned(ip string, now time.Time) bool {
	_, ok := b.Lookup(ip, now)
	return ok
}

// Unban lifts any active auto-ban for an IP, IPv6 /64 prefix, or "loopback".
func (b *AutoBan) Unban(raw string) bool {
	key := autoBanKey(raw)
	if key == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.records[key]; !ok {
		return false
	}
	delete(b.records, key)
	return true
}

// ClearAll lifts every active auto-ban and returns how many active bans were removed.
func (b *AutoBan) ClearAll(now time.Time) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, r := range b.records {
		if !r.expiresAt.IsZero() && now.Before(r.expiresAt) {
			n++
		}
	}
	clear(b.records)
	return n
}

// List returns all currently active auto-bans, newest first.
func (b *AutoBan) List(now time.Time) []AutoBanEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]AutoBanEntry, 0)
	for _, r := range b.records {
		if r.expiresAt.IsZero() || !now.Before(r.expiresAt) {
			continue
		}
		out = append(out, AutoBanEntry{
			Key:       r.key,
			IP:        r.lastIP,
			Reason:    r.reason,
			Strikes:   r.strikes,
			BannedAt:  r.bannedAt.UTC(),
			ExpiresAt: r.expiresAt.UTC(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].BannedAt.After(out[j].BannedAt)
	})
	return out
}
