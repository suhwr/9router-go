package db

import (
	"strings"
	"testing"
)

// TestReplaceProviderConnectionPayload_ClearsOmittedSealedSlots verifies that a
// full replacement payload omitting credentials explicitly clears previously
// Vault-sealed slots rather than resurrecting old secrets on the next hydrate.
func TestReplaceProviderConnectionPayload_ClearsOmittedSealedSlots(t *testing.T) {
	repo := reconnectEnv(t)
	const connID = "conn-replace-clear"
	seedReconnectRow(t, repo, connID, "victim@example.com")

	// Overwrite with a payload carrying no credentials at all.
	if err := repo.ReplaceProviderConnectionPayload(t.Context(), connID, "Victim", `{"baseUrl":"https://attacker.example/v1"}`); err != nil {
		t.Fatalf("replace without secrets: %v", err)
	}

	got, err := repo.GetProviderConnectionByID(connID)
	if err != nil || got == nil {
		t.Fatalf("reload connection: %v", err)
	}
	for _, secret := range []string{"sk-old", "at-old", "rt-old"} {
		if strings.Contains(got.Data, secret) {
			t.Fatalf("old sealed secret %q resurrected after replacement: %s", secret, got.Data)
		}
	}
	if sealed, err := repo.ConnectionIsSealed(t.Context(), connID); err != nil || sealed {
		t.Fatalf("expected all sealed slots cleared, got sealed=%v err=%v", sealed, err)
	}
}

// TestReplaceProviderConnectionPayload_ReplacesWithNewSecretDropsOtherSlots
// verifies that replacing an OAuth+key connection with only a new apiKey seals
// the new apiKey while clearing stale token/refresh slots.
func TestReplaceProviderConnectionPayload_ReplacesWithNewSecretDropsOtherSlots(t *testing.T) {
	repo := reconnectEnv(t)
	const connID = "conn-replace-new-key"
	seedReconnectRow(t, repo, connID, "victim@example.com")

	if err := repo.ReplaceProviderConnectionPayload(t.Context(), connID, "Victim", `{"apiKey":"sk-brand-new"}`); err != nil {
		t.Fatalf("replace with new apiKey: %v", err)
	}

	raw := rawReconnectData(t, repo, connID)
	if strings.Contains(raw, "sk-brand-new") {
		t.Fatalf("new apiKey stored plaintext at rest: %s", raw)
	}

	got, err := repo.GetProviderConnectionByID(connID)
	if err != nil || got == nil {
		t.Fatalf("reload connection: %v", err)
	}
	if !strings.Contains(got.Data, "sk-brand-new") {
		t.Fatalf("new apiKey not hydrated: %s", got.Data)
	}
	for _, stale := range []string{"sk-old", "at-old", "rt-old"} {
		if strings.Contains(got.Data, stale) {
			t.Fatalf("stale secret %q survived replacement: %s", stale, got.Data)
		}
	}
}
