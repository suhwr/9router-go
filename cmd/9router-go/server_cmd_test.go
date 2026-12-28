package main

import (
	"bytes"
	"encoding/base64"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"9router/proxy/internal/audit"
	"9router/proxy/internal/db"
	"9router/proxy/internal/handlers/dashboard"
	"9router/proxy/internal/vault"
	"9router/proxy/internal/webchanges"
)

func testKey(b byte) string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, vault.KeySize))
}

func runApp(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	app := newApp("9router-go")
	app.Writer = &out
	err := app.Run(append([]string{"9router-go"}, args...))
	return out.String(), err
}

// freePort keeps the "is the gateway running" check away from a real gateway.
func freePort(t *testing.T) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PORT", strconv.Itoa(l.Addr().(*net.TCPAddr).Port))
	_ = l.Close()
}

// openAs reads the data the way the service would after a start with env.
func openAs(t *testing.T, repo *db.Repo, dir, current, previous string) *db.Repo {
	t.Helper()
	t.Setenv(vault.MasterKeyEnv, current)
	t.Setenv(vault.PreviousMasterKeyEnv, previous)
	next := db.NewRepo(repo.RawDB())
	if err := next.AttachVault(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	return next
}

func providerKey(t *testing.T, repo *db.Repo) string {
	t.Helper()
	conn, err := repo.GetProviderConnectionByID("c1")
	if err != nil {
		t.Fatal(err)
	}
	return conn.Data
}

func rotationFixture(t *testing.T) (dir, envFile, backup string, repo *db.Repo) {
	t.Helper()
	dir, plain := recoveryFixture(t)
	freePort(t)
	repo = openAs(t, plain, dir, testKey(1), "")
	if err := repo.CreateProviderConnectionFull(t.Context(), "c1", "openai", "apikey", "One", nil, `{"apiKey":"fake-provider-key"}`); err != nil {
		t.Fatal(err)
	}
	copyText, err := repo.Vault().SealText("backup", "old database")
	if err != nil {
		t.Fatal(err)
	}
	backup = filepath.Join(dir, "pre-vault-1.sqlite"+dashboard.SealedCopySuffix)
	envFile = filepath.Join(t.TempDir(), "vault.env")
	for path, content := range map[string]string{
		backup:  copyText,
		envFile: "# keep me\nOTHER=1\n" + vault.MasterKeyEnv + "=" + testKey(1) + "\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, envFile, backup, repo
}

func TestRotateKeyMovesEverythingAndUpdatesTheServiceFile(t *testing.T) {
	dir, envFile, backup, repo := rotationFixture(t)
	t.Setenv(vault.MasterKeyEnv, "") // a normal shell does not have the key
	out, err := runApp(t, "rotate-key", "--env-file", envFile)
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	current, _ := envFileValue(content, vault.MasterKeyEnv)
	previous, _ := envFileValue(content, vault.PreviousMasterKeyEnv)
	if current == "" || current == testKey(1) || previous != testKey(1) {
		t.Fatal("the service file does not hold the new key and the old one")
	}
	if !strings.HasPrefix(string(content), "# keep me\nOTHER=1\n") {
		t.Error("other lines of the service file changed")
	}
	if strings.Contains(out, current) || strings.Contains(out, previous) {
		t.Error("a key was printed")
	}
	// The new key alone opens everything.
	restarted := openAs(t, repo, dir, current, "")
	if !strings.Contains(providerKey(t, restarted), "fake-provider-key") {
		t.Error("the provider key does not open with the new key")
	}
	sealed, _ := os.ReadFile(backup)
	if plain, err := dashboard.OpenBackup(restarted.Vault(), sealed); err != nil || string(plain) != "old database" {
		t.Errorf("the backup does not open with the new key: %v", err)
	}
	if old, err := vault.New(bytes.Repeat([]byte{1}, vault.KeySize)); err != nil {
		t.Fatal(err)
	} else if _, err := dashboard.OpenBackup(old, sealed); err == nil {
		t.Error("the old key still opens the backup")
	}
	retired := restarted.RetiredAuditKeys()
	if len(retired) != 1 || !bytes.Equal(retired[0], audit.DeriveKey(bytes.Repeat([]byte{1}, vault.KeySize))) {
		t.Error("the audit log can no longer be verified")
	}

	// A second change must not lose anything either.
	if _, err := runApp(t, "rotate-key", "--env-file", envFile); err != nil {
		t.Fatal(err)
	}
	content, _ = os.ReadFile(envFile)
	newest, _ := envFileValue(content, vault.MasterKeyEnv)
	if newest == current || !strings.Contains(providerKey(t, openAs(t, repo, dir, newest, "")), "fake-provider-key") {
		t.Error("the second change lost the provider key")
	}
}

// The service file changes first, so this is what a crash leaves behind.
func TestRotateKeyContinuesAfterAnInterruption(t *testing.T) {
	dir, envFile, _, repo := rotationFixture(t)
	content, _ := os.ReadFile(envFile)
	if err := os.WriteFile(envFile, withKeys(content, testKey(2), testKey(1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(providerKey(t, openAs(t, repo, dir, testKey(2), testKey(1))), "fake-provider-key") {
		t.Fatal("the gateway cannot open its data after an interrupted change")
	}
	if _, err := runApp(t, "rotate-key", "--env-file", envFile); err != nil {
		t.Fatal(err)
	}
	content, _ = os.ReadFile(envFile)
	newest, _ := envFileValue(content, vault.MasterKeyEnv)
	if !strings.Contains(providerKey(t, openAs(t, repo, dir, newest, "")), "fake-provider-key") {
		t.Error("the provider key was lost")
	}
}

func TestRotateKeyRefusesWhatItCannotFinish(t *testing.T) {
	dir, envFile, _, repo := rotationFixture(t)
	before, _ := os.ReadFile(envFile)

	t.Run("no service file named", func(t *testing.T) {
		if _, err := runApp(t, "rotate-key"); err == nil || !strings.Contains(err.Error(), "--env-file") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("gateway still running", func(t *testing.T) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		t.Setenv("PORT", strconv.Itoa(l.Addr().(*net.TCPAddr).Port))
		if _, err := runApp(t, "rotate-key", "--env-file", envFile); err == nil || !strings.Contains(err.Error(), "running") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("a secret nobody can open", func(t *testing.T) {
		stranger, err := vault.New(bytes.Repeat([]byte{9}, vault.KeySize))
		if err != nil {
			t.Fatal(err)
		}
		wrapped, ciphertext, err := stranger.Seal(`{"apiKey":"x"}`)
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.CreateProviderConnectionFull(t.Context(), "c2", "openai", "apikey", "Two", nil, `{}`); err != nil {
			t.Fatal(err)
		}
		if err := repo.SetConnectionSealed(t.Context(), "c2", db.SlotSecret, wrapped, ciphertext); err != nil {
			t.Fatal(err)
		}
		if _, err := runApp(t, "rotate-key", "--env-file", envFile); err == nil {
			t.Error("the change was reported as done")
		}
	})
	if after, _ := os.ReadFile(envFile); !bytes.Equal(before, after) {
		t.Error("the service file changed")
	}
	if !strings.Contains(providerKey(t, openAs(t, repo, dir, testKey(1), "")), "fake-provider-key") {
		t.Error("the old key no longer opens the provider key")
	}
}

func TestRotateKeyInTheDataDirectory(t *testing.T) {
	dir, plain := recoveryFixture(t)
	freePort(t)
	t.Setenv(vault.PreviousMasterKeyEnv, "")
	repo := openAs(t, plain, dir, "", "")
	if err := repo.CreateProviderConnectionFull(t.Context(), "c1", "openai", "apikey", "One", nil, `{"apiKey":"fake-provider-key"}`); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dir, vault.MasterKeyFilename)
	first, _ := os.ReadFile(keyFile)
	for range 2 {
		if _, err := runApp(t, "rotate-key"); err != nil {
			t.Fatal(err)
		}
	}
	content, _ := os.ReadFile(keyFile)
	newest := strings.Fields(string(content))[0]
	if newest == strings.TrimSpace(string(first)) || !strings.Contains(providerKey(t, openAs(t, repo, dir, newest, "")), "fake-provider-key") {
		t.Error("the new key alone does not open the provider key")
	}
}

func TestAllowWebChangesOpensAndClosesTheDoor(t *testing.T) {
	dir, _ := recoveryFixture(t)
	if _, err := runApp(t, "allow-web-changes", "--minutes", "5"); err != nil {
		t.Fatal(err)
	}
	if now := time.Now(); !webchanges.Allowed(dir, now) || webchanges.Allowed(dir, now.Add(6*time.Minute)) {
		t.Error("the permission does not last five minutes")
	}
	if _, err := runApp(t, "allow-web-changes", "--stop"); err != nil || webchanges.Allowed(dir, time.Now()) {
		t.Errorf("still allowed: %v", err)
	}
	t.Setenv("DATA_DIR", t.TempDir())
	if _, err := runApp(t, "allow-web-changes"); err == nil {
		t.Error("a permission in an unused directory was reported as given")
	}
}
