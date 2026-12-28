package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/config"
	"9router/proxy/internal/db"
	"9router/proxy/internal/vault"
)

func recoveryFixture(t *testing.T) (dataDir string, repo *db.Repo) {
	t.Helper()
	dataDir = t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv(vault.MasterKeyEnv, "")
	path := config.LoadConfig().DatabasePath
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	database, err := db.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.EnsureCoreSchema(database); err != nil {
		t.Fatal(err)
	}
	return dataDir, db.NewRepo(database)
}

func TestDisableTotpRecoversALockedOutOwner(t *testing.T) {
	_, repo := recoveryFixture(t)
	if err := repo.SetKV("totp", "config", `{"enabled":true`); err != nil {
		t.Fatal(err)
	}
	if !auth.TotpEnabled(repo) {
		t.Fatal("the fixture is not locked out")
	}
	app := newApp("9router-go")
	app.Writer = &bytes.Buffer{}
	if err := app.Run([]string{"9router-go", "disable-totp"}); err != nil {
		t.Fatal(err)
	}
	if auth.TotpEnabled(repo) {
		t.Error("the second factor is still on")
	}
}

func TestOpenBackupNeedsTheMasterKey(t *testing.T) {
	dataDir, _ := recoveryFixture(t)
	v, err := vault.Load(dataDir, false)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := v.SealText("backup", `{"settings":{}}`)
	if err != nil {
		t.Fatal(err)
	}
	in, out := filepath.Join(dataDir, "old.sqlite.sealed"), filepath.Join(dataDir, "plain")
	if err := os.WriteFile(in, []byte(sealed), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func() error {
		app := newApp("9router-go")
		app.Writer = &bytes.Buffer{}
		return app.Run([]string{"9router-go", "open-backup", in, out})
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil || string(got) != `{"settings":{}}` {
		t.Errorf("opened backup = %q, %v", got, err)
	}
	if info, err := os.Stat(out); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the readable copy is open to others: %v %v", info, err)
	}
	if err := run(); err == nil {
		t.Error("an existing file was overwritten")
	}

	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dataDir, vault.MasterKeyFilename)); err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil {
		t.Error("the backup opened without its key")
	}
	if _, err := os.Stat(filepath.Join(dataDir, vault.MasterKeyFilename)); err == nil {
		t.Error("the command created a new master key")
	}
}
