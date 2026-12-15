package db

import (
	"context"
	json "encoding/json/v2"
	"testing"
	"time"
)

func createRateLimitTestConn(t *testing.T, repo *Repo, connID, data string) {
	t.Helper()
	if _, err := repo.RawDB().Exec(
		`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt)
		 VALUES (?, 'requesty', 'apikey', ?, 1, 1, ?, '2026-12-15T00:00:00Z', '2026-12-15T00:00:00Z')`,
		connID, connID, data); err != nil {
		t.Fatalf("insert %s: %v", connID, err)
	}
}

func TestConnectionRateLimitPolicyFields(t *testing.T) {
	repo, cleanup := setupHealthConnTestDB(t)
	defer cleanup()
	createRateLimitTestConn(t, repo, "c1", `{"apiKey":"sk-x","rateLimitMode":"model","rateLimitMaxCooldownSec":45}`)

	conn, err := repo.GetProviderConnectionByID("c1")
	if err != nil || conn == nil {
		t.Fatalf("read connection: %v", err)
	}
	if got := ConnectionRateLimitMode(conn.Data); got != "model" {
		t.Errorf("ConnectionRateLimitMode = %q, want model", got)
	}
	if got := ConnectionRateLimitMaxCooldownSec(conn.Data); got != 45 {
		t.Errorf("ConnectionRateLimitMaxCooldownSec = %d, want 45", got)
	}

	for name, raw := range map[string]string{
		"empty":          ``,
		"malformed json": `{`,
		"missing":        `{"apiKey":"sk-x"}`,
		"bad max type":   `{"rateLimitMaxCooldownSec":"ten"}`,
		"negative max":   `{"rateLimitMaxCooldownSec":-5}`,
	} {
		t.Run(name, func(t *testing.T) {
			if got := ConnectionRateLimitMaxCooldownSec(raw); got != 0 {
				t.Errorf("ConnectionRateLimitMaxCooldownSec(%q) = %d, want 0", raw, got)
			}
		})
	}
}

// A model-scoped lock must not move the shared connection backoffLevel, so a
// 429 on model A cannot inflate model B's retry window.
func TestLockConnectionModelScopedKeepsSharedBackoff(t *testing.T) {
	repo, cleanup := setupHealthConnTestDB(t)
	defer cleanup()
	createRateLimitTestConn(t, repo, "c1", `{"apiKey":"sk-x"}`)

	if err := repo.LockConnectionModelScoped(context.Background(), "c1", "model-a", 45, 3); err != nil {
		t.Fatalf("LockConnectionModelScoped: %v", err)
	}
	if got := repo.GetConnectionModelBackoffLevel(context.Background(), "c1", "model-a"); got != 3 {
		t.Errorf("model backoff = %d, want 3", got)
	}
	if got := repo.GetConnectionModelBackoffLevel(context.Background(), "c1", "model-b"); got != 0 {
		t.Errorf("sibling model backoff = %d, want 0", got)
	}
	if got := repo.GetConnectionBackoffLevel(context.Background(), "c1"); got != 0 {
		t.Errorf("shared backoffLevel = %d, want 0 (model lock must not touch it)", got)
	}
	locked, err := repo.IsConnectionModelLocked(context.Background(), "c1", "model-a")
	if err != nil || !locked {
		t.Errorf("IsConnectionModelLocked(model-a) = %v, %v; want true", locked, err)
	}

	if err := repo.UnlockConnectionModel(context.Background(), "c1", "model-a"); err != nil {
		t.Fatalf("UnlockConnectionModel: %v", err)
	}
	if got := repo.GetConnectionModelBackoffLevel(context.Background(), "c1", "model-a"); got != 0 {
		t.Errorf("model backoff after unlock = %d, want 0", got)
	}

	if err := repo.LockConnectionModelScoped(context.Background(), "c1", "model-a", 45, 2); err != nil {
		t.Fatalf("relock: %v", err)
	}
	if err := repo.ClearConnectionModelLocks(context.Background(), "c1"); err != nil {
		t.Fatalf("ClearConnectionModelLocks: %v", err)
	}
	conn, _ := repo.GetProviderConnectionByID("c1")
	var raw map[string]any
	_ = json.Unmarshal([]byte(conn.Data), &raw)
	if v, ok := raw["modelBackoff_model-a"]; ok && v != nil {
		t.Errorf("modelBackoff_model-a = %v after clear, want absent/null", v)
	}
}

func TestLockConnectionModelScopedLockDuration(t *testing.T) {
	repo, cleanup := setupHealthConnTestDB(t)
	defer cleanup()
	createRateLimitTestConn(t, repo, "c1", `{"apiKey":"sk-x"}`)
	start := time.Now()
	if err := repo.LockConnectionModelScoped(context.Background(), "c1", "m", 10, 1); err != nil {
		t.Fatalf("lock: %v", err)
	}
	conn, _ := repo.GetProviderConnectionByID("c1")
	var raw map[string]any
	_ = json.Unmarshal([]byte(conn.Data), &raw)
	until, ok := raw["modelLock_m"].(string)
	if !ok {
		t.Fatalf("modelLock_m missing: %v", raw)
	}
	ts, err := time.Parse(time.RFC3339, until)
	if err != nil {
		t.Fatalf("parse lock: %v", err)
	}
	if d := ts.Sub(start); d < 8*time.Second || d > 12*time.Second {
		t.Errorf("lock duration = %v, want about 10s", d)
	}
}
