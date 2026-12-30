package db

import (
	"context"
	"path/filepath"
	"testing"

	"9router/proxy/internal/keikey"
	"9router/proxy/internal/models"
)

func TestInvalidationBus_PropagatesAcrossReplicasImmediately(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cluster.sqlite")
	dbA, err := openSQLite(path)
	if err != nil {
		t.Fatalf("openSQLite A: %v", err)
	}
	t.Cleanup(func() { _ = dbA.Close() })
	if err := EnsureCoreSchema(dbA); err != nil {
		t.Fatalf("EnsureCoreSchema: %v", err)
	}
	dbB, err := openSQLite(path)
	if err != nil {
		t.Fatalf("openSQLite B: %v", err)
	}
	t.Cleanup(func() { _ = dbB.Close() })

	repoA := NewRepo(dbA)
	repoB := NewRepo(dbB)

	bus := NewMemoryInvalidationBus()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := repoA.AttachInvalidationBus(ctx, bus); err != nil {
		t.Fatalf("attach A: %v", err)
	}
	if err := repoB.AttachInvalidationBus(ctx, bus); err != nil {
		t.Fatalf("attach B: %v", err)
	}

	// 1. Seed connection on A and prime cache on B.
	if err := repoA.CreateProviderConnection(ctx, "cluster-conn-1", "openai", "apikey", "c1", "sk-cluster"); err != nil {
		t.Fatalf("create conn on A: %v", err)
	}
	cB, err := repoB.GetProviderConnectionByID("cluster-conn-1")
	if err != nil || cB == nil || cB.IsActive != 1 {
		t.Fatalf("replica B primed conn = (%v, %v), want active", cB, err)
	}

	// 2. Disable on A, broadcast invalidation -> replica B must observe isActive=0 immediately.
	if _, err := dbA.Exec(`UPDATE providerConnections SET isActive = 0 WHERE id = 'cluster-conn-1'`); err != nil {
		t.Fatalf("disable on A: %v", err)
	}
	if err := bus.Publish(ctx, InvalidationEvent{Kind: InvalidateConnections, TargetID: "cluster-conn-1"}); err != nil {
		t.Fatalf("publish connections: %v", err)
	}
	cBAfter, err := repoB.GetProviderConnectionByID("cluster-conn-1")
	if err != nil || cBAfter == nil || cBAfter.IsActive != 0 {
		t.Fatalf("replica B after invalidation = (%v, %v), want isActive=0", cBAfter, err)
	}

	// 3. Cross-replica API key revocation clears keikey cache immediately.
	lookup := keikey.LookupHash("sk-cluster-revoke-123456")
	keikey.DefaultAuthCache().Set(lookup, &models.APIKey{ID: "key-cluster-1", IsActive: 1})
	if _, ok := keikey.DefaultAuthCache().Get(lookup); !ok {
		t.Fatal("expected key in auth cache")
	}
	if err := bus.Publish(ctx, InvalidationEvent{Kind: InvalidateAPIKey, TargetID: "key-cluster-1"}); err != nil {
		t.Fatalf("publish apikey revoke: %v", err)
	}
	if _, ok := keikey.DefaultAuthCache().Get(lookup); ok {
		t.Fatal("SECURITY BREACH: revoked key remained in auth cache after cluster broadcast")
	}
}
