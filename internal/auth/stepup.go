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
	stepUpCookieName = "step_up"
	// StepUpTTL is how long a confirmed password covers sensitive changes.
	StepUpTTL = 10 * time.Minute
)

// stepUpProof binds a confirmation to one session token, so it is worthless
// next to any other cookie.
func stepUpProof(sessionToken, expiry string) string {
	secret := Secret()
	if secret == "" || sessionToken == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("9router step up\x00" + expiry + "\x00" + sessionToken))
	return hex.EncodeToString(mac.Sum(nil))
}

// GrantStepUp records that the owner of sessionToken just proved who they are.
func GrantStepUp(w http.ResponseWriter, r *http.Request, sessionToken string) {
	setStepUp(w, r, sessionToken, time.Now().Add(StepUpTTL))
}

func setStepUp(w http.ResponseWriter, r *http.Request, sessionToken string, until time.Time) {
	expiry := strconv.FormatInt(until.Unix(), 10)
	proof := stepUpProof(sessionToken, expiry)
	if proof == "" {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: stepUpCookieName, Value: expiry + "." + proof, Path: "/api", HttpOnly: true,
		Secure: SecureCookie(r), SameSite: http.SameSiteStrictMode, MaxAge: max(1, int(time.Until(until).Seconds())),
	})
}

// StepUpValid reports whether the request's own session was confirmed recently.
func StepUpValid(r *http.Request, now time.Time) bool {
	_, ok := stepUpExpiry(r, now)
	return ok
}

func stepUpExpiry(r *http.Request, now time.Time) (time.Time, bool) {
	if !SessionValid(r) {
		return time.Time{}, false
	}
	session, err := r.Cookie(CookieName)
	if err != nil {
		return time.Time{}, false
	}
	cookie, err := r.Cookie(stepUpCookieName)
	if err != nil {
		return time.Time{}, false
	}
	expiry, proof, ok := strings.Cut(cookie.Value, ".")
	unix, err := strconv.ParseInt(expiry, 10, 64)
	if !ok || err != nil || now.Unix() >= unix {
		return time.Time{}, false
	}
	want := stepUpProof(session.Value, expiry)
	return time.Unix(unix, 0), want != "" && hmac.Equal([]byte(want), []byte(proof))
}

// MoveStepUp carries a live confirmation over to a re-issued session cookie
// without extending it.
func MoveStepUp(w http.ResponseWriter, r *http.Request, newSessionToken string) {
	if until, ok := stepUpExpiry(r, time.Now()); ok {
		setStepUp(w, r, newSessionToken, until)
	}
}
