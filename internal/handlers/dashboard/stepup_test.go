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
	return &stepUpFixture{
		h: h, repo: repo, router: setupAnonymousRouter(repo), poolID: pool["id"].(string),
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
