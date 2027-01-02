package dashboard

import (
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9router/proxy/internal/auth"
)

func postSetup(t *testing.T, h *DashboardHandler, password string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"password":` + mustJSON(t, password) + `}`
	req := httptest.NewRequest(http.MethodPost, "/api/setup", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:51000"
	req.Host = "127.0.0.1:20130"
	rec := httptest.NewRecorder()
	h.HandlePostSetup(rec, req)
	return rec
}

func TestHandlePostSetup_SetsPasswordAndIssuesSession(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	h := NewDashboardHandler(repo)
	rec := postSetup(t, h, "first-run-password")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/setup status = %d, want 200; body %s", rec.Code, rec.Body.String())
	}
	// The session cookie must be set: the operator lands in the dashboard they
	// just unlocked, without a second form.
	if len(rec.Result().Cookies()) == 0 {
		t.Fatalf("POST /api/setup set no session cookie")
	}

	// The stored hash must verify against the password that was sent.
	raw, err := repo.GetSettingsRaw()
	if err != nil {
		t.Fatalf("GetSettingsRaw: %v", err)
	}
	hash, _ := raw["password"].(string)
	if hash == "" {
		t.Fatalf("no password hash stored after setup")
	}
	if !auth.VerifyPassword("first-run-password", hash) {
		t.Fatalf("stored hash does not verify against the setup password")
	}

	// A second POST must be refused: the endpoint is not a password reset.
	rec2 := postSetup(t, h, "second-attempt")
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("second POST /api/setup status = %d, want 403", rec2.Code)
	}
}

func TestHandlePostSetup_RefusesRemotePeer(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	h := NewDashboardHandler(repo)
	body := `{"password":"first-run-password"}`
	req := httptest.NewRequest(http.MethodPost, "/api/setup", strings.NewReader(body))
	req.RemoteAddr = "192.0.2.10:51000" // TEST-NET-1, not loopback
	rec := httptest.NewRecorder()
	h.HandlePostSetup(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("remote POST /api/setup status = %d, want 403", rec.Code)
	}

	raw, err := repo.GetSettingsRaw()
	if err != nil {
		t.Fatalf("GetSettingsRaw: %v", err)
	}
	if hash, _ := raw["password"].(string); hash != "" {
		t.Fatalf("remote setup stored a password hash")
	}
}

func TestHandlePostSetup_RejectsShortPassword(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	h := NewDashboardHandler(repo)
	rec := postSetup(t, h, "short")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("short-password POST /api/setup status = %d, want 400", rec.Code)
	}
}

func TestHandleGetSetup_ReportsFreshAndConfigured(t *testing.T) {
	authTestEnv(t)
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	h := NewDashboardHandler(repo)

	req := httptest.NewRequest(http.MethodGet, "/api/setup", nil)
	req.RemoteAddr = "127.0.0.1:51000"
	req.Host = "127.0.0.1:20130"
	rec := httptest.NewRecorder()
	h.HandleGetSetup(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/setup status = %d, want 200", rec.Code)
	}
	var got struct {
		Status       bool   `json:"status"`
		Completed    bool   `json:"completed"`
		DatabaseType string `json:"databaseType"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !got.Status || got.Completed {
		t.Fatalf("fresh local install reported status=%v completed=%v, want true/false", got.Status, got.Completed)
	}
	if got.DatabaseType != "sqlite" {
		t.Fatalf("databaseType = %q, want sqlite", got.DatabaseType)
	}

	// A remote peer on a fresh install is refused by POST /api/setup, so GET must
	// also report status=false (T-07 alignment).
	remoteReq := httptest.NewRequest(http.MethodGet, "/api/setup", nil)
	remoteReq.RemoteAddr = "192.0.2.10:51000"
	remoteRec := httptest.NewRecorder()
	h.HandleGetSetup(remoteRec, remoteReq)
	var gotRemote struct {
		Status    bool `json:"status"`
		Completed bool `json:"completed"`
	}
	if err := json.Unmarshal(remoteRec.Body.Bytes(), &gotRemote); err != nil {
		t.Fatalf("decode remote response: %v", err)
	}
	if gotRemote.Status {
		t.Fatalf("remote peer fresh install reported status=true, want false")
	}

	// Once a password exists the wizard is done.
	storePassword(t, repo, "configured-password")
	rec2 := httptest.NewRecorder()
	h.HandleGetSetup(rec2, req)
	var got2 struct {
		Status    bool `json:"status"`
		Completed bool `json:"completed"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &got2); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got2.Status || !got2.Completed {
		t.Fatalf("configured install reported status=%v completed=%v, want false/true", got2.Status, got2.Completed)
	}
}

func TestHandleGetSetup_ReportsFreshWhenInitialPasswordUnset(t *testing.T) {
	authTestEnv(t)
	t.Setenv("INITIAL_PASSWORD", "")
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	h := NewDashboardHandler(repo)
	req := httptest.NewRequest(http.MethodGet, "/api/setup", nil)
	req.RemoteAddr = "127.0.0.1:51000"
	req.Host = "127.0.0.1:20130"
	rec := httptest.NewRecorder()
	h.HandleGetSetup(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/setup status = %d, want 200", rec.Code)
	}
	var got struct {
		Status bool `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !got.Status {
		t.Fatalf("fresh install with INITIAL_PASSWORD empty: status = false, want true")
	}
}

