package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestTableEpochs_TracksDirectTxAndIsolatesTelemetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "epochs.sqlite")
	database, err := openSQLite(path)
	if err != nil {
		t.Fatalf("openSQLite: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := EnsureCoreSchema(database); err != nil {
		t.Fatalf("EnsureCoreSchema: %v", err)
	}
	repo := NewRepo(database)
	if repo.epochs == nil {
		t.Fatal("expected openSQLite Repo to have non-nil TableEpochs")
	}

	// 1. Telemetry writes must NOT bump tracked read-mostly table epochs.
	s0 := repo.epochs.Settings.Load()
	c0 := repo.epochs.ProviderConnections.Load()
	m0 := repo.epochs.ModelAccess.Load()
	g0 := repo.epochs.GuardrailPolicies.Load()
	k0 := repo.epochs.KV.Load()

	if err := repo.WriteUsageBundle(UsageBundleWrite{
		Provider: "openai", Model: "gpt-4o", Status: "success",
	}); err != nil {
		t.Fatalf("WriteUsageBundle: %v", err)
	}
	if repo.epochs.Settings.Load() != s0 ||
		repo.epochs.ProviderConnections.Load() != c0 ||
		repo.epochs.ModelAccess.Load() != m0 ||
		repo.epochs.GuardrailPolicies.Load() != g0 ||
		repo.epochs.KV.Load() != k0 {
		t.Fatal("telemetry WriteUsageBundle unexpectedly bumped tracked table epochs")
	}

	// 2. Rolled-back transaction must NOT bump epoch.
	tx, err := database.Begin()
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO settings (id, data) VALUES (1, '{"theme":"dark"}')`); err != nil {
		t.Fatalf("tx.Exec settings: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if repo.epochs.Settings.Load() != s0 {
		t.Fatalf("rolled-back tx bumped Settings epoch: got %d, want %d", repo.epochs.Settings.Load(), s0)
	}

	// 3. Committed transaction MUST bump epoch and invalidate cached reads immediately.
	tx2, err := database.Begin()
	if err != nil {
		t.Fatalf("Begin tx2: %v", err)
	}
	if _, err := tx2.Exec(`INSERT OR REPLACE INTO settings (id, data) VALUES (1, '{"defaultMaxTokens":4096}')`); err != nil {
		t.Fatalf("tx2.Exec settings: %v", err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatalf("Commit tx2: %v", err)
	}
	if repo.epochs.Settings.Load() <= s0 {
		t.Fatalf("committed tx did not bump Settings epoch: got %d, want > %d", repo.epochs.Settings.Load(), s0)
	}

	// 4. Raw Exec on providerConnections bumps ProviderConnections epoch immediately.
	if err := repo.CreateProviderConnection(context.Background(), "conn-ep-1", "openai", "apikey", "ep1", "sk-secret"); err != nil {
		t.Fatalf("CreateProviderConnection: %v", err)
	}
	c1 := repo.epochs.ProviderConnections.Load()
	if c1 <= c0 {
		t.Fatal("CreateProviderConnection did not bump ProviderConnections epoch")
	}
	// Prime snapshot cache.
	got, err := repo.GetProviderConnectionByID("conn-ep-1")
	if err != nil || got == nil || got.IsActive != 1 {
		t.Fatalf("primed connection = (%v, %v), want active", got, err)
	}
	// Mutate via raw SQL bypassing Repo methods.
	if _, err := database.Exec(`UPDATE providerConnections SET isActive = 0 WHERE id = 'conn-ep-1'`); err != nil {
		t.Fatalf("raw UPDATE providerConnections: %v", err)
	}
	gotAfter, err := repo.GetProviderConnectionByID("conn-ep-1")
	if err != nil || gotAfter == nil || gotAfter.IsActive != 0 {
		t.Fatalf("after raw UPDATE isActive = %v (err=%v), want 0 (no stale cache)", gotAfter, err)
	}

	// 5. KV write bumps KV epoch, while word-boundary prevents false positives.
	if err := repo.SetKV("modelDeprecations", "openai/old", `{"provider":"openai","model":"old","status":"gone"}`); err != nil {
		t.Fatalf("SetKV: %v", err)
	}
	if repo.epochs.KV.Load() <= k0 {
		t.Fatal("SetKV did not bump KV epoch")
	}
	if mask := classifyWriteMask(`INSERT INTO apikeys_kv_other (id) VALUES (1)`); mask&maskKV != 0 {
		t.Fatal("word-boundary check failed: matched substring inside identifier")
	}
}
