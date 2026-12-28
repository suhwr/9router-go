package dashboard

import (
	"context"
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/browserlogin"
	"9router/proxy/internal/db"
	"9router/proxy/internal/vault"
)

func attachTestVault(t *testing.T, repo *db.Repo) {
	t.Helper()
	v, err := vault.New(make([]byte, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	repo.SetVault(v)
}

// openedBackup is the content of a downloaded backup, which must be encrypted.
func openedBackup(t *testing.T, repo *db.Repo, body []byte) []byte {
	t.Helper()
	if strings.Contains(string(body), "providerConnections") {
		t.Fatal("the download is readable")
	}
	plain, err := OpenBackup(repo.Vault(), body)
	if err != nil {
		t.Fatal(err)
	}
	return plain
}

// The file is for restoring only: nothing in it can be read, not even names,
// whoever downloads it. Restored here, everything comes back.
func TestDownloadedBackupIsUnreadableAndRestorable(t *testing.T) {
	f := newStepUpFixture(t)
	confirmed := f.confirm(t, stepUpPassword)
	backup := f.send(http.MethodGet, "/api/settings/database", "", confirmed...).Body.String()
	for _, readable := range []string{"real-provider-key", "api.example.com", "user:pw", "203.0.113.5", `"One"`, "settings"} {
		if strings.Contains(backup, readable) {
			t.Errorf("the download shows %q", readable)
		}
	}
	for _, table := range []string{"providerConnections", "proxyPools"} {
		if _, err := f.repo.RawDB().Exec("DELETE FROM " + table); err != nil {
			t.Fatal(err)
		}
	}
	if rec := f.send(http.MethodPost, "/api/settings/database", backup, confirmed...); rec.Code != http.StatusOK {
		t.Fatalf("restore = %d %s", rec.Code, rec.Body.String())
	}
	conn, err := f.repo.GetProviderConnectionByID("c1")
	if err != nil || conn == nil || !strings.Contains(conn.Data, "real-provider-key") {
		t.Errorf("the provider key did not come back (%v)", err)
	}
	var pool string
	if err := f.repo.RawDB().QueryRow("SELECT data FROM proxyPools WHERE id = ?", f.poolID).Scan(&pool); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.repo.OpenPoolData(pool), "user:pw@") {
		t.Error("the proxy password did not come back")
	}
}

func TestBackupIsRefusedWithoutAMasterKey(t *testing.T) {
	f := newStepUpFixture(t)
	confirmed := f.confirm(t, stepUpPassword)
	f.repo.SetVault(nil)
	rec := f.send(http.MethodGet, "/api/settings/database", "", confirmed...)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("download = %d, want 503", rec.Code)
	}
}

// Even the token that proves access to the gateway machine gets no key over HTTP.
func TestNoRequestReadsAStoredKey(t *testing.T) {
	f := newStepUpFixture(t)
	// A row from before keys were hashed.
	if _, err := f.repo.RawDB().Exec(`INSERT INTO apiKeys (id, key, name, isActive, createdAt) VALUES ('old', 'sk-old-readable-gateway-key', 'old', 1, '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	router := setupTestRouter(f.repo)
	for _, path := range []string{"/api/providers/openai-compatible-chat-x/export-keys", "/api/keys", "/api/providers", "/api/connections", "/api/settings", "/api/proxy-pools"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set(cliTokenHeader, auth.CLIToken())
		for _, c := range append(f.confirm(t, stepUpPassword), f.session) {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		for _, secret := range []string{"real-provider-key", "sk-old-readable-gateway-key", "user:pw@"} {
			if strings.Contains(rec.Body.String(), secret) {
				t.Errorf("GET %s returns %s", path, secret)
			}
		}
	}
}

// A sign-in captured in the gateway's browser reaches the form encrypted, and
// only the provider it belongs to can store it.
func TestCapturedSignInIsEncryptedAndStillUsable(t *testing.T) {
	f := newStepUpFixture(t)
	previous := browserLoginRun
	t.Cleanup(func() { browserLoginRun = previous })
	browserLoginRun = func(context.Context) (*browserlogin.Result, error) {
		return &browserlogin.Result{CookieHeader: "__Secure-1PSID=psid; __Secure-1PSIDTS=ts"}, nil
	}
	rec := httptest.NewRecorder()
	f.h.HandleGeminiWebBrowserLogin(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	var answer struct {
		Cookie string `json:"cookie"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || answer.Cookie == "" {
		t.Fatalf("answer = %d (%v)", rec.Code, err)
	}
	if strings.Contains(rec.Body.String(), "psid") {
		t.Error("the answer shows the session")
	}

	confirmed := f.confirm(t, stepUpPassword)
	create := func(provider string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"id": "new-" + provider, "provider": provider, "authType": "apikey", "name": provider, "apiKey": answer.Cookie})
		return f.send(http.MethodPost, "/api/connections", string(body), confirmed...)
	}
	if rec := create("openai"); rec.Code != http.StatusBadRequest {
		t.Errorf("another provider took the session: %d", rec.Code)
	}
	if rec := create("gemini-web"); rec.Code != http.StatusOK {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	conn, err := f.repo.GetProviderConnectionByID("new-gemini-web")
	if err != nil || conn == nil || !strings.Contains(conn.Data, "__Secure-1PSID=psid") {
		t.Errorf("the session was not stored (%v)", err)
	}
}

func sealingHandler(t *testing.T) *DashboardHandler {
	t.Helper()
	repo, cleanup := setupTestDB(t)
	t.Cleanup(cleanup)
	attachTestVault(t, repo)
	return NewDashboardHandler(repo)
}

// openedAnswer is one credential of a captured sign-in, as the gateway reads it.
func openedAnswer(t *testing.T, h *DashboardHandler, rec *httptest.ResponseRecorder, name string) string {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode the answer: %v", err)
	}
	sealed, _ := out[name].(string)
	if sealed != "" && !vault.IsSealedText(sealed) {
		t.Fatalf("%s is readable in the answer", name)
	}
	plain, err := h.Repo.Vault().OpenText(vault.FormHandoffPurpose, sealed)
	if err != nil {
		t.Fatal(err)
	}
	return plain
}