func TestHandlePostSetup_RefusesWhenInitialPasswordSet(t *testing.T) {
	authTestEnv(t)
	t.Setenv("INITIAL_PASSWORD", "configured-by-operator")
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	h := NewDashboardHandler(repo)
	rec := postSetup(t, h, "any-password")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST /api/setup (INITIAL_PASSWORD set) = %d, want 403", rec.Code)
	}
	raw, err := repo.GetSettingsRaw()
	if err != nil {
		t.Fatalf("GetSettingsRaw: %v", err)
	}
	if hash, _ := raw["password"].(string); hash != "" {
		t.Fatalf("setup with INITIAL_PASSWORD set stored a password hash")
	}
}

// The wizard gate rides on /api/auth/status. A remote peer on a fresh install
// must see requestIsLocal=false so the login form shows instead of a wizard
// the server would refuse; the no-INITIAL_PASSWORD remote case is the default
// deployment and locks the operator out if the gate is wrong.
func TestHandleAuthStatus_ReportsRequestIsLocal(t *testing.T) {
	authTestEnv(t)
	t.Setenv("INITIAL_PASSWORD", "")
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	h := NewDashboardHandler(repo)

	local := httptest.NewRequest(http.MethodGet, "/api/auth/status", nil)
	local.RemoteAddr = "127.0.0.1:51000"
	local.Host = "127.0.0.1:20130"
	rec := httptest.NewRecorder()
	h.HandleAuthStatus(rec, local)
	var status map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &status)
	if status["needsSetup"] != true {
		t.Errorf("loopback peer fresh install: needsSetup = %v, want true", status["needsSetup"])
	}
	if _, leaked := status["requestIsLocal"]; leaked {
		t.Errorf("anonymous /api/auth/status leaked requestIsLocal = %v", status["requestIsLocal"])
	}

	remote := httptest.NewRequest(http.MethodGet, "/api/auth/status", nil)
	remote.RemoteAddr = "192.0.2.10:51000"
	rec2 := httptest.NewRecorder()
	h.HandleAuthStatus(rec2, remote)
	status = map[string]any{}
	_ = json.Unmarshal(rec2.Body.Bytes(), &status)
	if status["needsSetup"] != false {
		t.Errorf("remote peer fresh install: needsSetup = %v, want false", status["needsSetup"])
	}
}

