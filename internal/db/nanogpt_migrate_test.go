package db

import (
	"testing"
	"time"
)

func TestMigrateNanoGPTCompatibleNode(t *testing.T) {
	repo := openEphemeralSchemaDB(t)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := repo.db.Exec(`INSERT INTO providerNodes (id, type, name, data, createdAt, updatedAt) VALUES (?, ?, ?, ?, ?, ?)`,
		"openai-compatible-chat-nanogpt", "openai-compatible", "NanoGPT",
		`{"prefix":"nanogpt","apiType":"chat","baseUrl":"https://api.nano-gpt.com/api/v1"}`,
		now, now); err != nil {
		t.Fatalf("seed node: %v", err)
	}
	if _, err := repo.db.Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"conn-nano", "openai-compatible-chat-nanogpt", "compatible", "Shiroine", 1, 1,
		`{"apiKey":"sk-nano","status":"active"}`, now, now); err != nil {
		t.Fatalf("seed conn: %v", err)
	}
	models := `["nanogpt/google/gemma-4-26b-a4b-it:caching","nanogpt/qwen/qwen3.7-flash","requesty/openai/gpt-6-luna:flex"]`
	if _, err := repo.db.Exec(`INSERT INTO combos (id, name, models, createdAt, updatedAt) VALUES (?, ?, ?, ?, ?)`,
		"combo-nexus", "shrn-nexus", models, now, now); err != nil {
		t.Fatalf("seed combo: %v", err)
	}
	if _, err := repo.db.Exec(`INSERT INTO combos (id, name, models, createdAt, updatedAt) VALUES (?, ?, ?, ?, ?)`,
		"combo-other", "shrn-free", `["requesty/openai/gpt-6-luna:flex"]`, now, now); err != nil {
		t.Fatalf("seed other combo: %v", err)
	}

	if err := MigrateNanoGPTCompatibleNode(repo.db); err != nil {
		t.Fatalf("MigrateNanoGPTCompatibleNode: %v", err)
	}
	conn, err := repo.GetProviderConnectionByID("conn-nano")
	if err != nil || conn == nil {
		t.Fatalf("connection missing after migration: %v", err)
	}
	if conn.Provider != "nanogpt" || conn.AuthType != "apikey" {
		t.Errorf("connection provider/auth = %q/%q, want nanogpt/apikey", conn.Provider, conn.AuthType)
	}
	var comboModels, otherModels string
	if err := repo.db.QueryRow(`SELECT models FROM combos WHERE id = 'combo-nexus'`).Scan(&comboModels); err != nil {
		t.Fatalf("read combo: %v", err)
	}
	if comboModels != `["nanogpt/google/gemma-4-26b-a4b-it","nanogpt/qwen/qwen3.7-flash","requesty/openai/gpt-6-luna:flex"]` {
		t.Errorf("combo models = %s", comboModels)
	}
	if err := repo.db.QueryRow(`SELECT models FROM combos WHERE id = 'combo-other'`).Scan(&otherModels); err != nil {
		t.Fatalf("read other combo: %v", err)
	}
	if otherModels != `["requesty/openai/gpt-6-luna:flex"]` {
		t.Errorf("unrelated combo changed: %s", otherModels)
	}
	var nodeCount int
	if err := repo.db.QueryRow(`SELECT COUNT(*) FROM providerNodes WHERE id = 'openai-compatible-chat-nanogpt'`).Scan(&nodeCount); err != nil {
		t.Fatalf("count node: %v", err)
	}
	if nodeCount != 0 {
		t.Errorf("legacy node still present: %d", nodeCount)
	}
	// Idempotent second run.
	if err := MigrateNanoGPTCompatibleNode(repo.db); err != nil {
		t.Fatalf("second migration: %v", err)
	}
}
