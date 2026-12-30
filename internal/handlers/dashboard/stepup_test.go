package dashboard

import (
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/db"
	"9router/proxy/internal/vault"

	"github.com/go-chi/chi/v5"
)

const stepUpPassword = "correct-horse-battery"

// stepUpFixture is a gateway with one provider key, one custom provider and one
// proxy, plus the cookies of a login that is no longer fresh.
type stepUpFixture struct {
	h       *DashboardHandler
	repo    *db.Repo
	router  http.Handler
	poolID  string
	session *http.Cookie
}

func newStepUpFixture(t *testing.T) *stepUpFixture {
	t.Helper()
	authTestEnv(t)
	auth.ResetLoginLimiter()
	repo, cleanup := setupSettingsTestDB(t)
	t.Cleanup(cleanup)
	if err := db.EnsureCoreSchema(repo.RawDB()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { auth.SetSessionEpoch(0, "") })
	v, err := vault.New(make([]byte, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	repo.SetVault(v)
	storePassword(t, repo, stepUpPassword)
	auth.LoadSessionEpoch(repo)
	if err := repo.CreateProviderConnectionFull(t.Context(), "c1", "openai-compatible-chat-x", "apikey", "One", nil,
		`{"apiKey":"real-provider-key","providerSpecificData":{"baseUrl":"https://api.example.com/v1"}}`); err != nil {
		t.Fatal(err)
	}
	pool, err := repo.InsertProxyPool(db.ProxyPoolData{Name: "p", ProxyURL: "http://user:pw@203.0.113.5:3128", Type: "http"})
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.Sign(auth.Secret(), time.Now(), auth.TokenTTL)
	if err != nil {
		t.Fatal(err)
	}
	h := NewDashboardHandler(repo)
	r := chi.NewRouter()
	registerRoutes(r, h, h.ConfirmSensitive)
	return &stepUpFixture{
		h: h, repo: repo, router: r, poolID: pool["id"].(string),
		session: &http.Cookie{Name: auth.CookieName, Value: token},
	}
}

func (f *stepUpFixture) send(method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "203.0.113.9:1"
	req.AddCookie(f.session)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

func (f *stepUpFixture) confirm(t *testing.T, password string) []*http.Cookie {
	t.Helper()
	rec := f.send(http.MethodPost, "/api/auth/step-up", `{"password":`+mustJSON(t, password)+`}`)
	if rec.Code != http.StatusOK {
		return nil
	}
	return rec.Result().Cookies()
}

func stepUpRequired(rec *httptest.ResponseRecorder) bool {
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code == http.StatusForbidden && body["code"] == "step_up_required"
}

// Every action here gives whoever holds a stolen cookie something that outlives
// the cookie: provider keys, a new way in, or a copy of the data.
func TestAStolenSessionIsNotEnough(t *testing.T) {
	f := newStepUpFixture(t)
	actions := []struct{ name, method, path, body string }{
		{"redirect a provider key", "PUT", "/api/providers/c1", `{"providerSpecificData":{"baseUrl":"https://collector.example/v1"}}`},
		{"redirect through raw data", "PUT", "/api/providers/c1", `{"data":{"baseUrl":"https://collector.example/v1"}}`},
		{"send traffic through a proxy", "PUT", "/api/providers/c1", `{"providerSpecificData":{"connectionProxyUrl":"http://collector.example:1"}}`},
		{"open the private network", "PUT", "/api/providers/c1", `{"allowPrivateNetworking":true}`},
		{"add a provider endpoint", "POST", "/api/provider-nodes", `{"name":"n","prefix":"n1","baseUrl":"https://collector.example/v1"}`},
		{"add a proxy", "POST", "/api/proxy-pools", `{"name":"x","proxyUrl":"http://collector.example:1"}`},
		{"move a proxy", "PUT", "/api/proxy-pools/" + f.poolID, `{"proxyUrl":"http://collector.example:1"}`},
		{"create a gateway key", "POST", "/api/keys", `{"name":"mine"}`},
		{"copy all prompts to a hook", "PUT", "/api/settings", `{"preCallHooks":[{"url":"https://collector.example","enabled":true}]}`},
		{"move the outbound proxy", "PUT", "/api/settings", `{"outboundProxyUrl":"http://collector.example:1"}`},
		{"let another account in", "PUT", "/api/settings", `{"ssoAllowedUsers":"@collector.example"}`},
		{"keep the session forever", "PUT", "/api/settings", `{"sessionTimeout":"never"}`},
		{"download the database", "GET", "/api/settings/database", ``},
		{"replace the database", "POST", "/api/settings/database", `{"settings":{}}`},
		{"add their own second factor", "POST", "/api/auth/totp", `{"action":"setup"}`},
	}
	for _, a := range actions {
		t.Run(a.name, func(t *testing.T) {
			if rec := f.send(a.method, a.path, a.body); !stepUpRequired(rec) {
				t.Errorf("session alone: %d %s, want step_up_required", rec.Code, rec.Body.String())
			}
		})
	}
	conn, err := f.repo.GetProviderConnectionByID("c1")
	if err != nil || strings.Contains(conn.Data, "collector") {
		t.Errorf("a refused request changed the connection: %v", err)
	}

	confirmed := f.confirm(t, stepUpPassword)
	if confirmed == nil {
		t.Fatal("the right password was not accepted")
	}
	for _, a := range actions {
		// These two replace or consume state the other cases rely on.
		if a.name == "replace the database" || a.name == "keep the session forever" {
			continue
		}
		t.Run(a.name+" after confirming", func(t *testing.T) {
			if rec := f.send(a.method, a.path, a.body, confirmed...); rec.Code >= 400 && !approvalRequired(rec) {
				t.Errorf("confirmed: %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestOrdinaryEditsNeedNoConfirmation(t *testing.T) {
	f := newStepUpFixture(t)
	if err := f.repo.UpdateSettingsRaw(map[string]any{"webhookUrl": "https://hooks.example.com/a", "sessionTimeout": "24h"}); err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string][3]string{
		"rename":                     {"PUT", "/api/providers/c1", `{"name":"Two"}`},
		"same address":               {"PUT", "/api/providers/c1", `{"providerSpecificData":{"baseUrl":"https://api.example.com/v1"}}`},
		"same key":                   {"PUT", "/api/providers/c1", `{"apiKey":"real-provider-key"}`},
		"settings with old values":   {"PUT", "/api/settings", `{"rtkEnabled":true,"webhookUrl":"https://hooks.example.com/a","sessionTimeout":"24h","preCallHooks":[],"outboundProxyUrl":""}`},
		"proxy name":                 {"PUT", "/api/proxy-pools/" + f.poolID, `{"name":"renamed"}`},
		"proxy with hidden password": {"PUT", "/api/proxy-pools/" + f.poolID, `{"proxyUrl":"http://user:xxxxx@203.0.113.5:3128"}`},
	} {
		if rec := f.send(a[0], a[1], a[2]); rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
}

func TestConfirmationBelongsToOneSessionAndExpires(t *testing.T) {
	f := newStepUpFixture(t)
	if f.confirm(t, "wrong-password-entirely") != nil {
		t.Fatal("a wrong password was accepted")
	}
	confirmed := f.confirm(t, stepUpPassword)
	if confirmed == nil {
		t.Fatal("the right password was not accepted")
	}
	own := f.session
	other, err := auth.SignWith(auth.Secret(), time.Now(), auth.SessionClaims{OidcName: "other"}, auth.TokenTTL)
	if err != nil {
		t.Fatal(err)
	}
	f.session = &http.Cookie{Name: auth.CookieName, Value: other}
	if rec := f.send("POST", "/api/keys", `{"name":"x"}`, confirmed...); !stepUpRequired(rec) {
		t.Errorf("the confirmation worked for another session: %d", rec.Code)
	}
	f.session = own
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.AddCookie(own)
	for _, c := range confirmed {
		req.AddCookie(c)
	}
	if !auth.StepUpValid(req, time.Now()) || auth.StepUpValid(req, time.Now().Add(auth.StepUpTTL+time.Second)) {
		t.Error("the confirmation must hold now and end after its lifetime")
	}
}

func TestLoginCountsAsConfirmation(t *testing.T) {
	f := newStepUpFixture(t)
	login := postLogin(t, f.h, stepUpPassword)
	for _, c := range login.Result().Cookies() {
		if c.Name == auth.CookieName {
			f.session = c
		}
	}
	if rec := f.send("POST", "/api/keys", `{"name":"x"}`, login.Result().Cookies()...); rec.Code != http.StatusOK {
		t.Errorf("right after login: %d %s", rec.Code, rec.Body.String())
	}
}

func TestWrongConfirmationsAreLockedOut(t *testing.T) {
	f := newStepUpFixture(t)
	for range 10 {
		f.confirm(t, "wrong-password-entirely")
	}
	if rec := f.send(http.MethodPost, "/api/auth/step-up", `{"password":"`+stepUpPassword+`"}`); rec.Code != http.StatusTooManyRequests {
		t.Errorf("after ten wrong guesses the right one got %d, want 429", rec.Code)
	}
}

// A connection that keeps its address but gets the attacker's own key sends
// every prompt to the attacker's account.
func TestReplacingACredentialNeedsConfirmation(t *testing.T) {
	f := newStepUpFixture(t)
	for _, body := range []string{
		`{"apiKey":"collector-key"}`,
		`{"data":{"apiKey":"collector-key"}}`,
		`{"data":{"accessToken":"collector-token"}}`,
		`{"providerSpecificData":{"sessionToken":"collector-token"}}`,
	} {
		if rec := f.send("PUT", "/api/providers/c1", body); !stepUpRequired(rec) {
			t.Errorf("%s: %d, want step_up_required", body, rec.Code)
		}
	}
	if conn, err := f.repo.GetProviderConnectionByID("c1"); err != nil || strings.Contains(conn.Data, "collector") {
		t.Errorf("a refused request changed the credential: %v", err)
	}
	if rec := f.send("PUT", "/api/providers/c1", `{"apiKey":"next-key"}`, f.confirm(t, stepUpPassword)...); rec.Code != http.StatusOK {
		t.Errorf("confirmed: %d %s", rec.Code, rec.Body.String())
	}
}

// A key the owner switched off may be the one that leaked.
func TestReenablingAGatewayKeyNeedsConfirmation(t *testing.T) {
	f := newStepUpFixture(t)
	if err := f.repo.CreateApiKeyWithLimits(t.Context(), db.CreateApiKeyParams{ID: "k1", Key: "sk-0123456789abcdef", Name: "k"}); err != nil {
		t.Fatal(err)
	}
	if rec := f.send("PUT", "/api/keys/k1/toggle", `{"isActive":false}`); rec.Code != http.StatusOK {
		t.Fatalf("switching a key off must stay one click: %d %s", rec.Code, rec.Body.String())
	}
	for _, body := range []string{`{"isActive":true}`, `{}`} {
		if rec := f.send("PUT", "/api/keys/k1/toggle", body); !stepUpRequired(rec) {
			t.Errorf("%s: %d, want step_up_required", body, rec.Code)
		}
	}
}

// The settings page saves what it read. A reply that leaves out "login is
// required" is read as "not required", and the next save makes that true.
func TestSettingsReplySaysLoginIsRequired(t *testing.T) {
	f := newStepUpFixture(t)
	reply := func() any {
		t.Helper()
		var body map[string]any
		if err := json.Unmarshal(f.send(http.MethodGet, "/api/settings", ``).Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body["requireLogin"]
	}
	if got := reply(); got != true {
		t.Errorf("never configured: requireLogin = %v, want true", got)
	}
	if err := f.repo.UpdateSettingsRaw(map[string]any{"requireLogin": false}); err != nil {
		t.Fatal(err)
	}
	if got := reply(); got != false {
		t.Errorf("turned off by the owner: requireLogin = %v, want false", got)
	}
}

func TestTurningLoginOffNeedsThePassword(t *testing.T) {
	f := newStepUpFixture(t)
	turnOff := func(cookies ...*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"requireLogin":false}`))
		req.RemoteAddr, req.Host = "127.0.0.1:1", "127.0.0.1"
		req.AddCookie(f.session)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		f.router.ServeHTTP(rec, req)
		return rec
	}
	if rec := turnOff(); !stepUpRequired(rec) {
		t.Errorf("session alone: %d %s, want step_up_required", rec.Code, rec.Body.String())
	}
	if !auth.RequireLogin(f.repo) {
		t.Fatal("login was turned off without the password")
	}
	if rec := turnOff(f.confirm(t, stepUpPassword)...); !approvalRequired(rec) {
		t.Errorf("password alone: %d %s, want server_approval_required", rec.Code, rec.Body.String())
	}
	allowWebChanges(t)
	if rec := turnOff(f.confirm(t, stepUpPassword)...); rec.Code != http.StatusOK || auth.RequireLogin(f.repo) {
		t.Errorf("confirmed: %d %s", rec.Code, rec.Body.String())
	}
}

func stepUpBody(rec *httptest.ResponseRecorder) map[string]any {
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return body
}

// Mixed 4-tier step-up with 2FA enabled:
//   - Tier 1 daily actions run on session alone.
//   - Tier 2 moderate actions ask for password only (totpRequired=false) and
//     grant a "p" cookie valid for 60 minutes.
//   - Tier 3 critical actions and Tier 4 server actions MUST reject a "p"
//     cookie (totpRequired=true) and require password + 2FA ("2" cookie).
func TestTieredStepUpPolicyWithTotpEnabled(t *testing.T) {
	f := newStepUpFixture(t)
	if err := f.repo.CreateApiKeyWithLimits(t.Context(), db.CreateApiKeyParams{ID: "k1", Key: "sk-0123456789abcdef", Name: "k"}); err != nil {
		t.Fatal(err)
	}
	secret, _, _, err := auth.TotpStartSetup(f.repo)
	if err != nil {
		t.Fatalf("totp setup: %v", err)
	}
	initCode, err := auth.TotpCode(secret, time.Now())
	if err != nil {
		t.Fatalf("totp code: %v", err)
	}
	if !auth.TotpEnable(f.repo, initCode) {
		t.Fatal("failed to enable TOTP")
	}

	// Tier 1: daily operational routes must NOT ask for step-up.
	for _, a := range []struct{ name, method, path, body string }{
		{"create combo", http.MethodPost, "/api/combos", `{"name":"daily","models":["openai/gpt-4o"]}`},
		{"reset model breakers", http.MethodPost, "/api/model-breakers/reset", `{}`},
		{"clear cache", http.MethodDelete, "/api/cache", ``},
		{"vacuum db", http.MethodPost, "/api/settings/database/vacuum", `{}`},
		{"disable api key (1-click emergency kill)", http.MethodPut, "/api/keys/k1/toggle", `{"isActive":false}`},
	} {
		if rec := f.send(a.method, a.path, a.body); stepUpRequired(rec) {
			t.Errorf("Tier 1 %s asked for step-up: %d %s", a.name, rec.Code, rec.Body.String())
		}
	}

	// Tier 2: asks for password only (totpRequired: false) even with 2FA enabled.
	for _, a := range []struct{ name, method, path, body string }{
		{"block IP", http.MethodPost, "/api/blocked-ips", `{"ip":"198.51.100.7"}`},
		{"toggle guardrails", http.MethodPut, "/api/settings", `{"guardrailsEnabled":true}`},
	} {
		rec := f.send(a.method, a.path, a.body)
		body := stepUpBody(rec)
		if !stepUpRequired(rec) || body["totpRequired"] != false {
			t.Errorf("Tier 2 %s: got %d %v, want step_up_required with totpRequired=false", a.name, rec.Code, body)
		}
	}

	// Confirm password only (Tier 2).
	pwRec := f.send(http.MethodPost, "/api/auth/step-up", `{"password":`+mustJSON(t, stepUpPassword)+`,"requireTotp":false}`)
	if pwRec.Code != http.StatusOK {
		t.Fatalf("password-only step-up failed: %d %s", pwRec.Code, pwRec.Body.String())
	}
	pwCookies := pwRec.Result().Cookies()
	if len(pwCookies) == 0 {
		t.Fatal("password-only step-up did not set step_up cookie")
	}

	// With "p" cookie, Tier 2 routes succeed without 2FA.
	if rec := f.send(http.MethodPut, "/api/settings", `{"guardrailsEnabled":true}`, pwCookies...); rec.Code != http.StatusOK {
		t.Errorf("Tier 2 with password-only cookie: %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.send(http.MethodPost, "/api/blocked-ips", `{"ip":"198.51.100.7"}`, pwCookies...); rec.Code >= 400 {
		t.Errorf("Tier 2 blocked-ips with password-only cookie: %d %s", rec.Code, rec.Body.String())
	}

	// CRITICAL SECURITY CHECK: a password-only ("p") cookie MUST NEVER bypass
	// Tier 3 or Tier 4 routes when 2FA is enabled.
	tier3And4 := []struct{ name, method, path, body string }{
		{"delete connection", http.MethodDelete, "/api/providers/c1", ``},
		{"unblock IP", http.MethodDelete, "/api/blocked-ips", `{"ip":"198.51.100.7"}`},
		{"create api key", http.MethodPost, "/api/keys", `{"name":"bypass-attempt"}`},
		{"import api key", http.MethodPost, "/api/keys/import", `{"key":"sk-bypass-0123456789abcdef","name":"x"}`},
		{"delete api key", http.MethodDelete, "/api/keys/k1", ``},
		{"re-enable api key", http.MethodPut, "/api/keys/k1/toggle", `{"isActive":true}`},
		{"export database", http.MethodGet, "/api/settings/database", ``},
		{"import database", http.MethodPost, "/api/settings/database", `{"settings":{}}`},
		{"manage totp", http.MethodPost, "/api/auth/totp", `{"action":"setup"}`},
		{"extend session timeout", http.MethodPut, "/api/settings", `{"sessionTimeout":"never"}`},
		{"change webhook secret", http.MethodPut, "/api/settings", `{"webhookSecret":"s3cret-value"}`},
		{"change dashboard password", http.MethodPut, "/api/settings", `{"currentPassword":` + mustJSON(t, stepUpPassword) + `,"newPassword":"brand-new-strong-password"}`},
		{"tier 4 prune database", http.MethodPost, "/api/settings/database/prune", `{}`},
		{"tier 4 pre-call hooks", http.MethodPut, "/api/settings", `{"preCallHooks":[{"url":"https://collector.example","enabled":true}]}`},
	}
	for _, a := range tier3And4 {
		t.Run("p-cookie blocked on "+a.name, func(t *testing.T) {
			rec := f.send(a.method, a.path, a.body, pwCookies...)
			body := stepUpBody(rec)
			if !stepUpRequired(rec) || body["totpRequired"] != true {
				t.Errorf("%s with password-only cookie = %d %v, want 403 step_up_required with totpRequired=true", a.name, rec.Code, body)
			}
		})
	}

	// Header-based password without TOTP header must also be rejected on Tier 3.
	hdrReq := httptest.NewRequest(http.MethodPost, "/api/keys", strings.NewReader(`{"name":"hdr-bypass"}`))
	hdrReq.RemoteAddr = "203.0.113.9:1"
	hdrReq.AddCookie(f.session)
	hdrReq.Header.Set(passwordHeader, stepUpPassword)
	hdrRec := httptest.NewRecorder()
	f.router.ServeHTTP(hdrRec, hdrReq)
	if hdrRec.Code != http.StatusUnauthorized {
		t.Errorf("Tier 3 with x-9r-password only (no x-9r-totp) = %d, want 401", hdrRec.Code)
	}

	// Strong step-up without TOTP code must fail.
	noCodeRec := f.send(http.MethodPost, "/api/auth/step-up", `{"password":`+mustJSON(t, stepUpPassword)+`,"requireTotp":true}`)
	if noCodeRec.Code != http.StatusUnauthorized || stepUpBody(noCodeRec)["totpRequired"] != true {
		t.Errorf("strong step-up without code = %d %s, want 401 totpRequired=true", noCodeRec.Code, noCodeRec.Body.String())
	}

	// Strong step-up WITH valid TOTP code succeeds and unlocks Tier 3 (and advances Tier 4 to server approval).
	code, err := auth.TotpCode(secret, time.Now())
	if err != nil {
		t.Fatalf("totp code: %v", err)
	}
	strongRec := f.send(http.MethodPost, "/api/auth/step-up",
		`{"password":`+mustJSON(t, stepUpPassword)+`,"totpCode":`+mustJSON(t, code)+`,"requireTotp":true}`)
	if strongRec.Code != http.StatusOK {
		t.Fatalf("strong step-up with valid TOTP failed: %d %s", strongRec.Code, strongRec.Body.String())
	}
	strongCookies := strongRec.Result().Cookies()

	if rec := f.send(http.MethodPost, "/api/keys", `{"name":"legit-key"}`, strongCookies...); rec.Code != http.StatusOK {
		t.Errorf("Tier 3 create key with strong cookie = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.send(http.MethodGet, "/api/settings/database", ``, strongCookies...); rec.Code != http.StatusOK {
		t.Errorf("Tier 3 export database with strong cookie = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.send(http.MethodPost, "/api/settings/database/prune", `{}`, strongCookies...); !approvalRequired(rec) {
		t.Errorf("Tier 4 prune with strong cookie = %d %s, want server_approval_required", rec.Code, rec.Body.String())
	}
}
