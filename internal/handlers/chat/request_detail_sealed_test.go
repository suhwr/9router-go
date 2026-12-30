package chat

import (
	"crypto/rand"
	"path/filepath"
	"strings"
	"testing"

	"9router/proxy/internal/db"
	"9router/proxy/internal/vault"
)

func TestEncodeAndRedactDetailRow_SinglePassSealingMatchesOpenFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "detail-seal.sqlite")
	database, err := db.OpenDatabase(path)
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := db.EnsureCoreSchema(database); err != nil {
		t.Fatalf("EnsureCoreSchema: %v", err)
	}
	repo := db.NewRepo(database)
	key := make([]byte, vault.KeySize)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	v, err := vault.New(key)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}
	repo.SetVault(v)

	const canary = "sk-canary-9router-never-leak-99999999"
	row := &requestDetailRow{
		ID:       "req-seal-1",
		Provider: "openai",
		Model:    "gpt-4o",
		APIKey:   "sk-m...****",
		Status:   "success",
		Request: requestDetailMessages{
			Messages: []loggedMessage{{Role: "user", Content: "my secret is " + canary}},
		},
		Response: requestDetailResponse{
			Content: "ok response without secret",
		},
	}

	encoded, preSealed, err := encodeAndRedactDetailRow(repo, row)
	if err != nil {
		t.Fatalf("encodeAndRedactDetailRow: %v", err)
	}
	if !preSealed {
		t.Fatal("expected preSealed=true when vault is enabled")
	}
	if strings.Contains(string(encoded), canary) {
		t.Fatalf("SECURITY BREACH: canary leaked in sealed detail payload: %s", encoded)
	}
	if !strings.Contains(string(encoded), `"sealed":`) {
		t.Fatalf("expected sealed envelope in encoded detail row: %s", encoded)
	}
	if strings.Contains(string(encoded), `"request":`) || strings.Contains(string(encoded), `"response":`) {
		t.Fatalf("plaintext request/response leaked outside sealed envelope: %s", encoded)
	}

	// Store via WriteUsageBundles and read back via GetRequestDetailByID to verify
	// 100% compatibility with existing dashboard openFields reader.
	if err := repo.WriteUsageBundles([]db.UsageBundleWrite{{
		Provider:        "openai",
		Model:           "gpt-4o",
		Status:          "success",
		DetailID:        "req-seal-1",
		DetailData:      encoded,
		DetailPreSealed: preSealed,
	}}); err != nil {
		t.Fatalf("WriteUsageBundles: %v", err)
	}
	opened, err := repo.GetRequestDetailByID("req-seal-1")
	if err != nil || opened == "" {
		t.Fatalf("GetRequestDetailByID = (%q, %v)", opened, err)
	}
	if strings.Contains(opened, canary) {
		t.Fatalf("SECURITY BREACH: canary survived stored secret redaction: %s", opened)
	}
	if !strings.Contains(opened, "ok response without secret") {
		t.Fatalf("opened detail missing response content: %s", opened)
	}
}
