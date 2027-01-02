package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/db"
	"9router/proxy/internal/handlers/media"
)

// publicRoutes is the complete list of routes an anonymous remote caller may
// reach. Everything else must refuse. A new public route has to be added here
// on purpose, which is the point: forgetting a gate fails the build.
var publicRoutes = map[string]bool{
	"/":                           true,
	"/login":                      true,
	"/callback":                   true,
	"/add":                        true,
	"/media":                      true,
	"/media-providers/*":          true,
	"/media-providers/web":        true,
	"/connections":                true,
	"/combos":                     true,
	"/analytics":                  true,
	"/terminal":                   true,
	"/keys":                       true,
	"/settings":                   true,
	"/providers":                  true,
	"/usage":                      true,
	"/quota":                      true,
	"/assets/*":                   true,
	"/providers/*":                true,
	"/icons/*":                    true,
	"/favicon.ico":                true,
	"/favicon.svg":                true,
	"/icons.svg":                  true,
	"/sw.js":                      true,
	"/manifest.webmanifest":       true,
	"/manifest.json":              true,
	"/uploads/*":                  true,
	"/health":                     true,
	"/api/health":                 true,
	"/robots.txt":                 true,
	"/.well-known/security.txt":   true,
	"/version":                    true,
	"/api/version":                true,
	"/api/hello":                  true,
	"/api/auth/status":            true,
	"/api/auth/login":             true,
	"/api/auth/logout":            true,
	"/api/auth/oidc/start":        true,
	"/api/auth/oidc/callback":     true,
	"/api/auth/saml/start":        true,
	"/api/auth/saml/acs":          true,
	"/api/auth/saml/metadata":     true,
	"/api/auth/sso/totp":          true, // second step of an SSO login; needs the pending cookie
	"/api/settings/require-login": true,
	"/api/setup":                  true,
}

// engineKeyRoutes are the /api paths mounted for engine clients on purpose.
var engineKeyRoutes = map[string]bool{
	"/api/chat": true, "/api/tags": true, "/api/models": true,
	"/api/v1/models": true, "/api/v1/models/*": true,
}

// handlerGatedRoutes have no gate in the router because the handler checks the
// caller itself.
var handlerGatedRoutes = map[string]string{
	media.VideoBridgeExtractPath: "loopback peer plus the per-process broker token",
}

// boundaryCase is one mounted route. gate is the route's real middleware chain
// in front of a stand-in handler, so a missing gate shows up as "reached"
// without running an update, a tunnel or an install on the test machine.
type boundaryCase struct {
	method, pattern, path string
	gate                  http.Handler
}

func boundaryRouter(t *testing.T) (*chi.Mux, *db.Repo, string) {
	t.Helper()
	t.Setenv("JWT_SECRET", "boundary-test-secret-0123456789abcdef")
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TRUSTED_PROXIES", "")
	t.Setenv("TRUST_CLOUDFLARE", "")
	database, cleanup := setupTestDB(t)
	t.Cleanup(cleanup)
	repo := db.NewRepo(database)
	router := chi.NewRouter()
	SetupServerRouter(router, repo, nil)
	const key = "sk-boundary-0123456789abcdef0123456789"
	if err := repo.CreateApiKey("boundary-key", key, "boundary", ""); err != nil {
		t.Fatalf("create key: %v", err)
	}
	return router, repo, key
}

func boundaryCases(t *testing.T, router *chi.Mux) []boundaryCase {
	t.Helper()
	var cases []boundaryCase
	err := chi.Walk(router, func(method, pattern string, _ http.Handler, mws ...func(http.Handler) http.Handler) error {
		path := pattern
		for strings.Contains(path, "{") {
			start, end := strings.Index(path, "{"), strings.Index(path, "}")
			path = path[:start] + "x" + path[end+1:]
		}
		cases = append(cases, boundaryCase{
			method: method, pattern: pattern, path: strings.ReplaceAll(path, "*", "x"),
			gate: chi.Chain(mws...).HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusTeapot)
			}),
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if len(cases) < 300 {
		t.Fatalf("walked only %d routes; the real router was not mounted", len(cases))
	}
	return cases
}

// isPreflight matches the CORS answers for the model list. They carry no data
// and a browser cannot authenticate them.
func (c boundaryCase) isPreflight() bool {
	return c.method == http.MethodOptions && (c.pattern == "/tags" || c.pattern == "/api/tags")
}

// request carries the pattern the router would have found, since only the
// middleware runs.
func (c boundaryCase) request() *http.Request {
	req := httptest.NewRequest(c.method, c.path, strings.NewReader("{}"))
	req.RemoteAddr = "203.0.113.9:4444"
	found := chi.NewRouteContext()
	found.RoutePatterns = []string{c.pattern}
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, found))
}

