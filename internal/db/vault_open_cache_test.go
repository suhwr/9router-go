package db

import (
	"context"
	"crypto/rand"
	"path/filepath"
	"strings"
	"testing"

	"9router/proxy/internal/vault"
)

func newTestVaultKey(t *testing.T) *vault.Vault {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	v, err := vault.New(key)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}
	return v
}

func TestVaultOpenCache_RejectsTamperCrossRowAndVaultRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault-cache.sqlite")
	database, err := openSQLite(path)
	if err != nil {
		t.Fatalf("openSQLite: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := EnsureCoreSchema(database); err != nil {
		t.Fatalf("EnsureCoreSchema: %v", err)
	}
	repo := NewRepo(database)
	v1 := newTestVaultKey(t)
	repo.SetVault(v1)

	ctx := context.Background()
	if err := repo.CreateProviderConnection(ctx, "row-a", "openai", "apikey", "A", "sk-secret-row-a-12345"); err != nil {
		t.Fatalf("create row-a: %v", err)
	}
	if err := repo.CreateProviderConnection(ctx, "row-b", "openai", "apikey", "B", "sk-secret-row-b-99999"); err != nil {
		t.Fatalf("create row-b: %v", err)
	}

	// Prime vaultOpenCache for row-a.
	gotA, err := repo.GetProviderConnectionByID("row-a")
	if err != nil || gotA == nil || !strings.Contains(gotA.Data, "sk-secret-row-a-12345") {
		t.Fatalf("row-a open failed: %v %v", gotA, err)
	}

	// Copy row-a's sealed columns onto row-b (cross-row ciphertext replay attack).
	var dekA, ctA string
	if err := database.QueryRow(`SELECT secretWrappedDEK, secretCiphertext FROM providerConnections WHERE id = 'row-a'`).Scan(&dekA, &ctA); err != nil {
		t.Fatalf("scan row-a sealed cols: %v", err)
	}
	if _, err := database.Exec(`UPDATE providerConnections SET secretWrappedDEK = ?, secretCiphertext = ? WHERE id = 'row-b'`, dekA, ctA); err != nil {
		t.Fatalf("replay onto row-b: %v", err)
	}

	// row-b MUST fail closed (cache miss because id differs, AAD mismatch in OpenWithAAD).
	gotB, err := repo.GetProviderConnectionByID("row-b")
	if err != nil || gotB == nil {
		t.Fatalf("row-b read err: %v", err)
	}
	if strings.Contains(gotB.Data, "sk-secret-row-a-12345") || strings.Contains(gotB.Data, "sk-secret-row-b-99999") {
		t.Fatalf("SECURITY BREACH: cross-row ciphertext replay decrypted secret into row-b: %s", gotB.Data)
	}

	// Vault rotation clears vaultOpenCache and prevents old vault from repopulating it.
	v2 := newTestVaultKey(t)
	repo.SetVault(v2)
	gotAAfterRot, err := repo.GetProviderConnectionByID("row-a")
	if err != nil || gotAAfterRot == nil {
		t.Fatalf("row-a after rotation err: %v", err)
	}
	if strings.Contains(gotAAfterRot.Data, "sk-secret-row-a-12345") {
		t.Fatalf("SECURITY BREACH: stale vaultOpenCache returned plaintext after SetVault rotation")
	}
}
