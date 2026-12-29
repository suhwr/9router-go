package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestStepUpSession(t *testing.T, name string) (string, *http.Cookie) {
	t.Helper()
	t.Setenv("JWT_SECRET", "unit-test-step-up-secret-value-0123456789")
	SetSessionEpoch(0, "")
	token, err := SignWith(Secret(), time.Now(), SessionClaims{OidcName: name}, TokenTTL)
	if err != nil {
		t.Fatal(err)
	}
	return token, &http.Cookie{Name: CookieName, Value: token}
}

func TestStepUpLevelsAndTamperResistance(t *testing.T) {
	token, sessionCookie := newTestStepUpSession(t, "alice")

	// Grant password-only ("p") step-up.
	pwRec := httptest.NewRecorder()
	baseReq := httptest.NewRequest(http.MethodPost, "/api/auth/step-up", nil)
	baseReq.AddCookie(sessionCookie)
	GrantStepUpPassword(pwRec, baseReq, token)
	pwCookies := pwRec.Result().Cookies()
	if len(pwCookies) != 1 || pwCookies[0].Name != stepUpCookieName {
		t.Fatalf("expected one %s cookie, got %+v", stepUpCookieName, pwCookies)
	}
	pwCookie := pwCookies[0]

	req := httptest.NewRequest(http.MethodPost, "/api/blocked-ips", nil)
	req.AddCookie(sessionCookie)
	req.AddCookie(pwCookie)

	now := time.Now()
	if !StepUpValid(req, now) {
		t.Fatal("password-only step-up cookie must satisfy StepUpValid")
	}
	if StepUpStrongValid(req, now) {
		t.Fatal("password-only step-up cookie must NEVER satisfy StepUpStrongValid")
	}
	if !StepUpValid(req, now.Add(StepUpTTL+time.Minute)) {
		t.Fatal("password-only step-up cookie must remain valid past StepUpTTL up to StepUpPasswordTTL")
	}
	if StepUpValid(req, now.Add(StepUpPasswordTTL+time.Second)) {
		t.Fatal("password-only step-up cookie must expire after StepUpPasswordTTL")
	}

	// Tampering level "p" -> "2" must fail HMAC verification.
	parts := strings.Split(pwCookie.Value, ".")
	if len(parts) != 3 || parts[1] != stepUpLevelPassword {
		t.Fatalf("unexpected cookie format %q", pwCookie.Value)
	}
	tamperedLevel := &http.Cookie{Name: stepUpCookieName, Value: parts[0] + "." + stepUpLevelStrong + "." + parts[2]}
	tamperedReq := httptest.NewRequest(http.MethodPost, "/api/keys", nil)
	tamperedReq.AddCookie(sessionCookie)
	tamperedReq.AddCookie(tamperedLevel)
	if StepUpValid(tamperedReq, now) || StepUpStrongValid(tamperedReq, now) {
		t.Fatal("tampering cookie level from p to 2 must fail HMAC verification")
	}

	// Legacy 2-part cookie format must be rejected.
	legacyReq := httptest.NewRequest(http.MethodPost, "/api/keys", nil)
	legacyReq.AddCookie(sessionCookie)
	legacyReq.AddCookie(&http.Cookie{Name: stepUpCookieName, Value: parts[0] + "." + parts[2]})
	if StepUpValid(legacyReq, now) || StepUpStrongValid(legacyReq, now) {
		t.Fatal("legacy 2-part cookie must be rejected")
	}

	// Strong ("2") step-up satisfies both StepUpValid and StepUpStrongValid for StepUpTTL.
	strongRec := httptest.NewRecorder()
	GrantStepUp(strongRec, baseReq, token)
	strongCookies := strongRec.Result().Cookies()
	if len(strongCookies) != 1 {
		t.Fatalf("expected strong step-up cookie, got %+v", strongCookies)
	}
	strongReq := httptest.NewRequest(http.MethodPost, "/api/keys", nil)
	strongReq.AddCookie(sessionCookie)
	strongReq.AddCookie(strongCookies[0])
	if !StepUpValid(strongReq, now) || !StepUpStrongValid(strongReq, now) {
		t.Fatal("strong step-up cookie must satisfy both StepUpValid and StepUpStrongValid")
	}
	if StepUpStrongValid(strongReq, now.Add(StepUpTTL+time.Second)) {
		t.Fatal("strong step-up cookie must expire after StepUpTTL")
	}

	// GrantStepUpPassword must NOT downgrade a live strong cookie.
	noDowngradeRec := httptest.NewRecorder()
	GrantStepUpPassword(noDowngradeRec, strongReq, token)
	if len(noDowngradeRec.Result().Cookies()) != 0 {
		t.Fatalf("GrantStepUpPassword must not overwrite a live strong cookie, got %+v", noDowngradeRec.Result().Cookies())
	}
}

func TestMoveStepUpPreservesLevelWithoutUpgrading(t *testing.T) {
	oldToken, oldSession := newTestStepUpSession(t, "alice-old")
	newToken, newSession := newTestStepUpSession(t, "alice-new")

	// Start with a password-only ("p") cookie on oldToken.
	pwRec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/settings", nil)
	req.AddCookie(oldSession)
	GrantStepUpPassword(pwRec, req, oldToken)
	req.AddCookie(pwRec.Result().Cookies()[0])

	moveRec := httptest.NewRecorder()
	MoveStepUp(moveRec, req, newToken)
	moved := moveRec.Result().Cookies()
	if len(moved) != 1 {
		t.Fatalf("expected moved step-up cookie, got %+v", moved)
	}

	// On the new session, it must remain level "p" (NOT upgraded to "2").
	newReq := httptest.NewRequest(http.MethodPost, "/api/keys", nil)
	newReq.AddCookie(newSession)
	newReq.AddCookie(moved[0])
	if !StepUpValid(newReq, time.Now()) {
		t.Fatal("moved password-only cookie must stay valid for StepUpValid on the new session")
	}
	if StepUpStrongValid(newReq, time.Now()) {
		t.Fatal("MoveStepUp must NEVER upgrade a password-only cookie to strong")
	}

	// And the moved cookie must not work on the old session.
	oldReq := httptest.NewRequest(http.MethodPost, "/api/blocked-ips", nil)
	oldReq.AddCookie(oldSession)
	oldReq.AddCookie(moved[0])
	if StepUpValid(oldReq, time.Now()) {
		t.Fatal("moved cookie must not validate against the old session")
	}
}