func (c boundaryCase) reached(edit func(*http.Request)) bool {
	req := c.request()
	if edit != nil {
		edit(req)
	}
	rec := httptest.NewRecorder()
	c.gate.ServeHTTP(rec, req)
	return rec.Code == http.StatusTeapot
}

// Turning login off must not matter to a remote caller, so the walk runs under
// both settings.
func TestAnonymousRemoteCallerIsRefusedEverywhere(t *testing.T) {
	for _, requireLogin := range []bool{true, false} {
		router, repo, _ := boundaryRouter(t)
		if err := repo.UpdateSettingsRaw(map[string]any{"requireLogin": requireLogin}); err != nil {
			t.Fatal(err)
		}
		for _, c := range boundaryCases(t, router) {
			if publicRoutes[c.pattern] || handlerGatedRoutes[c.pattern] != "" || c.isPreflight() {
				continue
			}
			if c.reached(nil) {
				t.Errorf("requireLogin=%v: anonymous %s %s reached the handler", requireLogin, c.method, c.pattern)
			}
		}
	}
}

// modelAPIRoutes are the first path segments a client application needs. A route
// outside this list, engineKeyRoutes and the public ones must refuse its key.
var modelAPIRoutes = map[string]bool{
	"audio": true, "batches": true, "changelog": true, "chat": true, "embeddings": true,
	"files": true, "images": true, "mcp": true, "me": true, "messages": true, "moderations": true, "models": true,
	"multimodal-embeddings": true, "rerank": true, "responses": true, "scrape": true,
	"search": true, "systemone": true, "tags": true, "videos": true, "web": true,
}

// An engine key belongs to a client application. It opens the model API and
// nothing that manages the gateway, whatever prefix the route is mounted under.
func TestEngineKeyIsRefusedOnManagementRoutes(t *testing.T) {
	router, _, key := boundaryRouter(t)
	for _, c := range boundaryCases(t, router) {
		path := strings.TrimPrefix(strings.TrimPrefix(c.pattern, "/v1beta"), "/v1")
		segment, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
		if publicRoutes[c.pattern] || handlerGatedRoutes[c.pattern] != "" || engineKeyRoutes[c.pattern] ||
			modelAPIRoutes[segment] {
			continue
		}
		if c.reached(func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+key) }) {
			t.Errorf("engine key reached %s %s", c.method, c.pattern)
		}
	}
}

func TestEngineKeyCannotDisableLogin(t *testing.T) {
	router, repo, key := boundaryRouter(t)
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodPost} {
		req := httptest.NewRequest(method, "/api/settings", strings.NewReader(`{"requireLogin":false}`))
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code < 400 {
			t.Errorf("%s /api/settings with an engine key = %d", method, rec.Code)
		}
	}
	if !auth.RequireLogin(repo) {
		t.Fatal("an engine key turned dashboard login off")
	}
}

// A stolen session must not be able to open the dashboard for everyone.
func TestRemoteSessionCannotDisableLogin(t *testing.T) {
	router, repo, _ := boundaryRouter(t)
	token, err := auth.Sign(auth.Secret(), time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	put := func(body, peer string) int {
		req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body))
		req.RemoteAddr, req.Host = peer, "localhost"
		req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := put(`{"requireLogin":false}`, "203.0.113.9:1"); code != http.StatusForbidden {
		t.Errorf("remote session disabling login = %d, want 403", code)
	}
	if !auth.RequireLogin(repo) {
		t.Fatal("login was disabled by a remote session")
	}
	// The settings page always sends the current value along with the rest.
	if code := put(`{"requireLogin":true,"sessionTimeout":"1h"}`, "203.0.113.9:1"); code != http.StatusOK {
		t.Errorf("remote save that keeps login on = %d, want 200", code)
	}
	if code := put(`{"requireLogin":false}`, "127.0.0.1:1"); code != http.StatusOK {
		t.Errorf("local session disabling login = %d, want 200", code)
	}
}