func TestNodeRequestIsLocal_BehindProxyAndCloudflare(t *testing.T) {
	tests := []struct {
		name            string
		remoteAddr      string
		trustedProxies  string
		trustCloudflare string
		headers         map[string]string
		wantLocal       bool
	}{
		{
			name:       "direct loopback without proxy headers",
			remoteAddr: "127.0.0.1:51000",
			wantLocal:  true,
		},
		{
			name:            "loopback socket behind trusted proxy and cloudflare",
			remoteAddr:      "127.0.0.1:51000",
			trustedProxies:  "127.0.0.1/32,::1/128",
			trustCloudflare: "true",
			headers: map[string]string{
				"X-Forwarded-For":  "172.70.80.126",
				"CF-Connecting-IP": "203.0.113.10",
			},
			wantLocal: false,
		},
		{
			name:       "loopback socket with X-Forwarded-For and no TRUST_PROXY",
			remoteAddr: "127.0.0.1:51000",
			headers: map[string]string{
				"X-Forwarded-For": "203.0.113.10",
			},
			wantLocal: false,
		},
		{
			name:       "loopback socket with non-loopback CF-Connecting-IP and no trust env",
			remoteAddr: "127.0.0.1:51000",
			headers: map[string]string{
				"CF-Connecting-IP": "203.0.113.10",
			},
			wantLocal: false,
		},
		{
			name:       "non-loopback socket with spoofed X-Forwarded-For loopback",
			remoteAddr: "192.0.2.10:51000",
			headers: map[string]string{
				"X-Forwarded-For": "127.0.0.1",
			},
			wantLocal: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TRUST_PROXY", "")
			t.Setenv("TRUSTED_PROXIES", tt.trustedProxies)
			t.Setenv("TRUST_CLOUDFLARE", tt.trustCloudflare)
			req := httptest.NewRequest(http.MethodGet, "/api/auth/status", nil)
			req.RemoteAddr = tt.remoteAddr
			req.Host = "127.0.0.1:20130"
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			if got := nodeRequestIsLocal(req); got != tt.wantLocal {
				t.Errorf("nodeRequestIsLocal() = %v, want %v", got, tt.wantLocal)
			}
		})
	}
}

