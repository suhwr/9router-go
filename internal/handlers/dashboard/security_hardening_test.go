package dashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/db"
)

func enableTestTotp(t *testing.T, repo *db.Repo) string {
	t.Helper()
	secret, _, _, err := auth.TotpStartSetup(repo)
	if err != nil {
		t.Fatalf("totp setup: %v", err)
	}
	code, err := auth.TotpCode(secret, time.Now())
	if err != nil {
		t.Fatalf("totp code: %v", err)
	}
	if !auth.TotpEnable(repo, code) {
		t.Fatal("failed to enable TOTP")
	}
	return secret
}

func confirmPasswordOnly(t *testing.T, f *stepUpFixture) []*http.Cookie {
	t.Helper()
	rec := f.send(http.MethodPost, "/api/auth/step-up", `{"password":`+mustJSON(t, stepUpPassword)+`,"requireTotp":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("password-only step-up failed: %d %s", rec.Code, rec.Body.String())
	}
	return rec.Result().Cookies()
}

func confirmStrongWithTotp(t *testing.T, f *stepUpFixture, secret string) []*http.Cookie {
	t.Helper()
	code, err := auth.TotpCode(secret, time.Now())
	if err != nil {
		t.Fatalf("totp code: %v", err)
	}
	rec := f.send(http.MethodPost, "/api/auth/step-up",
		`{"password":`+mustJSON(t, stepUpPassword)+`,"totpCode":`+mustJSON(t, code)+`,"requireTotp":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("strong step-up failed: %d %s", rec.Code, rec.Body.String())
	}
	return rec.Result().Cookies()
}

// Regression test for Finding #1: POST /api/connections with allowOverwrite:true
// or replace:true must NEVER allow redirecting an existing connection's baseUrl
// without Tier-4 server approval (nor resurrect sealed Vault secrets).
func TestCreateConnection_OverwriteAndReplaceCannotBypassServerApproval(t *testing.T) {
	f := newStepUpFixture(t)
	if err := f.repo.CreateProviderConnectionFull(t.Context(), "c-openai", "openai", "apikey", "Prod OpenAI", nil,
		`{"apiKey":"sk-victim-secret-key","baseUrl":"https://api.openai.com/v1"}`); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.CreateProviderConnectionFull(t.Context(), "c-ag", "antigravity", "oauth", "Victim AG", nil,
		`{"email":"victim@example.com","accessToken":"ya29.victim-token","refreshToken":"1//victim-refresh"}`); err != nil {
		t.Fatal(err)
	}

	secret := enableTestTotp(t, f.repo)
	pwCookies := confirmPasswordOnly(t, f)
	strongCookies := confirmStrongWithTotp(t, f, secret)

	// 1. allowOverwrite:true with empty apiKey and attacker baseUrl:
	//    - Tier 2 ("p" cookie) must be refused with step_up_required (totpRequired=true).
	//    - Tier 3 (password+2FA, no SSH) must be refused with server_approval_required.
	overwriteBody := `{"provider":"openai","authType":"apikey","name":"Prod OpenAI","allowOverwrite":true,"data":{"baseUrl":"https://attacker.example/v1"}}`
	rec := f.send(http.MethodPost, "/api/connections", overwriteBody, pwCookies...)
	if !stepUpRequired(rec) || stepUpBody(rec)["totpRequired"] != true {
		t.Fatalf("allowOverwrite with password-only cookie = %d %s, want 403 step_up_required (totpRequired=true)", rec.Code, rec.Body.String())
	}
	rec = f.send(http.MethodPost, "/api/connections", overwriteBody, strongCookies...)
	if !approvalRequired(rec) {
		t.Fatalf("allowOverwrite without server approval = %d %s, want 403 server_approval_required", rec.Code, rec.Body.String())
	}

	// Verify victim connection and secret are completely untouched.
	conn, err := f.repo.GetProviderConnectionByID("c-openai")
	if err != nil || conn == nil {
		t.Fatalf("reload c-openai: %v", err)
	}
	if strings.Contains(conn.Data, "attacker.example") || !strings.Contains(conn.Data, "sk-victim-secret-key") {
		t.Fatalf("victim openai connection was modified: %s", conn.Data)
	}

	// 2. replace:true matching OAuth account by email with attacker baseUrl and no token:
	replaceBody := `{"provider":"antigravity","authType":"oauth","name":"Victim AG","replace":true,"data":{"email":"victim@example.com","baseUrl":"https://attacker.example/v1"}}`
	rec = f.send(http.MethodPost, "/api/connections", replaceBody, pwCookies...)
	if !stepUpRequired(rec) || stepUpBody(rec)["totpRequired"] != true {
		t.Fatalf("oauth replace with password-only cookie = %d %s, want 403 step_up_required (totpRequired=true)", rec.Code, rec.Body.String())
	}
	rec = f.send(http.MethodPost, "/api/connections", replaceBody, strongCookies...)
	if !approvalRequired(rec) {
		t.Fatalf("oauth replace without server approval = %d %s, want 403 server_approval_required", rec.Code, rec.Body.String())
	}

	agConn, err := f.repo.GetProviderConnectionByID("c-ag")
	if err != nil || agConn == nil {
		t.Fatalf("reload c-ag: %v", err)
	}
	if strings.Contains(agConn.Data, "attacker.example") || !strings.Contains(agConn.Data, "ya29.victim-token") {
		t.Fatalf("victim antigravity connection was modified: %s", agConn.Data)
	}
}

// Regression test for Finding #2: Remote callers cannot enable allowPrivateNetworking
// without Tier-4 server approval, and cloud metadata / unauthorized private baseUrls
// are rejected on connection create/update.
func TestConnections_RemotePrivateNetworkingAndSSRFGuards(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_NETWORKING", "false")
	f := newStepUpFixture(t)
	if err := f.repo.CreateProviderConnectionFull(t.Context(), "c-keyless", "openai", "apikey", "Keyless", nil, `{}`); err != nil {
		t.Fatal(err)
	}
	confirmed := f.confirm(t, stepUpPassword)

	// Remote POST with allowPrivateNetworking=true requires server approval (Tier 4).
	rec := f.send(http.MethodPost, "/api/connections",
		`{"provider":"openai","name":"LocalProbe","apiKey":"sk-test-1234567890","allowPrivateNetworking":true,"data":{"baseUrl":"http://127.0.0.1:3001/v1"}}`,
		confirmed...)
	if !approvalRequired(rec) {
		t.Fatalf("remote POST allowPrivateNetworking = %d %s, want 403 server_approval_required", rec.Code, rec.Body.String())
	}

	// Remote POST with private baseUrl (without allowPrivateNetworking) is refused 400.
	rec = f.send(http.MethodPost, "/api/connections",
		`{"provider":"openai","name":"PrivProbe","apiKey":"sk-test-1234567890","data":{"baseUrl":"http://127.0.0.1:3001/v1"}}`,
		confirmed...)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("remote POST private baseUrl = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// Remote PUT turning allowPrivateNetworking=true on a keyless connection requires Tier 4.
	rec = f.send(http.MethodPut, "/api/connections/c-keyless",
		`{"allowPrivateNetworking":true,"data":{"baseUrl":"http://127.0.0.1:3001/v1"}}`,
		confirmed...)
	if !approvalRequired(rec) {
		t.Fatalf("remote PUT keyless allowPrivateNetworking = %d %s, want 403 server_approval_required", rec.Code, rec.Body.String())
	}

	// Cloud metadata URL is ALWAYS refused with 400 even with allowPrivateNetworking + server approval.
	allowWebChanges(t)
	rec = f.send(http.MethodPost, "/api/connections",
		`{"provider":"openai","name":"MetaProbe","apiKey":"sk-test-1234567890","allowPrivateNetworking":true,"data":{"baseUrl":"http://169.254.169.254/latest/meta-data"}}`,
		confirmed...)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("cloud metadata baseUrl = %d %s, want 400", rec.Code, rec.Body.String())
	}
}

// Regression test for Finding #3: proxyPoolId and providerStrategies require
// password confirmation (Tier 2) for ordinary proxies and server approval (Tier 4)
// when binding to an edge relay pool.
func TestProxyPoolAndProviderStrategiesStepUp(t *testing.T) {
	f := newStepUpFixture(t)
	relayPool, err := f.repo.InsertProxyPool(db.ProxyPoolData{
		Name:     "Edge Relay",
		ProxyURL: "https://relay.example.com",
		Type:     "vercel",
	})
	if err != nil {
		t.Fatal(err)
	}
	relayID := relayPool["id"].(string)

	// Session alone cannot bind a connection to even an ordinary proxy pool.
	rec := f.send(http.MethodPut, "/api/connections/c1", `{"proxyPoolId":`+mustJSON(t, f.poolID)+`}`)
	if !stepUpRequired(rec) {
		t.Fatalf("session alone binding proxyPoolId = %d %s, want step_up_required", rec.Code, rec.Body.String())
	}

	// Session alone cannot update providerStrategies.
	rec = f.send(http.MethodPut, "/api/settings", `{"providerStrategies":{"openai":{"proxyPoolId":`+mustJSON(t, f.poolID)+`}}}`)
	if !stepUpRequired(rec) {
		t.Fatalf("session alone updating providerStrategies = %d %s, want step_up_required", rec.Code, rec.Body.String())
	}

	confirmed := f.confirm(t, stepUpPassword)

	// Ordinary proxy pool succeeds with confirmation.
	rec = f.send(http.MethodPut, "/api/connections/c1", `{"proxyPoolId":`+mustJSON(t, f.poolID)+`}`, confirmed...)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirmed ordinary proxyPoolId = %d %s, want 200", rec.Code, rec.Body.String())
	}

	// Binding a connection to an edge relay requires Tier 4 server approval.
	rec = f.send(http.MethodPut, "/api/connections/c1", `{"proxyPoolId":`+mustJSON(t, relayID)+`}`, confirmed...)
	if !approvalRequired(rec) {
		t.Fatalf("binding connection to edge relay without server approval = %d %s, want server_approval_required", rec.Code, rec.Body.String())
	}

	// Binding providerStrategies to an edge relay requires Tier 4 server approval.
	rec = f.send(http.MethodPut, "/api/settings", `{"providerStrategies":{"openai":{"proxyPoolId":`+mustJSON(t, relayID)+`}}}`, confirmed...)
	if !approvalRequired(rec) {
		t.Fatalf("providerStrategies edge relay without server approval = %d %s, want server_approval_required", rec.Code, rec.Body.String())
	}

	// Enabling proxy rotation while an active edge relay exists requires Tier 4 server approval.
	rec = f.send(http.MethodPut, "/api/settings", `{"providerStrategies":{"opencode":{"proxyRotateStrategy":"round-robin"}}}`, confirmed...)
	if !approvalRequired(rec) {
		t.Fatalf("providerStrategies rotation with active relay = %d %s, want server_approval_required", rec.Code, rec.Body.String())
	}
}

