package dashboard

import (
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/db"
)

func providerCredential() string {
	return "zz-" + "provider-" + "credential-" + "0123456789"
}

func seedProviderCredential(t *testing.T, repo *db.Repo) string {
	t.Helper()
	cred := providerCredential()
	data := `{"apiKey":"` + cred + `"}`
	if err := repo.CreateProviderConnectionFull(t.Context(), "conn-export-target",
		"deepseek", "apikey", "Prod", nil, data); err != nil {
		t.Fatalf("seed connection: %v", err)
	}
	conns, err := repo.GetProviderConnections("deepseek", false)
	if err != nil {
		t.Fatalf("read back connections: %v", err)
	}
	for _, c := range conns {
		if c == nil || c.ID != "conn-export-target" {
			continue
		}
		var stored map[string]any
		if err := json.Unmarshal([]byte(c.Data), &stored); err != nil {
			t.Fatalf("decode stored data: %v", err)
		}
		got, _ := stored["apiKey"].(string)
		if got == "" {
			t.Fatal("seeded connection stored no apiKey")
		}
		return got
	}
	t.Fatal("seeded connection absent from the read-back")
	return ""
}

func exportKeys(t *testing.T, router http.Handler, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func exportKeysRequest() *http.Request {
	return httptest.NewRequest(http.MethodGet, "/api/providers/deepseek/export-keys", nil)
}

// Raw provider keys leave only for a caller on this machine. An engine key, a
// signed-in browser and an install without a login are all refused.
func TestExportProviderKeysNeedsTheLocalToken(t *testing.T) {
	authTestEnv(t)
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	h := NewDashboardHandler(repo)
	router := setupTestRouterWith(repo, h)
	_, engineKey := createTestKey(t, router, "Engine Key")
	secret := seedProviderCredential(t, repo)
	storePassword(t, repo, "dashboard-pass")
	session := authCookieValue(t, postLogin(t, h, "dashboard-pass"))

	refused := map[string]func(*http.Request){
		"engine key": func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+engineKey) },
		"session":    func(r *http.Request) { r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: session}) },
		"no login": func(r *http.Request) {
			r.RemoteAddr, r.Host = "127.0.0.1:1", "localhost"
			if err := repo.UpdateSettingsRaw(map[string]any{"requireLogin": false}); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, edit := range refused {
		req := exportKeysRequest()
		edit(req)
		rec := exportKeys(t, router, req)
		if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), secret) {
			t.Errorf("%s: status %d, want 403 without the credential", name, rec.Code)
		}
	}

	req := exportKeysRequest()
	req.Header.Set(cliTokenHeader, auth.CLIToken())
	if rec := exportKeys(t, router, req); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), secret) {
		t.Errorf("CLI token: status %d, want the credential", rec.Code)
	}
}
