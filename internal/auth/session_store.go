package auth

import (
	"strconv"
	"sync"
	"time"

	"9router/proxy/internal/db"
	"9router/proxy/internal/log"
)

const (
	revokedSessionsScope = "revokedSessions"
	// sessionStateMaxAge bounds how long a running gateway keeps honouring
	// sessions after another process reset the password or ended them.
	sessionStateMaxAge = 5 * time.Second
	// foreverRevoked outlives any cookie of a session that never expires.
	foreverRevoked = 10 * 365 * 24 * time.Hour
)

// sessionState remembers which database holds the revocation state and when it
// was last read.
var sessionState struct {
	mu     sync.Mutex
	repo   *db.Repo
	readAt time.Time
}

// LoadSessionEpoch installs the revocation state stored in repo and keeps
// following it from then on. A settings row it cannot read leaves the current
// state in place.
func LoadSessionEpoch(repo *db.Repo) {
	if repo == nil {
		return
	}
	sessionState.mu.Lock()
	sessionState.repo = repo
	sessionState.mu.Unlock()
	readSessionState(repo)
}

func refreshSessionState() {
	sessionState.mu.Lock()
	repo := sessionState.repo
	if repo == nil || time.Since(sessionState.readAt) < sessionStateMaxAge {
		sessionState.mu.Unlock()
		return
	}
	// Claimed before the read, so concurrent requests do not all query.
	sessionState.readAt = time.Now()
	sessionState.mu.Unlock()
	readSessionState(repo)
}

func markSessionStateFresh() {
	sessionState.mu.Lock()
	sessionState.readAt = time.Now()
	sessionState.mu.Unlock()
}

func readSessionState(repo *db.Repo) {
	if raw, err := repo.GetSettingsRaw(); err == nil && raw != nil {
		hash, _ := raw["password"].(string)
		SetSessionEpoch(SessionTokenVersion(raw), PasswordFingerprint(hash))
	}
	stored, err := repo.GetKVScope(revokedSessionsScope)
	if err != nil {
		return
	}
	now := time.Now().Unix()
	for key, value := range stored {
		exp, err := strconv.ParseInt(value, 10, 64)
		if err != nil || exp <= now {
			_ = repo.DeleteKV(revokedSessionsScope, key)
			continue
		}
		rememberRevokedToken(key, exp)
	}
}

func persistRevokedToken(key string, exp int64) {
	sessionState.mu.Lock()
	repo := sessionState.repo
	sessionState.mu.Unlock()
	if repo == nil {
		return
	}
	if err := repo.SetKV(revokedSessionsScope, key, strconv.FormatInt(exp, 10)); err != nil {
		log.Warn("auth", "logout is not stored; it ends when the gateway restarts", "error", err)
	}
}
