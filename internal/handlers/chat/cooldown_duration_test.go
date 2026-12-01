package chat

import (
	"context"
	json "encoding/json/v2"
	"net/http"
	"testing"
	"time"

	"9router/proxy/internal/db"
	"9router/proxy/internal/providers"
)

// modelLockRemaining reads how long a connection's model lock has left.
func modelLockRemaining(t *testing.T, raw, model string) time.Duration {
	t.Helper()
	var data map[string]any
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		t.Fatalf("decode connection data: %v", err)
	}
	until, _ := data["modelLock_"+model].(string)
	if until == "" {
		return 0
	}
	ts, err := time.Parse(time.RFC3339, until)
	if err != nil {
		t.Fatalf("parse lock %q: %v", until, err)
	}
	return time.Until(ts)
}

func seedCooldownConns(t *testing.T, ids map[string]bool) *db.Repo {
	t.Helper()
	database, cleanup := setupChatTestDB(t)
	t.Cleanup(cleanup)
	if _, err := database.Exec(`DELETE FROM providerConnections`); err != nil {
		t.Fatal(err)
	}
	for id, ignore := range ids {
		payload := map[string]any{"apiKey": "sk-" + id}
		if ignore {
			payload["ignoreRateLimit"] = true
		}
		data, _ := json.Marshal(payload)
		if _, err := database.Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES
			(?, 'deepseek', 'apikey', ?, 0, 1, ?, '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`,
			id, id, string(data)); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	return db.NewRepo(database)
}

func connData(t *testing.T, repo *db.Repo, id string) string {
	t.Helper()
	c, err := repo.GetProviderConnectionByID(id)
	if err != nil || c == nil {
		t.Fatalf("read %s: %v", id, err)
	}
	return c.Data
}

// A gateway fault ("server busy, please retry") is transient load, not a
// verdict on the model: it must not bench the connection's model for the full
// five minutes, while a 404 (model not there) still does.
func TestRecordModelCooldownLockDuration(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   int
	}{
		{"502 server busy gets the short lock", http.StatusBadGateway, `{"error":{"message":"Server sedang sibuk. Silakan ulangi request Anda.","code":"wz_upstream_busy"}}`, providers.GatewayFaultModelLockSec},
		{"503 provider unavailable gets the short lock", http.StatusServiceUnavailable, `{"error":{"message":"provider temporarily unavailable"}}`, providers.GatewayFaultModelLockSec},
		{"500 gets the short lock", http.StatusInternalServerError, `{}`, providers.GatewayFaultModelLockSec},
		{"404 keeps the full model cooldown", http.StatusNotFound, `{"error":{"message":"model not found"}}`, providers.ModelCooldownSec},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := seedCooldownConns(t, map[string]bool{"conn-1": false})
			h := NewChatHandler(repo)
			h.recordModelCooldown(context.Background(), "deepseek", "deepseek-chat", "conn-1",
				&upstreamError{StatusCode: tt.status, Body: []byte(tt.body)})

			left := modelLockRemaining(t, connData(t, repo, "conn-1"), "deepseek-chat")
			want := time.Duration(tt.want) * time.Second
			if left <= 0 || left > want+2*time.Second || left < want-5*time.Second {
				t.Fatalf("lock remaining = %v, want about %v", left, want)
			}
		})
	}
}

// A provider-wide pause locks every key on the model, but only for the short
// paused window, and never a key the operator flagged to ignore rate limits.
func TestLockProviderModelAllConnectionsPausedWindow(t *testing.T) {
	repo := seedCooldownConns(t, map[string]bool{"k1": false, "k2": false, "k3": true})
	h := NewChatHandler(repo)
	h.lockProviderModelAllConnections(context.Background(), "deepseek", "deepseek-chat", providers.ModelPausedCooldownSec)

	want := time.Duration(providers.ModelPausedCooldownSec) * time.Second
	for _, id := range []string{"k1", "k2"} {
		left := modelLockRemaining(t, connData(t, repo, id), "deepseek-chat")
		if left <= 0 || left > want+2*time.Second || left < want-5*time.Second {
			t.Fatalf("%s lock remaining = %v, want about %v", id, left, want)
		}
	}
	if left := modelLockRemaining(t, connData(t, repo, "k3"), "deepseek-chat"); left > 0 {
		t.Fatalf("flagged connection k3 was locked for %v, want no lock", left)
	}
}
