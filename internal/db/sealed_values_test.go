package db

import (
	"bytes"
	"context"
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"9router/proxy/internal/vault"
)

const (
	vaultTestPassword = "stored-password-hash-LOOT"
	vaultTestWebhook  = "https://hooks.example.invalid/LOOT-webhook"
	vaultTestTotp     = `{"enabled":true,"secret":"LOOTTOTPSECRET"}`
	vaultTestGithub   = "ghp_LOOT-github-token"
	vaultTestProxy    = "http://user:LOOT-proxy@127.0.0.1:3128"
	vaultTestUpload   = "LOOT-uploaded-file-content"
	vaultTestDetail   = `{"id":"d1","latency":{"ttft":12,"total":34},"tokens":{"prompt_tokens":5},"request":{"messages":["LOOT-question"]},"response":{"content":"LOOT-answer"}}`
	vaultTestHeader   = "LOOT-header-key"
)

func vaultTestRepo(t *testing.T, dir string) *Repo {
	t.Helper()
	database, err := OpenDatabase(filepath.Join(dir, "data.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := EnsureCoreSchema(database); err != nil {
		t.Fatal(err)
	}
	return NewRepo(database)
}

func masterKeyEnv(t *testing.T, fill byte) []byte {
	t.Helper()
	key := bytes.Repeat([]byte{fill}, vault.KeySize)
	t.Setenv(vault.MasterKeyEnv, base64.StdEncoding.EncodeToString(key))
	t.Setenv(vault.PreviousMasterKeyEnv, "")
	return key
}

// writeSecrets stores one value in every place that holds something worth
// stealing and returns the id of the proxy pool it created.
func writeSecrets(t *testing.T, repo *Repo) (poolID string) {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(repo.UpdateSettingsRaw(map[string]any{
		"password": vaultTestPassword, "webhookUrl": vaultTestWebhook, "rtkEnabled": true,
		"uptimeKumaPushUrl": "https://kuma.example.invalid/api/push/LOOT-monitor",
	}))
	must(repo.SetProviderOverride("custom-old", &ProviderOverrides{Headers: map[string]string{"X-Key": vaultTestHeader}}))
	must(repo.SetKV("totp", "config", vaultTestTotp))
	must(repo.SetKVContext(ctx, "jailbreak_sync", "githubToken", vaultTestGithub))
	pool, err := repo.InsertProxyPool(ProxyPoolData{Name: "office", ProxyURL: vaultTestProxy, Type: "http"})
	must(err)
	must(repo.SaveFile(ctx, &File{ID: "f1", APIKeyID: "k1", Filename: "a.txt", Bytes: 26, Purpose: "batch", Content: []byte(vaultTestUpload)}))
	must(repo.InsertRequestDetail("d1", "openai", "gpt", "c1", "success", vaultTestDetail))
	return pool["id"].(string)
}

func assertSecretsReadable(t *testing.T, repo *Repo, poolID string) {
	t.Helper()
	ctx := context.Background()
	raw, err := repo.GetSettingsRaw()
	if err != nil {
		t.Fatal(err)
	}
	settings, err := repo.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if raw["password"] != vaultTestPassword || settings.WebhookUrl != vaultTestWebhook || raw["rtkEnabled"] != true {
		t.Errorf("settings do not read back: %v", raw)
	}
	if ov, err := repo.GetProviderOverride("custom-old"); err != nil || ov.GetHeaders()["X-Key"] != vaultTestHeader {
		t.Errorf("provider override = %v, %v", ov, err)
	}
	if got, err := repo.GetKV("totp", "config"); err != nil || got != vaultTestTotp {
		t.Errorf("totp config = %q, %v", got, err)
	}
	if got, err := repo.GetKVScope("jailbreak_sync"); err != nil || got["githubToken"] != vaultTestGithub {
		t.Errorf("github token = %v, %v", got, err)
	}
	proxyPoolCache.Delete(poolID)
	if pool, err := repo.GetProxyPool(poolID); err != nil || len(pool.URLs) != 1 || pool.URLs[0] != vaultTestProxy {
		t.Errorf("proxy pool = %+v, %v", pool, err)
	}
	if ids := repo.queryActivePoolIDs(); len(ids) != 1 {
		t.Errorf("active pools = %v, want the one pool", ids)
	}
	if err := repo.UpdateProxyPool(poolID, map[string]any{"name": "renamed"}); err != nil {
		t.Errorf("update pool: %v", err)
	}
	if list, err := repo.ListProxyPools(); err != nil || list[0]["proxyUrl"] != vaultTestProxy {
		t.Errorf("pool list = %v, %v", list, err)
	}
	if got, err := repo.GetFileContentForKey(ctx, "f1", "k1"); err != nil || string(got) != vaultTestUpload {
		t.Errorf("file content = %q, %v", got, err)
	}
	detail, err := repo.GetRequestDetailByID("d1")
	if err != nil {
		t.Fatal(err)
	}
	var want, have map[string]any
	_ = json.Unmarshal([]byte(vaultTestDetail), &want)
	_ = json.Unmarshal([]byte(detail), &have)
	if a, _ := json.Marshal(want, json.Deterministic(true)); true {
		if b, _ := json.Marshal(have, json.Deterministic(true)); string(a) != string(b) {
			t.Errorf("request detail = %s, want %s", b, a)
		}
	}
	rows, _, err := repo.GetRequestDetailsPaged(ctx, 10, 0, "")
	if err != nil || len(rows) != 1 || rows[0].LatencyTTFT != 12 {
		t.Errorf("request list = %+v, %v", rows, err)
	}
}

// assertNothingToSteal reads the database the way a thief would: as bytes.
func assertNothingToSteal(t *testing.T, repo *Repo, dir string) {
	t.Helper()
	if err := repo.ScrubDeletedSecrets(context.Background()); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if i := bytes.Index(content, []byte("LOOT")); i >= 0 {
			t.Errorf("%s holds a readable secret: %q", filepath.Base(path), content[max(0, i-20):min(len(content), i+20)])
		}
	}
}

