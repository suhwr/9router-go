package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	stepUpCookieName    = "step_up"
	stepUpLevelPassword = "p"
	stepUpLevelStrong   = "2"
	// StepUpTTL is how long a strong confirmation (password + 2FA when
	// enabled) covers critical changes.
	StepUpTTL = 30 * time.Minute
	// StepUpPasswordTTL is how long a password-only confirmation covers
	// moderately sensitive changes when 2FA is enabled.
	StepUpPasswordTTL = 60 * time.Minute
)

// stepUpProof binds a confirmation and its assurance level to one session
// token, so it cannot be replayed on another session or upgraded from "p" to "2".
func stepUpProof(sessionToken, level, expiry string) string {
	secret := Secret()
	if secret == "" || sessionToken == "" || (level != stepUpLevelPassword && level != stepUpLevelStrong) {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("9router step up\x00" + level + "\x00" + expiry + "\x00" + sessionToken))
	return hex.EncodeToString(mac.Sum(nil))
}

// GrantStepUp records a strong confirmation (password + 2FA when enabled) for
// the owner of sessionToken.
func GrantStepUp(w http.ResponseWriter, r *http.Request, sessionToken string) {
	setStepUp(w, r, sessionToken, stepUpLevelStrong, time.Now().Add(StepUpTTL))
}

// GrantStepUpPassword records a password-only confirmation for moderately
// sensitive actions when 2FA is enabled. It never downgrades a live strong
// confirmation.
func GrantStepUpPassword(w http.ResponseWriter, r *http.Request, sessionToken string) {
	if _, level, ok := stepUpState(r, time.Now()); ok && level == stepUpLevelStrong {
		return
	}
	setStepUp(w, r, sessionToken, stepUpLevelPassword, time.Now().Add(StepUpPasswordTTL))
}

func setStepUp(w http.ResponseWriter, r *http.Request, sessionToken, level string, until time.Time) {
	expiry := strconv.FormatInt(until.Unix(), 10)
	proof := stepUpProof(sessionToken, level, expiry)
	if proof == "" {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: stepUpCookieName, Value: expiry + "." + level + "." + proof, Path: "/api", HttpOnly: true,
		Secure: SecureCookie(r), SameSite: http.SameSiteStrictMode, MaxAge: max(1, int(time.Until(until).Seconds())),
	})
}

// StepUpValid reports whether the request's own session holds any live step-up
// confirmation (password-only or strong).
func StepUpValid(r *http.Request, now time.Time) bool {
	_, _, ok := stepUpState(r, now)
	return ok
}

// StepUpStrongValid reports whether the request's own session holds a live
// strong confirmation (password + 2FA when enabled).
func StepUpStrongValid(r *http.Request, now time.Time) bool {
	_, level, ok := stepUpState(r, now)
	return ok && level == stepUpLevelStrong
}

func stepUpState(r *http.Request, now time.Time) (time.Time, string, bool) {
	if !SessionValid(r) {
		return time.Time{}, "", false
	}
	session, err := r.Cookie(CookieName)
	if err != nil {
		return time.Time{}, "", false
	}
	cookie, err := r.Cookie(stepUpCookieName)
	if err != nil {
		return time.Time{}, "", false
	}
	expiry, rest, ok := strings.Cut(cookie.Value, ".")
	if !ok {
		return time.Time{}, "", false
	}
	level, proof, ok := strings.Cut(rest, ".")
	if !ok || (level != stepUpLevelPassword && level != stepUpLevelStrong) {
		return time.Time{}, "", false
	}
	unix, err := strconv.ParseInt(expiry, 10, 64)
	if err != nil || now.Unix() >= unix {
		return time.Time{}, "", false
	}
	want := stepUpProof(session.Value, level, expiry)
	if want == "" || !hmac.Equal([]byte(want), []byte(proof)) {
		return time.Time{}, "", false
	}
	return time.Unix(unix, 0), level, true
}

// MoveStepUp carries a live confirmation and its exact level over to a
// re-issued session cookie without extending or upgrading it.
func MoveStepUp(w http.ResponseWriter, r *http.Request, newSessionToken string) {
	if until, level, ok := stepUpState(r, time.Now()); ok {
		setStepUp(w, r, newSessionToken, level, until)
	}
}
