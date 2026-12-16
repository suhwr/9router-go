package db

import (
	json "encoding/json/v2"
	"strings"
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

func TestMigrateNanoGPTAnalyticsMergesLegacyProviderHistory(t *testing.T) {
	repo := openEphemeralSchemaDB(t)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	const oldID = "openai-compatible-chat-nanogpt"

	if _, err := repo.db.Exec(`INSERT INTO usageHistory (timestamp, provider, model, promptTokens, completionTokens, status) VALUES (?, ?, ?, ?, ?, ?)`,
		now, oldID, "google/gemma-4-26b-a4b-it", 100, 10, "success"); err != nil {
		t.Fatalf("seed usageHistory: %v", err)
	}
	if _, err := repo.db.Exec(`INSERT INTO requestDetails (id, timestamp, provider, model, connectionId, status, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"req-old", now, oldID, "google/gemma-4-26b-a4b-it", "conn-nano", "success",
		`{"provider":"`+oldID+`","model":"google/gemma-4-26b-a4b-it","tokens":{"prompt_tokens":100}}`); err != nil {
		t.Fatalf("seed requestDetails: %v", err)
	}
	if _, err := repo.db.Exec(`INSERT INTO compressionAnalytics (timestamp, provider, model, mode, originalTokens, compressedTokens, tokensSaved) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		now, oldID, "google/gemma-4-26b-a4b-it", "rtk", 120, 100, 20); err != nil {
		t.Fatalf("seed compressionAnalytics: %v", err)
	}
	daily := `{"requests":4,"byProvider":{"` + oldID + `":{"requests":2,"promptTokens":200,"completionTokens":20,"cachedTokens":50,"cost":0.5,"errors":1},"nanogpt":{"requests":2,"promptTokens":100,"completionTokens":10,"cachedTokens":0,"cost":0.25,"errors":0}},"providers":{"` + oldID + `":{"requests":2,"promptTokens":200,"completionTokens":20,"models":{"m1":{"requests":2,"promptTokens":200,"completionTokens":20}}},"nanogpt":{"requests":2,"promptTokens":100,"completionTokens":10,"models":{"m1":{"requests":2,"promptTokens":100,"completionTokens":10}}}},"byModel":{"m1|` + oldID + `":{"requests":2,"promptTokens":200,"rawModel":"m1","provider":"` + oldID + `"},"m1|nanogpt":{"requests":2,"promptTokens":100,"rawModel":"m1","provider":"nanogpt"}},"byApiKey":{"k|m1|` + oldID + `":{"requests":2,"promptTokens":200,"rawModel":"m1","provider":"` + oldID + `","apiKey":"k"}},"byEndpoint":{"/v1/chat/completions|m1|` + oldID + `":{"requests":2,"promptTokens":200,"endpoint":"/v1/chat/completions","rawModel":"m1","provider":"` + oldID + `"}},"byAccount":{"conn-nano":{"requests":2,"promptTokens":200,"rawModel":"m1","provider":"` + oldID + `"}}}`
	if err := repo.UpsertUsageDaily("2026-12-16", daily); err != nil {
		t.Fatalf("seed usageDaily: %v", err)
	}

	if err := MigrateNanoGPTCompatibleNode(repo.db); err != nil {
		t.Fatalf("MigrateNanoGPTCompatibleNode: %v", err)
	}
	var provider string
	if err := repo.db.QueryRow(`SELECT provider FROM usageHistory WHERE model = 'google/gemma-4-26b-a4b-it' AND promptTokens = 100`).Scan(&provider); err != nil {
		t.Fatalf("read usageHistory: %v", err)
	}
	if provider != "nanogpt" {
		t.Errorf("usageHistory provider = %q, want nanogpt", provider)
	}
	var detailProvider string
	if err := repo.db.QueryRow(`SELECT provider FROM requestDetails WHERE id = 'req-old'`).Scan(&detailProvider); err != nil {
		t.Fatalf("read requestDetails: %v", err)
	}
	if detailProvider != "nanogpt" {
		t.Errorf("requestDetails provider = %q, want nanogpt", detailProvider)
	}
	var detailData string
	if err := repo.db.QueryRow(`SELECT data FROM requestDetails WHERE id = 'req-old'`).Scan(&detailData); err != nil {
		t.Fatalf("read requestDetails data: %v", err)
	}
	if !strings.Contains(detailData, `"provider":"nanogpt"`) {
		t.Errorf("requestDetails payload provider not rewritten: %s", detailData)
	}
	if err := repo.db.QueryRow(`SELECT provider FROM compressionAnalytics LIMIT 1`).Scan(&provider); err != nil {
		t.Fatalf("read compressionAnalytics: %v", err)
	}
	if provider != "nanogpt" {
		t.Errorf("compressionAnalytics provider = %q, want nanogpt", provider)
	}
	rawDaily, err := repo.GetUsageDaily("2026-12-16")
	if err != nil {
		t.Fatalf("read daily: %v", err)
	}
	var day map[string]any
	if err := json.Unmarshal([]byte(rawDaily), &day); err != nil {
		t.Fatalf("decode daily: %v", err)
	}
	bp := day["byProvider"].(map[string]any)
	if _, exists := bp[oldID]; exists {
		t.Errorf("legacy key still in byProvider: %s", rawDaily)
	}
	entry := bp["nanogpt"].(map[string]any)
	if requests := entry["requests"].(float64); requests != 4 {
		t.Errorf("merged byProvider requests = %v, want 4", requests)
	}
	if errors := entry["errors"].(float64); errors != 1 {
		t.Errorf("merged byProvider errors = %v, want 1", errors)
	}
	provs := day["providers"].(map[string]any)
	if _, exists := provs[oldID]; exists {
		t.Errorf("legacy key still in providers: %s", rawDaily)
	}
	models := provs["nanogpt"].(map[string]any)["models"].(map[string]any)
	if got := models["m1"].(map[string]any)["requests"].(float64); got != 4 {
		t.Errorf("merged providers.models requests = %v, want 4", got)
	}
	byModel := day["byModel"].(map[string]any)
	if _, exists := byModel["m1|nanogpt"]; !exists {
		t.Errorf("byModel not re-keyed to nanogpt: %s", rawDaily)
	}
	if got := byModel["m1|nanogpt"].(map[string]any)["requests"].(float64); got != 4 {
		t.Errorf("merged byModel requests = %v, want 4", got)
	}
	byApiKey := day["byApiKey"].(map[string]any)
	if _, exists := byApiKey["k|m1|nanogpt"]; !exists {
		t.Errorf("byApiKey not re-keyed to nanogpt: %s", rawDaily)
	}
	byEndpoint := day["byEndpoint"].(map[string]any)
	if _, exists := byEndpoint["/v1/chat/completions|m1|nanogpt"]; !exists {
		t.Errorf("byEndpoint not re-keyed to nanogpt: %s", rawDaily)
	}
	if prov := day["byAccount"].(map[string]any)["conn-nano"].(map[string]any)["provider"]; prov != "nanogpt" {
		t.Errorf("byAccount provider = %v, want nanogpt", prov)
	}
	// Idempotent second run.
	if err := MigrateNanoGPTCompatibleNode(repo.db); err != nil {
		t.Fatalf("second migration: %v", err)
	}
	rawDaily2, err := repo.GetUsageDaily("2026-12-16")
	if err != nil {
		t.Fatalf("read daily after second migration: %v", err)
	}
	if rawDaily2 != rawDaily {
		t.Errorf("second migration changed daily row:\n%s\n%s", rawDaily, rawDaily2)
	}
}

func TestMigrateNanoGPTAnalyticsCleansAlreadyMigratedPayloadShadows(t *testing.T) {
	repo := openEphemeralSchemaDB(t)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	const oldID = "openai-compatible-chat-nanogpt"

	// Simulate a database whose provider columns were already rewritten by the
	// earlier migration, while payloads/kv still carry the deleted node id.
	if _, err := repo.db.Exec(`INSERT INTO usageHistory (timestamp, provider, model, promptTokens, completionTokens, status, meta) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		now, "nanogpt", "google/gemma-4-26b-a4b-it", 100, 10, "success",
		`{"provider":"`+oldID+`","model":"google/gemma-4-26b-a4b-it"}`); err != nil {
		t.Fatalf("seed usageHistory: %v", err)
	}
	if _, err := repo.db.Exec(`INSERT INTO requestDetails (id, timestamp, provider, model, connectionId, status, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"req-shadow", now, "nanogpt", "nanogpt/google/gemma-4-26b-a4b-itjeje", "conn-nano", "success",
		`{"provider":"nanogpt","requestedModel":"`+oldID+`/nanogpt/google/gemma-4-26b-a4b-itjeje","attempts":[{"provider":"`+oldID+`","status":503}]}`); err != nil {
		t.Fatalf("seed requestDetails: %v", err)
	}
	if err := repo.SetKV("disabledModels", oldID, `["nanogpt/google/gemma-4-26b-a4b-itjeje"]`); err != nil {
		t.Fatalf("seed old disabledModels: %v", err)
	}
	if err := repo.SetKV("disabledModels", "nanogpt", `["already-disabled"]`); err != nil {
		t.Fatalf("seed native disabledModels: %v", err)
	}

	if err := MigrateNanoGPTCompatibleNode(repo.db); err != nil {
		t.Fatalf("MigrateNanoGPTCompatibleNode: %v", err)
	}

	var meta string
	if err := repo.db.QueryRow(`SELECT meta FROM usageHistory LIMIT 1`).Scan(&meta); err != nil {
		t.Fatalf("read usageHistory meta: %v", err)
	}
	if strings.Contains(meta, oldID) {
		t.Errorf("usageHistory meta still contains legacy id: %s", meta)
	}
	if !strings.Contains(meta, `"provider":"nanogpt"`) {
		t.Errorf("usageHistory meta provider not rewritten: %s", meta)
	}

	var data string
	if err := repo.db.QueryRow(`SELECT data FROM requestDetails WHERE id = 'req-shadow'`).Scan(&data); err != nil {
		t.Fatalf("read requestDetails data: %v", err)
	}
	if strings.Contains(data, oldID) {
		t.Errorf("requestDetails data still contains legacy id: %s", data)
	}
	if !strings.Contains(data, `"requestedModel":"nanogpt/google/gemma-4-26b-a4b-itjeje"`) {
		t.Errorf("requestedModel not normalized: %s", data)
	}
	if !strings.Contains(data, `"provider":"nanogpt"`) {
		t.Errorf("attempt provider not normalized: %s", data)
	}

	if _, err := repo.GetKV("disabledModels", oldID); err == nil {
		raw, _ := repo.GetKV("disabledModels", oldID)
		if raw != "" {
			t.Errorf("legacy disabledModels key still present: %s", raw)
		}
	}
	raw, err := repo.GetKV("disabledModels", "nanogpt")
	if err != nil {
		t.Fatalf("read native disabledModels: %v", err)
	}
	var merged []string
	if err := json.Unmarshal([]byte(raw), &merged); err != nil {
		t.Fatalf("decode native disabledModels: %v", err)
	}
	if len(merged) != 2 || merged[0] != "already-disabled" || merged[1] != "nanogpt/google/gemma-4-26b-a4b-itjeje" {
		t.Errorf("merged disabledModels = %v", merged)
	}

	// Second run is a no-op.
	if err := MigrateNanoGPTCompatibleNode(repo.db); err != nil {
		t.Fatalf("second migration: %v", err)
	}
	raw2, err := repo.GetKV("disabledModels", "nanogpt")
	if err != nil {
		t.Fatalf("read native disabledModels second: %v", err)
	}
	if raw2 != raw {
		t.Errorf("second migration changed disabledModels: %q -> %q", raw, raw2)
	}
}