func TestStoredSecretsAreUselessWithoutTheMasterKey(t *testing.T) {
	dir := t.TempDir()
	masterKeyEnv(t, 1)
	repo := vaultTestRepo(t, dir)
	if err := repo.AttachVault(context.Background(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	poolID := writeSecrets(t, repo)
	assertSecretsReadable(t, repo, poolID)
	assertNothingToSteal(t, repo, dir)
}

func TestUpgradeSealsWhatOlderVersionsStoredInTheClear(t *testing.T) {
	dir := t.TempDir()
	masterKeyEnv(t, 1)
	repo := vaultTestRepo(t, dir)
	poolID := writeSecrets(t, repo) // no vault yet: the old behaviour
	seedPlaintextConn(t, repo, "conn", "sk-LOOT-provider")

	ctx := context.Background()
	if err := repo.AttachVault(ctx, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.MigratePlaintextCredentials(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := repo.SealStoredSecrets(ctx); err != nil || n == 0 {
		t.Fatalf("SealStoredSecrets = %d, %v", n, err)
	}
	assertSecretsReadable(t, repo, poolID)
	assertNothingToSteal(t, repo, dir)
	if n, err := repo.SealStoredSecrets(ctx); err != nil || n != 0 {
		t.Errorf("second pass = %d, %v; want nothing left to do", n, err)
	}
	conn, err := repo.GetProviderConnectionByID("conn")
	if err != nil || !strings.Contains(conn.Data, "sk-LOOT-provider") {
		t.Errorf("the provider key does not read back: %v", err)
	}
}

func TestRotationMovesEverySecretToTheNewKey(t *testing.T) {
	dir := t.TempDir()
	masterKeyEnv(t, 1)
	repo := vaultTestRepo(t, dir)
	ctx := context.Background()
	if err := repo.AttachVault(ctx, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	poolID := writeSecrets(t, repo)
	newKey := bytes.Repeat([]byte{2}, vault.KeySize)
	if n, failures, err := repo.RotateMasterKey(ctx, newKey); err != nil || len(failures) != 0 || n == 0 {
		t.Fatalf("RotateMasterKey = %d, %v, %v", n, failures, err)
	}

	masterKeyEnv(t, 2) // the next start knows only the new key
	restarted := NewRepo(repo.RawDB())
	if err := restarted.AttachVault(ctx, t.TempDir()); err != nil {
		t.Fatalf("restart with the new key: %v", err)
	}
	assertSecretsReadable(t, restarted, poolID)
}

// Half a rotation is worse than none: the key must not change while one stored
// credential cannot follow it.
func TestRotationStopsWhenOneSecretCannotFollow(t *testing.T) {
	masterKeyEnv(t, 1)
	repo := vaultTestRepo(t, t.TempDir())
	ctx := context.Background()
	if err := repo.AttachVault(ctx, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	poolID := writeSecrets(t, repo)
	stranger, err := vault.New(bytes.Repeat([]byte{9}, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	seedPlaintextConn(t, repo, "stranger", "x")
	wrapped, ciphertext, err := stranger.Seal(`{"apiKey":"other"}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SetConnectionSealed(ctx, "stranger", SlotSecret, wrapped, ciphertext); err != nil {
		t.Fatal(err)
	}
	_, failures, err := repo.RotateMasterKey(ctx, bytes.Repeat([]byte{2}, vault.KeySize))
	if err != nil || len(failures) != 1 {
		t.Fatalf("RotateMasterKey failures = %v, %v; want the one unreadable credential", failures, err)
	}
	restarted := NewRepo(repo.RawDB())
	if err := restarted.AttachVault(ctx, t.TempDir()); err != nil {
		t.Fatalf("the old key must still work: %v", err)
	}
	assertSecretsReadable(t, restarted, poolID)
}

func TestAttachVaultRefusesAKeyThatDoesNotFit(t *testing.T) {
	ctx := context.Background()
	masterKeyEnv(t, 1)
	repo := vaultTestRepo(t, t.TempDir())
	if err := repo.AttachVault(ctx, t.TempDir()); err != nil {
		t.Fatal(err)
	}

	t.Run("another key", func(t *testing.T) {
		masterKeyEnv(t, 2)
		if err := NewRepo(repo.RawDB()).AttachVault(ctx, t.TempDir()); !errors.Is(err, ErrWrongMasterKey) {
			t.Fatalf("err = %v, want ErrWrongMasterKey", err)
		}
	})
	t.Run("malformed key", func(t *testing.T) {
		t.Setenv(vault.MasterKeyEnv, "not a key")
		if err := NewRepo(repo.RawDB()).AttachVault(ctx, t.TempDir()); err == nil {
			t.Fatal("a malformed key was accepted")
		}
	})
	t.Run("lost key file", func(t *testing.T) {
		t.Setenv(vault.MasterKeyEnv, "")
		dataDir := t.TempDir()
		if err := NewRepo(repo.RawDB()).AttachVault(ctx, dataDir); !errors.Is(err, vault.ErrKeyMissing) {
			t.Fatalf("err = %v, want ErrKeyMissing", err)
		}
		if _, err := os.Stat(filepath.Join(dataDir, vault.MasterKeyFilename)); !errors.Is(err, os.ErrNotExist) {
			t.Error("a new key was generated although the database needs the old one")
		}
	})
}

func TestMigrationLeavesNoReadableCopyBehind(t *testing.T) {
	repo, path := migrationEnv(t)
	seedPlaintextConn(t, repo, "conn-a", "sk-LOOT-provider")
	if _, err := repo.MigratePlaintextCredentials(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertNothingToSteal(t, repo, filepath.Dir(path))
}

func TestRenamingAProviderNodeKeepsItsSealedOverrides(t *testing.T) {
	masterKeyEnv(t, 1)
	dir := t.TempDir()
	repo := vaultTestRepo(t, dir)
	if err := repo.AttachVault(context.Background(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	writeSecrets(t, repo)
	tx, err := repo.RawDB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.renameSettingsProviderKeys(tx, "custom-old", "custom-new"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if ov, err := repo.GetProviderOverride("custom-new"); err != nil || ov.GetHeaders()["X-Key"] != vaultTestHeader {
		t.Errorf("override after the rename = %v, %v", ov, err)
	}
	assertNothingToSteal(t, repo, dir)
}
