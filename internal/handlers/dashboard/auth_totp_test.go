package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	json "encoding/json/v2"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/db"
)

func armedTotpConfig(t *testing.T, repo *db.Repo, secret string) {
	t.Helper()
	cfg := `{"enabled":true,"secret":"` + secret + `","backupHashes":[],"pendingSecret":"","pendingBackupHashes":[]}`
	if err := repo.SetKV("totp", "config", cfg); err != nil {
		t.Fatalf("arm totp config: %v", err)
	}
}

const rfcKey = "GEZDGNBV" + "GY3TQOJQ" + "GEZDGNBV" + "GY3TQOJQ"

func postLoginWithCode(t *testing.T, h *DashboardHandler, password, code string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"password":` + mustJSON(t, password) + `,"totpCode":` + mustJSON(t, code) + `}`
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.HandleAuthLogin(rec, req)
	return rec
}

func sessionCookieName(rec *httptest.ResponseRecorder) bool {
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.CookieName && c.Value != "" {
			return true
		}
	}
	return false
}

// The behavioural RED: with TOTP armed, the old password-only login must stop
// issuing a session. On a base tree this compiles (repo.SetKV is pre-existing)
// and fails as output — login returns 200 with a cookie.
func TestHandleAuthLogin_RequiresTotpWhenEnabled(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	storePassword(t, repo, "s3cret-pass")
	armedTotpConfig(t, repo, rfcKey)
	h := NewDashboardHandler(repo)

	rec := postLogin(t, h, "s3cret-pass")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("TOTP-enabled login without a code = %d, want 401: %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out["totpRequired"] != true {
		t.Errorf("expected totpRequired=true, got %v", out)
	}
	if sessionCookieName(rec) {
		t.Error("a missing second factor must not set a session cookie")
	}
}

// Asking for the code is a step of the login, not a wrong guess. A wrong code
// is one, and the step in between must not reset the count.
func TestHandleAuthLogin_OnlyAWrongCodeCountsAsAFailure(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	storePassword(t, repo, "s3cret-pass")
	armedTotpConfig(t, repo, rfcKey)
	h := NewDashboardHandler(repo)

	for range 20 {
		rec := postLoginWithCode(t, h, "s3cret-pass", " ")
		if rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "remainingBeforeLock") {
			t.Fatalf("asking for the code = %d %s", rec.Code, rec.Body.String())
		}
	}
	for range 50 {
		if rec := postLoginWithCode(t, h, "s3cret-pass", "wrong"); rec.Code == http.StatusTooManyRequests {
			return
		}
		postLogin(t, h, "s3cret-pass")
	}
	t.Error("wrong codes never locked the login")
}

func TestHandleAuthLogin_TotpValidCodeSucceeds(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	storePassword(t, repo, "s3cret-pass")
	h := NewDashboardHandler(repo)

	secret, _, _, err := auth.TotpStartSetup(repo)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	code, err := auth.TotpCode(secret, time.Now())
	if err != nil {
		t.Fatalf("code: %v", err)
	}
	if !auth.TotpEnable(repo, code) {
		t.Fatal("enable with a valid code must succeed")
	}

	code2, _ := auth.TotpCode(secret, time.Now())
	rec := postLoginWithCode(t, h, "s3cret-pass", code2)
	if rec.Code != http.StatusOK {
		t.Fatalf("password + valid TOTP = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !sessionCookieName(rec) {
		t.Error("a fully verified login must set the session cookie")
	}
}

func TestHandleAuthLogin_TotpBackupCodeOnce(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	storePassword(t, repo, "s3cret-pass")
	h := NewDashboardHandler(repo)

	secret, _, codes, err := auth.TotpStartSetup(repo)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	code, _ := auth.TotpCode(secret, time.Now())
	if !auth.TotpEnable(repo, code) {
		t.Fatal("enable must succeed")
	}

	rec := postLoginWithCode(t, h, "s3cret-pass", codes[0])
	if rec.Code != http.StatusOK {
		t.Fatalf("login with a backup code = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !sessionCookieName(rec) {
		t.Error("backup-code login must set the session cookie")
	}

	// Single use: the same code must not open a second session.
	auth.ResetLoginLimiter()
	rec = postLoginWithCode(t, h, "s3cret-pass", codes[0])
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("reused backup code = %d, want 401", rec.Code)
	}
	if sessionCookieName(rec) {
		t.Error("a consumed backup code must not set a session cookie")
	}
}

func TestHandleAuthLogin_PasswordStillFailsUnderTotp(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	storePassword(t, repo, "s3cret-pass")
	h := NewDashboardHandler(repo)

	secret, _, _, _ := auth.TotpStartSetup(repo)
	code, _ := auth.TotpCode(secret, time.Now())
	auth.TotpEnable(repo, code)

	// A wrong password with a valid code is still a password failure.
	rec := postLoginWithCode(t, h, "wrong", code)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d, want 401", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "totpRequired") {
		t.Error("a password failure must not advertise totpRequired")
	}
}

func totpPost(t *testing.T, h *DashboardHandler, payload string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/totp", strings.NewReader(payload))
	rec := httptest.NewRecorder()
	h.HandleAuthTotpPost(rec, confirmed(req))
	return rec
}

func totpGet(t *testing.T, h *DashboardHandler) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	h.HandleAuthTotpGet(rec, httptest.NewRequest(http.MethodGet, "/api/auth/totp", nil))
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode totp status: %v (%s)", err, rec.Body.String())
	}
	return out
}

func TestHandleAuthTotpSetupEnableDisableFlow(t *testing.T) {
	authTestEnv(t)
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	h := NewDashboardHandler(repo)

	status := totpGet(t, h)
	if status["enabled"] != false || status["backupCodesRemaining"] != float64(0) || status["hasPendingSetup"] != false {
		t.Fatalf("default status must be disabled, got %v", status)
	}

	rec := totpPost(t, h, `{"action":"setup"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup = %d: %s", rec.Code, rec.Body.String())
	}
	var setup struct {
		Secret      string   `json:"secret"`
		OtpauthURL  string   `json:"otpauthUrl"`
		BackupCodes []string `json:"backupCodes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &setup); err != nil {
		t.Fatalf("decode setup: %v", err)
	}
	if len(setup.Secret) != 32 || !strings.Contains(setup.OtpauthURL, "secret="+setup.Secret) || len(setup.BackupCodes) != 10 {
		t.Fatalf("setup response incomplete: %+v", setup)
	}
	status = totpGet(t, h)
	if status["hasPendingSetup"] != true || status["enabled"] != false {
		t.Fatalf("pending setup must not be enabled, got %v", status)
	}

	// Nothing is enforced, and enable refuses a wrong code.
	if rec := totpPost(t, h, `{"action":"enable","code":"000000"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("enable with a wrong code = %d, want 401", rec.Code)
	}

	code, _ := auth.TotpCode(setup.Secret, time.Now())
	body, _ := json.Marshal(map[string]string{"action": "enable", "code": code})
	if rec := totpPost(t, h, string(body)); rec.Code != http.StatusOK {
		t.Fatalf("enable with a valid code = %d: %s", rec.Code, rec.Body.String())
	}
	status = totpGet(t, h)
	if status["enabled"] != true || status["backupCodesRemaining"] != float64(10) || status["hasPendingSetup"] != false {
		t.Fatalf("enabled status wrong: %v", status)
	}

	// Disable accepts the authenticator code...
	body, _ = json.Marshal(map[string]string{"action": "disable", "code": code})
	if rec := totpPost(t, h, string(body)); rec.Code != http.StatusOK {
		t.Fatalf("disable = %d: %s", rec.Code, rec.Body.String())
	}
	if status := totpGet(t, h); status["enabled"] != false || status["backupCodesRemaining"] != float64(0) {
		t.Fatalf("disabled status wrong: %v", status)
	}

	// ...and a disabled config refuses every action's happy path.
	if rec := totpPost(t, h, `{"action":"disable","code":"AAAA-AAAA"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("disable while disabled = %d, want 401", rec.Code)
	}
	if rec := totpPost(t, h, `{"action":"bogus"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown action = %d, want 400", rec.Code)
	}
}

func TestHandleAuthTotpSetupRejectedWhileEnabled(t *testing.T) {
	authTestEnv(t)
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	h := NewDashboardHandler(repo)

	secret, _, _, _ := auth.TotpStartSetup(repo)
	code, _ := auth.TotpCode(secret, time.Now())
	auth.TotpEnable(repo, code)

	if rec := totpPost(t, h, `{"action":"setup"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("setup while enabled = %d, want 400", rec.Code)
	}
}

func TestHandleAuthTotpDisableWithBackupCode(t *testing.T) {
	authTestEnv(t)
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	h := NewDashboardHandler(repo)

	secret, _, codes, _ := auth.TotpStartSetup(repo)
	code, _ := auth.TotpCode(secret, time.Now())
	auth.TotpEnable(repo, code)

	body, _ := json.Marshal(map[string]string{"action": "disable", "code": codes[3]})
	if rec := totpPost(t, h, string(body)); rec.Code != http.StatusOK {
		t.Fatalf("disable with backup code = %d: %s", rec.Code, rec.Body.String())
	}
	if status := totpGet(t, h); status["enabled"] != false {
		t.Fatalf("expected disabled, got %v", status)
	}
}

// On a low-end phone, leaving the browser to read an authenticator app often
// closes/reloads the login tab. The HttpOnly pending cookie lets the page
// resume straight on the code step without re-typing the password, accepts
// spaces copied from authenticator apps, and is single-use.
func TestHandleAuthLogin_PendingCookieSurvivesTabReload(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	storePassword(t, repo, "s3cret-pass")
	h := NewDashboardHandler(repo)

	secret, _, _, err := auth.TotpStartSetup(repo)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	initCode, _ := auth.TotpCode(secret, time.Now())
	if !auth.TotpEnable(repo, initCode) {
		t.Fatal("enable totp failed")
	}

	// Step 1: password only -> 401 totpRequired + HttpOnly pending cookie.
	step1 := postLogin(t, h, "s3cret-pass")
	if step1.Code != http.StatusUnauthorized {
		t.Fatalf("step 1 status = %d, want 401: %s", step1.Code, step1.Body.String())
	}
	var pending *http.Cookie
	for _, c := range step1.Result().Cookies() {
		if c.Name == loginPendingCookie && c.Value != "" {
			pending = c
		}
	}
	if pending == nil || !pending.HttpOnly {
		t.Fatalf("expected HttpOnly %s cookie, got %+v", loginPendingCookie, pending)
	}

	// Reload: GET /api/auth/status with the pending cookie reports totpPending=true.
	statusReq := httptest.NewRequest(http.MethodGet, "/api/auth/status", nil)
	statusReq.AddCookie(pending)
	statusRec := httptest.NewRecorder()
	h.HandleAuthStatus(statusRec, statusReq)
	var statusBody map[string]any
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusBody); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if statusBody["totpPending"] != true {
		t.Fatalf("totpPending = %v, want true", statusBody["totpPending"])
	}

	// Logout/back clears and revokes the pending cookie without needing a new public route.
	cancelReq := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	cancelReq.AddCookie(pending)
	cancelRec := httptest.NewRecorder()
	h.HandleAuthLogout(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel status = %d, want 200", cancelRec.Code)
	}
	if auth.PendingClaims(pending.Value) != nil {
		t.Fatal("cancelled pending token must be revoked")
	}

	// Fresh Step 1, then Step 2 with empty password and spaced 6-digit code.
	step1b := postLogin(t, h, "s3cret-pass")
	pending = nil
	for _, c := range step1b.Result().Cookies() {
		if c.Name == loginPendingCookie && c.Value != "" {
			pending = c
		}
	}
	if pending == nil {
		t.Fatal("missing pending cookie on second step 1")
	}
	liveCode, _ := auth.TotpCode(secret, time.Now())
	spacedCode := liveCode[:3] + " " + liveCode[3:]
	step2Req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"password":"","totpCode":`+mustJSON(t, spacedCode)+`}`))
	step2Req.AddCookie(pending)
	step2Rec := httptest.NewRecorder()
	h.HandleAuthLogin(step2Rec, step2Req)
	if step2Rec.Code != http.StatusOK || !sessionCookieName(step2Rec) {
		t.Fatalf("step 2 with pending cookie = %d (cookie=%v): %s", step2Rec.Code, sessionCookieName(step2Rec), step2Rec.Body.String())
	}

	// Replaying the spent pending cookie must fail with totpPendingExpired.
	replayReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"password":"","totpCode":`+mustJSON(t, liveCode)+`}`))
	replayReq.AddCookie(pending)
	replayRec := httptest.NewRecorder()
	h.HandleAuthLogin(replayRec, replayReq)
	if replayRec.Code != http.StatusUnauthorized || !strings.Contains(replayRec.Body.String(), `"totpPendingExpired":true`) {
		t.Fatalf("replayed pending cookie = %d %s, want 401 totpPendingExpired", replayRec.Code, replayRec.Body.String())
	}

	// A pending cookie minted before a password change must be invalidated immediately.
	step1c := postLogin(t, h, "s3cret-pass")
	var preResetPending *http.Cookie
	for _, c := range step1c.Result().Cookies() {
		if c.Name == loginPendingCookie && c.Value != "" {
			preResetPending = c
		}
	}
	if preResetPending == nil {
		t.Fatal("missing pending cookie before password reset")
	}
	storePassword(t, repo, "new-rotated-pass")
	postResetReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"password":"","totpCode":`+mustJSON(t, liveCode)+`}`))
	postResetReq.AddCookie(preResetPending)
	postResetRec := httptest.NewRecorder()
	h.HandleAuthLogin(postResetRec, postResetReq)
	if postResetRec.Code != http.StatusUnauthorized || !strings.Contains(postResetRec.Body.String(), `"totpPendingExpired":true`) {
		t.Fatalf("pending cookie survived password reset = %d %s, want 401 totpPendingExpired", postResetRec.Code, postResetRec.Body.String())
	}
}
