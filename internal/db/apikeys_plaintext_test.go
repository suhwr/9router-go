package db

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"9router/proxy/internal/handlerutil"
)

// An upgraded install holds gateway keys in the clear, in the key table and in
// usage written by upstream. After the boot pass no copy may remain, the keys
// must keep working, and spend must still count toward their quota.
func TestHashPlaintextApiKeys(t *testing.T) {
	r := openEphemeralSchemaDB(t)
	const secret = "sk-legacy-plaintext-key-0001"
	mask := handlerutil.MaskAPIKey(secret)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := r.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO apiKeys (id, key, name, isActive, createdAt) VALUES ('k1', ?, 'legacy', 1, '2026-01-01T00:00:00Z')`, secret)
	for _, spelling := range []string{secret, mask} {
		if err := r.InsertUsageHistory("openai", "m", "c1", spelling, "/v1", 100, 10, 0, "success", 110, "{}", "{}"); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO usageDaily (dateKey, data) VALUES ('2026-01-01', ?)`,
		`{"byApiKey":{"`+secret+`|m|openai":{"requests":2,"apiKey":"`+secret+`"},"`+mask+`|m|openai":{"requests":3,"apiKey":"`+mask+`"}}}`)

	for want := range 2 {
		n, err := r.HashPlaintextApiKeys(t.Context())
		if err != nil || n != 1-want {
			t.Fatalf("pass %d hashed %d keys, err %v", want+1, n, err)
		}
	}

	for table, columns := range map[string]string{"apiKeys": "key || COALESCE(keyDisplay,'') || COALESCE(lookupHash,'')",
		"usageHistory": "COALESCE(apiKey,'') || COALESCE(clientKey,'')", "usageDaily": "data"} {
		var leaks int
		if err := r.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE instr(`+columns+`, ?) > 0`, secret).Scan(&leaks); err != nil {
			t.Fatal(err)
		}
		if leaks != 0 {
			t.Errorf("%s still holds the key in %d rows", table, leaks)
		}
	}

	row, err := r.GetApiKeyByKey(secret)
	if err != nil || row == nil || row.ID != "k1" {
		t.Fatalf("the key stopped authenticating: %v %v", row, err)
	}
	if ok, err := r.ValidateApiKey(row.Key); ok || err != nil {
		t.Errorf("the stored hash was accepted as a key (%v, %v)", ok, err)
	}
	for name, read := range map[string]func() (int, error){
		"by id":     func() (int, error) { return r.GetApiKeyTokenUsageByID(t.Context(), "k1") },
		"by secret": func() (int, error) { return r.GetApiKeyTokenUsage(secret) },
		"by row":    func() (int, error) { return r.GetApiKeyTokenUsage(row.Key) },
	} {
		if used, err := read(); err != nil || used != 220 {
			t.Errorf("usage %s = %d, %v, want 220", name, used, err)
		}
	}
	var daily string
	if err := r.db.QueryRow(`SELECT data FROM usageDaily`).Scan(&daily); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(daily, `"requests":5`) {
		t.Errorf("the two spellings of one key were not added up: %s", daily)
	}
}

// Replacing a value does not erase it from an SQLite file on its own.
func TestScrubDeletedSecretsClearsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.sqlite")
	database, err := OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	const secret = "sk-only-in-free-pages-0001"
	for _, stmt := range []string{
		`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`,
		`INSERT INTO t (v) VALUES ('` + strings.Repeat(secret, 400) + `')`,
		`UPDATE t SET v = 'hashed'`,
		`PRAGMA wal_checkpoint(TRUNCATE)`,
	} {
		if _, err := database.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	held := func() bool {
		for _, suffix := range []string{"", "-wal"} {
			if data, _ := os.ReadFile(path + suffix); bytes.Contains(data, []byte(secret)) {
				return true
			}
		}
		return false
	}
	if !held() {
		t.Fatal("the premise is gone: SQLite erased the value by itself")
	}
	if err := NewRepo(database).ScrubDeletedSecrets(t.Context()); err != nil {
		t.Fatal(err)
	}
	if held() {
		t.Error("the secret is still in the database file")
	}
}
