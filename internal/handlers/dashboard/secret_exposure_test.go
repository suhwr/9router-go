package dashboard

import (
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/vault"
)

func backupAs(t *testing.T, router http.Handler, method, body string, edit func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/settings/database", strings.NewReader(body))
	req.RemoteAddr = "203.0.113.9:1"
	edit(req)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// A signed-in browser can still back up and restore, but the file holds no
// usable credential, and restoring it does not lose the ones already here.
func TestBackupOverTheWebCarriesNoCredentials(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		authTestEnv(t)
		auth.ResetLoginLimiter()
		repo, cleanup := setupSettingsTestDB(t)
		defer cleanup()
		if !encrypted {
			// Credentials written before the vault existed.
			repo.SetVault(nil)
		}
		router := setupTestRouter(repo)
		storePassword(t, repo, "correct-horse")
		const data = `{"apiKey":"plain-api-key","refreshToken":"plain-refresh","idToken":"plain-id",` +
			`"providerSpecificData":{"clientSecret":"plain-client","region":"eu"},"model":"keep-me"}`
		if err := repo.CreateProviderConnectionFull(t.Context(), "c1", "openai", "oauth", "One", nil, data); err != nil {
			t.Fatal(err)
		}
		attachTestVault(t, repo)
		withPassword := func(r *http.Request) { r.Header.Set(passwordHeader, "correct-horse") }

		rec := backupAs(t, router, http.MethodGet, "", withPassword)
		if rec.Code != http.StatusOK {
			t.Fatalf("encrypted=%v: export = %d", encrypted, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "plain-") {
			t.Errorf("encrypted=%v: the web backup holds a credential", encrypted)
		}
		if !strings.Contains(string(openedBackup(t, repo, rec.Body.Bytes())), "keep-me") {
			t.Errorf("encrypted=%v: the backup lost ordinary fields", encrypted)
		}

		if rec := backupAs(t, router, http.MethodPost, rec.Body.String(), withPassword); rec.Code != http.StatusOK {
			t.Fatalf("encrypted=%v: import = %d %s", encrypted, rec.Code, rec.Body.String())
		}
		conn, err := repo.GetProviderConnectionByID("c1")
		if err != nil || conn == nil {
			t.Fatal(err)
		}
		for _, want := range []string{"plain-api-key", "plain-refresh", "plain-id", "plain-client", "keep-me", "eu"} {
			if !strings.Contains(conn.Data, want) {
				t.Errorf("encrypted=%v: %s was lost in the round trip", encrypted, want)
			}
		}
	}
}

// Everything a dashboard writer stores has to stay encrypted.
func TestTogglingMediaKeepsCredentialsEncrypted(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	v, err := vault.New(make([]byte, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	repo.SetVault(v)
	if err := repo.CreateProviderConnectionFull(t.Context(), "c1", "openai", "oauth", "One", nil,
		`{"accessToken":"plain-access","idToken":"plain-id","refreshToken":"plain-refresh"}`); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetConnectionMediaEnabled("c1", false); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetConnectionDisabledKinds("c1", []string{"tts"}); err != nil {
		t.Fatal(err)
	}
	// A refresh that only knows the new access token must not drop the rest.
	if err := repo.UpdateConnectionData(t.Context(), "c1", `{"accessToken":"plain-newer"}`); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := repo.RawDB().QueryRow(`SELECT data FROM providerConnections`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "plain-") {
		t.Errorf("a credential was stored in the clear: %s", raw)
	}
	conn, _ := repo.GetProviderConnectionByID("c1")
	for _, want := range []string{"plain-newer", "plain-id", "plain-refresh"} {
		if !strings.Contains(conn.Data, want) {
			t.Errorf("%s was lost", want)
		}
	}
}

func TestSettingsNeverReturnServerSecrets(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	router := setupTestRouter(repo)
	secrets := map[string]any{}
	for _, key := range secretSettingKeys {
		secrets[key] = "value-of-" + key
	}
	if err := repo.UpdateSettingsRaw(secrets); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	if strings.Contains(rec.Body.String(), "value-of-") {
		t.Errorf("GET /api/settings returned a server secret: %s", rec.Body.String())
	}
	body, _ := json.Marshal(map[string]any{"audit_chain_key": "forged"})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(string(body))))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("replacing the audit key = %d, want 400", rec.Code)
	}
}

// Guessing through the backup header counts toward the same lockout as the
// login form, and the lockout then holds even for the right password.
func TestBackupHeaderSharesTheLoginLockout(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	t.Cleanup(auth.ResetLoginLimiter)
	repo, cleanup := setupSettingsTestDB(t)
	defer cleanup()
	router := setupTestRouter(repo)
	storePassword(t, repo, "correct-horse")
	for range 5 {
		backupAs(t, router, http.MethodGet, "", func(r *http.Request) { r.Header.Set(passwordHeader, "guess") })
	}
	rec := backupAs(t, router, http.MethodGet, "", func(r *http.Request) { r.Header.Set(passwordHeader, "correct-horse") })
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("after five wrong guesses the export answered %d, want 401", rec.Code)
	}
}

// K-04: reordering connections must never return plaintext credentials.
func TestReorderConnectionsSanitizesSecrets(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	if err := repo.CreateProviderConnectionFull(t.Context(), "c1", "openai", "apiKey", "One", nil,
		`{"apiKey":"sk-secret-reorder-1234","accessToken":"at-secret-1234","refreshToken":"rt-secret-1234","idToken":"id-secret-1234","providerSpecificData":{"cookie":"sess=secret"}}`); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateProviderConnectionFull(t.Context(), "c2", "openai", "apiKey", "Two", nil,
		`{"apiKey":"sk-secret-reorder-5678"}`); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Post("/api/connections/{id}/reorder", NewDashboardHandler(repo).HandleReorderConnection)
	req := httptest.NewRequest(http.MethodPost, "/api/connections/c1/reorder", strings.NewReader(`{"direction":"down"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reorder status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, secret := range []string{"sk-secret-reorder-1234", "sk-secret-reorder-5678", "at-secret-1234", "rt-secret-1234", "id-secret-1234", "sess=secret"} {
		if strings.Contains(body, secret) {
			t.Errorf("reorder response leaked secret %q", secret)
		}
	}
}