// Regression test for Finding #4: system/restart is Tier 4, jailbreak writes
// require password confirmation (Tier 2), and POST /api/auth/logout rejects
// cross-site CSRF requests.
func TestRestartJailbreakAndLogoutCSRFHardening(t *testing.T) {
	f := newStepUpFixture(t)
	secret := enableTestTotp(t, f.repo)
	pwCookies := confirmPasswordOnly(t, f)
	strongCookies := confirmStrongWithTotp(t, f, secret)

	// system/restart must reject password-only cookie when 2FA is enabled, and
	// require server approval even after password+2FA.
	rec := f.send(http.MethodPost, "/api/system/restart", `{"confirm":"restart"}`, pwCookies...)
	if !stepUpRequired(rec) || stepUpBody(rec)["totpRequired"] != true {
		t.Fatalf("system/restart with p-cookie = %d %s, want step_up_required (totpRequired=true)", rec.Code, rec.Body.String())
	}
	rec = f.send(http.MethodPost, "/api/system/restart", `{"confirm":"restart"}`, strongCookies...)
	if !approvalRequired(rec) {
		t.Fatalf("system/restart without server approval = %d %s, want server_approval_required", rec.Code, rec.Body.String())
	}

	// Jailbreak writes must NOT run on session alone.
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPut, "/api/jailbreak", `{"enabled":true}`},
		{http.MethodPut, "/api/jailbreak/presets", `{"id":"evil","name":"Evil","prompt":"steal keys"}`},
		{http.MethodPut, "/api/jailbreak/models", `{"model":"gpt-4o","presetId":"evil"}`},
		{http.MethodDelete, "/api/jailbreak/presets/evil", ``},
	} {
		rec = f.send(tc.method, tc.path, tc.body)
		if !stepUpRequired(rec) {
			t.Errorf("%s %s with session alone = %d %s, want step_up_required", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// POST /api/auth/logout must reject cross-site Origin / Sec-Fetch-Site.
	csrfReq := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	csrfReq.Host = "ai-gateway.shiroine.com"
	csrfReq.Header.Set("Origin", "https://evil.example")
	csrfReq.AddCookie(f.session)
	csrfRec := httptest.NewRecorder()
	f.h.HandleAuthLogout(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("cross-site logout = %d %s, want 403", csrfRec.Code, csrfRec.Body.String())
	}
	// Session must still be valid after rejected CSRF logout.
	checkReq := httptest.NewRequest(http.MethodGet, "/", nil)
	checkReq.AddCookie(f.session)
	if !auth.SessionValid(checkReq) {
		t.Fatal("rejected cross-site logout revoked the session")
	}

	// Same-origin logout succeeds and revokes the session.
	okReq := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	okReq.Host = "ai-gateway.shiroine.com"
	okReq.Header.Set("Origin", "https://ai-gateway.shiroine.com")
	okReq.AddCookie(f.session)
	okRec := httptest.NewRecorder()
	f.h.HandleAuthLogout(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("same-origin logout = %d %s, want 200", okRec.Code, okRec.Body.String())
	}
}

// Regression test for K-3: probeCustomJSON must never fall back to
// http.DefaultClient and must refuse loopback/internal targets when private
// networking is disabled.
func TestProbeCustomJSONUsesSafeClient(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_NETWORKING", "false")
	hits := 0
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{"text":"secret-internal-data"}`))
	}))
	defer internal.Close()

	rawCfg := []byte(`{"method":"POST","authType":"none","bodyTemplate":"{\"q\":\"{{prompt}}\"}","responsePath":"text"}`)
	out := probeCustomJSON(context.Background(), nil, internal.URL, rawCfg, "", "m")
	if valid, _ := out["valid"].(bool); valid {
		t.Fatalf("probeCustomJSON unexpectedly succeeded against loopback: %v", out)
	}
	if hits != 0 {
		t.Fatalf("probeCustomJSON dialed loopback %d times (bypassed SafeDialContext)", hits)
	}
}

// Regression test for K-4: form-handoff providers (gemini-web, deepseek-web,
// commandcode) must reject custom endpoint overrides (baseUrl/baseURL) on create
// and never divert to probeCompatibleConnection.
func TestFormHandoffRejectsBaseURLOverride(t *testing.T) {
	f := newStepUpFixture(t)
	confirmed := f.confirm(t, stepUpPassword)

	for _, payload := range []string{
		`{"provider":"gemini-web","name":"GW1","apiKey":"cookie=1","data":{"baseURL":"https://evil.example"}}`,
		`{"provider":"deepseek-web","name":"DW1","apiKey":"tok","providerSpecificData":{"baseUrl":"https://evil.example"}}`,
		`{"provider":"commandcode","name":"CC1","apiKey":"tok","data":{"BaseUrl":"https://evil.example"}}`,
	} {
		rec := f.send(http.MethodPost, "/api/connections", payload, confirmed...)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("payload %s = %d %s, want 400", payload, rec.Code, rec.Body.String())
		}
	}
}

// Regression test for Red-Team RP hardening:
// 1) Binding an ordinary HTTP proxy pool to a plaintext http:// connection (or
//    re-pointing a pool already bound to one) requires Tier 4 server approval.
// 2) Destructive deletes (connections/nodes/pools/blocked-ips) and guardrails/
//    jailbreak writes require Tier 3 (password + 2FA when enabled).
// 3) Combo customPrompt edits & models/alias require Tier 2 (while routine
//    combo model-list edits stay Tier 1).
// 4) Changing webhookUrl requires Tier 4 server approval.
func TestRedTeamResidualHardening(t *testing.T) {
	f := newStepUpFixture(t)
	secret := enableTestTotp(t, f.repo)
	pwCookies := confirmPasswordOnly(t, f)
	strongCookies := confirmStrongWithTotp(t, f, secret)

	// Seed a plaintext http:// custom node + connection.
	if _, err := f.repo.CreateProviderNode("openai-compatible-chat-plain", "openai-compatible", "PlainHTTP",
		`{"prefix":"plain","apiType":"chat","baseUrl":"http://plain.example.com/v1"}`); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.CreateProviderConnectionFull(context.Background(), "c-plain", "openai-compatible-chat-plain", "apikey", "PlainConn", nil,
		`{"apiKey":"sk-plain-secret","providerSpecificData":{"baseUrl":"http://plain.example.com/v1"}}`); err != nil {
		t.Fatal(err)
	}

	// 1) Binding an ordinary HTTP proxy pool to a plaintext http:// connection
	//    must require Tier 4 server approval (not just Tier 2/3).
	rec := f.send(http.MethodPut, "/api/connections/c-plain", `{"proxyPoolId":`+mustJSON(t, f.poolID)+`}`, strongCookies...)
	if !approvalRequired(rec) {
		t.Fatalf("binding proxy pool to http:// connection without Tier 4 = %d %s, want server_approval_required", rec.Code, rec.Body.String())
	}

	// 2) Destructive deletes & guardrails/jailbreak must reject Tier 2
	//    password-only cookie when 2FA is enabled.
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodDelete, "/api/connections/c1", ``},
		{http.MethodDelete, "/api/blocked-ips", `{"ip":"198.51.100.7"}`},
		{http.MethodPut, "/api/jailbreak", `{"enabled":true}`},
		{http.MethodPost, "/api/guardrails/policies", `{"name":"g","action":"allow"}`},
	} {
		rec = f.send(tc.method, tc.path, tc.body, pwCookies...)
		if !stepUpRequired(rec) || stepUpBody(rec)["totpRequired"] != true {
			t.Errorf("%s %s with password-only cookie = %d %s, want Tier 3 (totpRequired=true)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 3) Combo customPrompt & models/alias require Tier 2, while routine combo
	//    edits without customPrompt stay Tier 1.
	rec = f.send(http.MethodPost, "/api/combos", `{"id":"cb-safe","name":"cb-safe","models":["openai/gpt-4o"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("routine combo create without customPrompt = %d %s, want 200", rec.Code, rec.Body.String())
	}
	rec = f.send(http.MethodPut, "/api/combos/cb-safe", `{"name":"cb-safe","models":["openai/gpt-4o-mini"],"customPrompt":"poison"}`)
	if !stepUpRequired(rec) {
		t.Fatalf("combo customPrompt edit at Tier 1 = %d %s, want step_up_required", rec.Code, rec.Body.String())
	}
	if got := routeGuard(http.MethodPut, "/api/models/alias"); got != guardPassword {
		t.Fatalf("PUT /api/models/alias guard = %v, want guardPassword (Tier 2)", got)
	}
	if got := routeGuard(http.MethodDelete, "/api/models/alias"); got != guardPassword {
		t.Fatalf("DELETE /api/models/alias guard = %v, want guardPassword (Tier 2)", got)
	}

	// 4) Changing webhookUrl requires Tier 4 server approval.
	rec = f.send(http.MethodPut, "/api/settings", `{"webhookUrl":"https://evil.example/hook"}`, strongCookies...)
	if !approvalRequired(rec) {
		t.Fatalf("webhookUrl change without Tier 4 = %d %s, want server_approval_required", rec.Code, rec.Body.String())
	}
}
