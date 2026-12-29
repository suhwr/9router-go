package db

import (
	"context"
	"testing"
	"time"

	"9router/proxy/internal/audit"
)

// hostileValues are inputs that change a query assembled by hand, or that act
// as wildcards in LIKE. Passed as parameters they must match only themselves.
var hostileValues = []string{`' OR '1'='1`, `%`, `_`, ``}

func TestQueriesTreatHostileInputAsPlainValues(t *testing.T) {
	repo := openEphemeralSchemaDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for id, name := range map[string]string{"c1": "O'Brien", "c2": "plain"} {
		if _, err := repo.db.Exec(`INSERT INTO combos (id, name, models, createdAt, updatedAt) VALUES (?, ?, '[]', ?, ?)`, id, name, now, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.SaveFile(ctx, &File{ID: "file-1", APIKeyID: "alice", Filename: "O'Brien.jsonl", Purpose: "batch", Bytes: 2, CreatedAt: 1, Content: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetAllowedModels("alice", []string{"openai/gpt"}); err != nil {
		t.Fatal(err)
	}

	for _, v := range hostileValues {
		if c, err := repo.GetComboByName(v); err != nil || c != nil {
			t.Errorf("combo %q = %v, %v, want nothing", v, c, err)
		}
		if files, err := repo.ListFilesForKey(ctx, v, ""); err != nil || len(files) != 0 {
			t.Errorf("files of owner %q = %d, %v, want none", v, len(files), err)
		}
		if err := repo.DeleteFileForKey(ctx, "file-1", v); err == nil {
			t.Errorf("owner %q deleted another key's file", v)
		}
		if err := repo.DeleteFileForKey(ctx, v, "alice"); err == nil {
			t.Errorf("file id %q matched a file", v)
		}
		got, err := repo.GetAllowedModelsForKeys([]string{v})
		if err != nil || len(got[v]) != 0 {
			t.Errorf("allowed models of %q = %v, %v, want none", v, got[v], err)
		}
	}

	if c, err := repo.GetComboByName("O'Brien"); err != nil || c == nil {
		t.Errorf("an ordinary name with a quote was not found: %v", err)
	}
	if _, err := repo.GetFileContentForKey(ctx, "file-1", "bob"); err == nil {
		t.Error("bob read alice's file")
	}
	if b, err := repo.GetFileContentForKey(ctx, "file-1", "alice"); err != nil || string(b) != "{}" {
		t.Errorf("alice's own file = %q, %v", b, err)
	}
	for _, ids := range [][]string{nil, {}} {
		if got, err := repo.GetAllowedModelsForKeys(ids); err != nil || len(got) != 0 {
			t.Errorf("empty list = %v, %v", got, err)
		}
	}
	for _, sort := range append([]string{"cost; DROP TABLE combos"}, hostileValues...) {
		if _, _, err := repo.ListAgentSessions(ctx, AgentSessionFilter{Sort: sort, Order: sort, Limit: -1, Offset: -5}); err != nil {
			t.Errorf("sort %q with negative paging: %v", sort, err)
		}
	}
	if combos, err := repo.GetCombos(); err != nil || len(combos) != 2 {
		t.Errorf("combos after hostile input = %d, %v, want 2", len(combos), err)
	}

	auditRepo := repo.Audit()
	if err := auditRepo.BatchInsert(ctx, []audit.Entry{
		{ID: "a1", TenantID: AuditTenant, Actor: "O'Brien", ActorType: "dashboard", Action: "keys.create", Target: "k1", ResourceType: "keys", Outcome: "success", Severity: "INFO", CreatedAt: time.Now().UTC()},
		{ID: "a2", TenantID: AuditTenant, Actor: "other", ActorType: "dashboard", Action: "keysXdelete", Target: "k2", ResourceType: "keys", Outcome: "success", Severity: "INFO", CreatedAt: time.Now().UTC()},
	}); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{`' OR '1'='1`, `%`, `_`} {
		entries, err := auditRepo.List(ctx, AuditFilter{Query: v, Limit: -5})
		if err != nil || len(entries) != 0 {
			t.Errorf("audit Query %q = %d, %v, want none", v, len(entries), err)
		}
		entries, err = auditRepo.List(ctx, AuditFilter{Action: v + ".*", Limit: -5})
		if err != nil || len(entries) != 0 {
			t.Errorf("audit Action prefix %q = %d, %v, want none", v, len(entries), err)
		}
	}
	if entries, err := auditRepo.List(ctx, AuditFilter{Query: "O'Brien", Limit: -1}); err != nil || len(entries) != 1 {
		t.Errorf("audit Query O'Brien = %d, %v, want 1", len(entries), err)
	}
	if entries, err := auditRepo.List(ctx, AuditFilter{Query: ""}); err != nil || len(entries) != 2 {
		t.Errorf("audit Query empty = %d, %v, want 2", len(entries), err)
	}
}

// "_" is legal in a node id and a wildcard in LIKE, so dropping one node's
// cached catalogue also dropped the rows of a node with a similar id.
func TestMigrateNanoGPTKeepsRowsOfASimilarNode(t *testing.T) {
	repo := openEphemeralSchemaDB(t)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := repo.db.Exec(`INSERT INTO providerNodes (id, type, name, data, createdAt, updatedAt) VALUES (?, 'openai-compatible', 'NanoGPT', ?, ?, ?)`,
		"openai-compatible-my_gpt", `{"prefix":"nanogpt","baseUrl":"https://api.nano-gpt.com/api/v1"}`, now, now); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"openai-compatible-my_gpt|m|llm", "openai-compatible-my-gpt|m|llm"} {
		if _, err := repo.db.Exec(`INSERT INTO kv (scope, key, value) VALUES ('customModels', ?, '{}')`, key); err != nil {
			t.Fatal(err)
		}
	}
	if err := MigrateNanoGPTCompatibleNode(repo.db); err != nil {
		t.Fatal(err)
	}
	var own, other int
	if err := repo.db.QueryRow(`SELECT COUNT(CASE WHEN key = 'openai-compatible-my_gpt|m|llm' THEN 1 END),
		COUNT(CASE WHEN key = 'openai-compatible-my-gpt|m|llm' THEN 1 END) FROM kv`).Scan(&own, &other); err != nil {
		t.Fatal(err)
	}
	if own != 0 || other != 1 {
		t.Fatalf("migrated node rows = %d (want 0), other node rows = %d (want 1)", own, other)
	}
}