// The password can only be reset with the local command, never over HTTP, no
// matter how local the request looks.
func TestPasswordResetIsNotServedOverHTTP(t *testing.T) {
	router, repo, _ := boundaryRouter(t)
	if err := repo.UpdateSettingsRaw(map[string]any{"password": "stored-hash"}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/reset-password", strings.NewReader(`{"confirm":true}`))
	req.RemoteAddr = "127.0.0.1:1"
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code < 400 {
		t.Errorf("reset over HTTP = %d", rec.Code)
	}
	raw, _ := repo.GetSettingsRaw()
	if raw["password"] != "stored-hash" {
		t.Fatal("the stored password was cleared over HTTP")
	}
}

// The backup password header must not be a way around the login lockout, and
// the well-known default must never open the backup.
func TestBackupPasswordHeaderIsNotAnOracle(t *testing.T) {
	router, _, _ := boundaryRouter(t)
	auth.ResetLoginLimiter()
	t.Cleanup(auth.ResetLoginLimiter)
	for i := range 8 {
		req := httptest.NewRequest(http.MethodGet, "/api/settings/database", nil)
		req.RemoteAddr = "203.0.113.9:4444"
		req.Header.Set("x-9r-password", "123456")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code < 400 {
			t.Fatalf("attempt %d: default password exported the database (%d)", i, rec.Code)
		}
	}
}

// Permanent regression tests for security hardening: CSRF enforcement,
// mutating OAuth GET->POST conversion, always-protected local credential
// endpoints, and JWT revocation on logout.
func TestMutatingOAuthRoutesRejectGET(t *testing.T) {
	router, _, _ := boundaryRouter(t)
	tok := auth.CLIToken()
	for _, path := range []string{
		"/api/oauth/cursor/auto-import",
		"/api/oauth/kiro/auto-import",
		"/api/oauth/commandcode/auto-import",
		"/api/oauth/codex/start-proxy",
		"/api/oauth/codex/stop-proxy",
		"/api/oauth/chatgpt/start-proxy",
		"/api/oauth/chatgpt/stop-proxy",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set(auth.CLITokenHeader, tok)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s = %d, want 405 Method Not Allowed", path, rec.Code)
		}
	}
}

func TestAlwaysProtectedLocalCredentialAndVaultRoutes(t *testing.T) {
	router, repo, clientKey := boundaryRouter(t)
	_ = repo.UpdateSettingsRaw(map[string]any{"requireLogin": false})
	for _, path := range []string{
		"/api/providers/gemini-web/import-chrome",
		"/api/providers/deepseek-web/import-chrome",
		"/api/providers/gemini-web/browser-login",
		"/api/providers/deepseek-web/browser-login",
	} {
		for _, mode := range []string{"anon", "client-key"} {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
			req.RemoteAddr = "203.0.113.9:1234"
			req.Header.Set("Content-Type", "application/json")
			if mode == "client-key" {
				req.Header.Set("Authorization", "Bearer "+clientKey)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("POST %s (%s) = %d, want 401", path, mode, rec.Code)
			}
		}
	}
}

func TestDashboardCSRFBlocksCrossSiteMutations(t *testing.T) {
	router, _, _ := boundaryRouter(t)
	tok, err := auth.Sign(auth.Secret(), time.Now(), auth.TokenTTL)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name        string
		secFetch    string
		origin      string
		contentType string
	}{
		{"cross-site sec-fetch-site", "cross-site", "", "application/json"},
		{"foreign origin", "", "https://evil.example", "application/json"},
		{"null origin", "", "null", "application/json"},
		{"text/plain simple request", "", "", "text/plain"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"requireLogin":true}`))
			req.Host = "dashboard.local"
			req.Header.Set("Content-Type", tc.contentType)
			if tc.secFetch != "" {
				req.Header.Set("Sec-Fetch-Site", tc.secFetch)
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: tok})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("status = %d, want 403 (%s)", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestLogoutRevokesJWTImmediately(t *testing.T) {
	router, _, _ := boundaryRouter(t)
	tok, err := auth.Sign(auth.Secret(), time.Now(), auth.TokenTTL)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: tok})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout status = %d, want 200", rec.Code)
	}
	if auth.Verify(tok, auth.Secret()) {
		t.Fatal("logged-out JWT must fail Verify immediately")
	}
}
