package dashboard

import (
	"bytes"
	json "encoding/json/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/config"
	"9router/proxy/internal/vault"
)

// readableSecrets lists the files under dir that hold one of the fixture's
// credentials in readable form.
func readableSecrets(t *testing.T, dir string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(content, []byte("real-provider-key")) || bytes.Contains(content, []byte("user:pw@")) {
			found = append(found, filepath.Base(path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestSnapshotsAreEncryptedAndRestorable(t *testing.T) {
	f := newStepUpFixture(t)
	path, err := f.h.writeSnapshot(t.Context(), snapshotPrefixDaily, 7)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if found := readableSecrets(t, config.ResolveDataDir()); len(found) > 0 {
		t.Errorf("readable credentials in %v", found)
	}
	if bytes.Contains(body, []byte("providerConnections")) {
		t.Error("the snapshot shows its content")
	}
	if !completeSnapshot(path) {
		t.Error("retention does not recognise the encrypted snapshot")
	}

	if err := f.repo.DeleteProviderConnection("c1"); err != nil {
		t.Fatal(err)
	}
	if rec := f.send(http.MethodPost, "/api/settings/database", string(body), f.confirm(t, stepUpPassword)...); rec.Code != http.StatusOK {
		t.Fatalf("restore = %d %s", rec.Code, rec.Body.String())
	}
	conn, err := f.repo.GetProviderConnectionByID("c1")
	if err != nil || conn == nil || !strings.Contains(conn.Data, "real-provider-key") {
		t.Errorf("the provider key did not come back: %v", err)
	}
	if pool, err := f.repo.GetProxyPool(f.poolID); err != nil || pool.URLs[0] != "http://user:pw@203.0.113.5:3128" {
		t.Errorf("the proxy did not come back: %+v %v", pool, err)
	}
	if found := readableSecrets(t, config.ResolveDataDir()); len(found) > 0 {
		t.Errorf("the restore left readable credentials in %v", found)
	}
}

func TestOldReadableBackupsAreEncryptedInPlace(t *testing.T) {
	v, err := vault.New(make([]byte, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	snapshot := filepath.Join(dir, backupsDirName, snapshotPrefixDaily+"20260101T000000.000000000.json")
	copyPath := filepath.Join(dir, "db", "pre-vault-20260101-000000.sqlite")
	files := map[string]string{
		snapshot: `{"providerConnections":[{"apiKey":"real-provider-key"}]}`,
		copyPath: "SQLite format 3 real-provider-key",
	}
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 { // the second start finds nothing left to do
		if err := SealBackupFiles(v, dir); err != nil {
			t.Fatal(err)
		}
	}
	if found := readableSecrets(t, dir); len(found) > 0 {
		t.Errorf("still readable: %v", found)
	}
	newKey := bytes.Repeat([]byte{7}, vault.KeySize)
	if moved, err := RewrapBackupFiles(v, dir, newKey); err != nil || moved != 2 {
		t.Fatalf("RewrapBackupFiles = %d, %v", moved, err)
	}
	rotated, err := vault.New(newKey)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{snapshot: files[snapshot], copyPath + SealedCopySuffix: files[copyPath]} {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := OpenBackup(rotated, body); err != nil || string(got) != want {
			t.Errorf("%s reads back as %q, %v", filepath.Base(path), got, err)
		}
	}
}

// The file a browser downloads carries no credential of any kind, and putting
// it back on the same machine loses none.
func TestDownloadedBackupHoldsNoSettingsSecret(t *testing.T) {
	f := newStepUpFixture(t)
	if err := f.repo.UpdateSettingsRaw(map[string]any{
		"webhookUrl": "https://hooks.example.com/SECRET", "outboundProxyUrl": "http://u:SECRET@203.0.113.8:1",
		"providerOverrides": map[string]any{"openai": map[string]any{"headers": map[string]any{"X-Key": "SECRET"}}},
		"rtkEnabled":        true,
	}); err != nil {
		t.Fatal(err)
	}
	confirmed := f.confirm(t, stepUpPassword)
	rec := f.send(http.MethodGet, "/api/settings/database", "", confirmed...)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "SECRET") || !strings.Contains(string(openedBackup(t, f.repo, rec.Body.Bytes())), "rtkEnabled") {
		t.Fatalf("export = %d, holds a secret: %v", rec.Code, strings.Contains(rec.Body.String(), "SECRET"))
	}
	if rec := f.send(http.MethodPost, "/api/settings/database", rec.Body.String(), confirmed...); rec.Code != http.StatusOK {
		t.Fatalf("import = %d %s", rec.Code, rec.Body.String())
	}
	raw, err := f.repo.GetSettingsRaw()
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(raw)
	if got := strings.Count(string(encoded), "SECRET"); got != 3 {
		t.Errorf("%d of 3 settings secrets survived the round trip", got)
	}
	var stored string
	if err := f.repo.RawDB().QueryRow(`SELECT data FROM settings WHERE id = 1`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "SECRET") {
		t.Error("the import stored settings secrets in the clear")
	}
}

// A restore replaces the pool rows, so requests must stop using the old proxy.
func TestRestoreReplacesTheProxyInUse(t *testing.T) {
	f := newStepUpFixture(t)
	path, err := f.h.writeSnapshot(t.Context(), snapshotPrefixDaily, 7)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.UpdateProxyPool(f.poolID, map[string]any{"proxyUrl": "http://198.51.100.7:1"}); err != nil {
		t.Fatal(err)
	}
	if pool, err := f.repo.GetProxyPool(f.poolID); err != nil || pool.URLs[0] != "http://198.51.100.7:1" {
		t.Fatalf("pool before the restore: %+v %v", pool, err)
	}
	if rec := f.send(http.MethodPost, "/api/settings/database", string(body), f.confirm(t, stepUpPassword)...); rec.Code != http.StatusOK {
		t.Fatalf("restore = %d %s", rec.Code, rec.Body.String())
	}
	if pool, err := f.repo.GetProxyPool(f.poolID); err != nil || pool.URLs[0] != "http://user:pw@203.0.113.5:3128" {
		t.Errorf("still using the old proxy after the restore: %+v %v", pool, err)
	}
}

// A backup without settings must not leave the gateway without its password.
func TestRestoreWithoutSettingsKeepsThePassword(t *testing.T) {
	for _, payload := range []string{
		`{"providerConnections":[]}`,
		`{"settings":{},"providerConnections":[]}`,
		`{"settings":{"rtkEnabled":true},"providerConnections":[]}`,
	} {
		f := newStepUpFixture(t)
		allowWebChanges(t)
		if err := f.repo.UpdateSettingsRaw(map[string]any{"tokenVersion": 4, "audit_chain_key": "chain"}); err != nil {
			t.Fatal(err)
		}
		auth.LoadSessionEpoch(f.repo)
		token, err := auth.Sign(auth.Secret(), time.Now(), auth.TokenTTL)
		if err != nil {
			t.Fatal(err)
		}
		f.session.Value = token
		if rec := f.send(http.MethodPost, "/api/settings/database", payload, f.confirm(t, stepUpPassword)...); rec.Code != http.StatusOK {
			t.Fatalf("%s: restore = %d %s", payload, rec.Code, rec.Body.String())
		}
		raw, err := f.repo.GetSettingsRaw()
		if err != nil {
			t.Fatal(err)
		}
		if !f.h.verifyDashboardPassword(stepUpPassword) || raw["audit_chain_key"] != "chain" || auth.SessionTokenVersion(raw) != 4 {
			t.Errorf("%s: the restore dropped the password, audit key or session counter", payload)
		}
	}
}