func TestHandleAuthLogin_ProxiedRemoteDefaultPasswordRefused(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	t.Setenv("INITIAL_PASSWORD", "")
	t.Setenv("TRUST_PROXY", "")
	t.Setenv("TRUSTED_PROXIES", "127.0.0.1/32,::1/128")
	t.Setenv("TRUST_CLOUDFLARE", "true")
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	h := NewDashboardHandler(repo)

	statusReq := httptest.NewRequest(http.MethodGet, "/api/auth/status", nil)
	statusReq.RemoteAddr = "127.0.0.1:51000"
	statusReq.Header.Set("X-Forwarded-For", "172.70.80.126")
	statusReq.Header.Set("CF-Connecting-IP", "203.0.113.10")
	statusRec := httptest.NewRecorder()
	h.HandleAuthStatus(statusRec, statusReq)
	var status map[string]any
	if err := json.Unmarshal(statusRec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status["needsSetup"] != false {
		t.Errorf("proxied remote: needsSetup = %v, want false", status["needsSetup"])
	}

	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"password":"123456"}`))
	loginReq.RemoteAddr = "127.0.0.1:51000"
	loginReq.Header.Set("X-Forwarded-For", "172.70.80.126")
	loginReq.Header.Set("CF-Connecting-IP", "203.0.113.10")
	loginRec := httptest.NewRecorder()
	h.HandleAuthLogin(loginRec, loginReq)
	if loginRec.Code != http.StatusForbidden {
		t.Fatalf("proxied remote default login status = %d, want 403: %s", loginRec.Code, loginRec.Body.String())
	}
	var loginResp map[string]any
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginResp); err != nil {
		t.Fatalf("decode login response: %v", err)
	}
	if loginResp["mustChangePassword"] != true {
		t.Errorf("mustChangePassword = %v, want true", loginResp["mustChangePassword"])
	}
}

// A cross-site form POST (CSRF) must be refused even from a loopback peer.
func TestHandlePostSetup_RefusesCrossSiteOrigin(t *testing.T) {
	authTestEnv(t)
	t.Setenv("INITIAL_PASSWORD", "")
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	h := NewDashboardHandler(repo)
	req := httptest.NewRequest(http.MethodPost, "/api/setup", strings.NewReader(`{"password":"first-run-password"}`))
	req.RemoteAddr = "127.0.0.1:51000"
	req.Host = "127.0.0.1:20130"
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	h.HandlePostSetup(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site POST /api/setup = %d, want 403", rec.Code)
	}
	raw, err := repo.GetSettingsRaw()
	if err != nil {
		t.Fatalf("GetSettingsRaw: %v", err)
	}
	if hash, _ := raw["password"].(string); hash != "" {
		t.Fatalf("cross-site setup stored a password hash")
	}
}

// Skip stores no password and turns the login requirement off: the two facts
// are one decision, and a stored hash would contradict the toggle.
func TestHandlePostSetupSkipPassword(t *testing.T) {
	authTestEnv(t)
	t.Setenv("INITIAL_PASSWORD", "")
	auth.ResetLoginLimiter()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	h := NewDashboardHandler(repo)
	req := httptest.NewRequest(http.MethodPost, "/api/setup", strings.NewReader(`{"skipPassword":true}`))
	req.RemoteAddr = "127.0.0.1:51000"
	req.Host = "127.0.0.1:20130"
	rec := httptest.NewRecorder()
	h.HandlePostSetup(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/setup (skip) = %d, want 200; body %s", rec.Code, rec.Body.String())
	}

	raw, err := repo.GetSettingsRaw()
	if err != nil {
		t.Fatalf("GetSettingsRaw: %v", err)
	}
	if v, ok := raw["requireLogin"].(bool); !ok || v {
		t.Fatalf("requireLogin = %v after skip, want false", raw["requireLogin"])
	}
	if hash, _ := raw["password"].(string); hash != "" {
		t.Fatalf("skip stored a password hash")
	}

	// And the second POST is still refused — skip is not a reset.
	again := httptest.NewRequest(http.MethodPost, "/api/setup", strings.NewReader(`{"skipPassword":true}`))
	again.RemoteAddr = "127.0.0.1:51000"
	again.Host = "127.0.0.1:20130"
	rec2 := httptest.NewRecorder()
	h.HandlePostSetup(rec2, again)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("second skip POST = %d, want 403", rec2.Code)
	}
}

// A local reverse proxy that forgets X-Forwarded-For still forwards the public
// Host header, and DNS rebinding sends a non-loopback Host to 127.0.0.1. Both
// must be treated as remote so setup and local-only bypasses stay closed.
func TestHandlePostSetup_RefusesNonLoopbackHostWithoutProxyHeaders(t *testing.T) {
	authTestEnv(t)
	t.Setenv("INITIAL_PASSWORD", "")
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodPost, "/api/setup", strings.NewReader(`{"password":"first-run-password"}`))
	req.RemoteAddr = "127.0.0.1:51000"
	req.Host = "router.example.com"
	if nodeRequestIsLocal(req) {
		t.Fatalf("nodeRequestIsLocal() = true for loopback peer with Host router.example.com, want false")
	}

	h := NewDashboardHandler(repo)
	rec := httptest.NewRecorder()
	h.HandlePostSetup(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST /api/setup with non-loopback Host = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	raw, err := repo.GetSettingsRaw()
	if err != nil {
		t.Fatalf("GetSettingsRaw: %v", err)
	}
	if hash, _ := raw["password"].(string); hash != "" {
		t.Fatalf("setup with non-loopback Host stored a password hash")
	}
}
