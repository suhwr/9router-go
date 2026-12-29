// Package auth implements the dashboard login session: an HS256 JWT stored in
// an httpOnly `auth_token` cookie. Mirrors upstream src/lib/auth/dashboardSession.js
// so the Go dashboard can enforce login the way the Next dashboard does.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"net/netip"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	json "encoding/json/v2"

	"9router/proxy/internal/config"
	"9router/proxy/internal/db"
)

const (
	// CookieName is the dashboard session cookie name (upstream parity).
	CookieName = "auth_token"
	// TokenTTL is the default session lifetime, used when sessionTimeout is
	// unset or unrecognized (upstream SESSION_MAX_AGE_SEC = 24h).
	TokenTTL = 24 * time.Hour
	// NeverSessionMaxAge is the cookie lifetime for "never": a token without an
	// exp cannot be expressed to the browser, and browsers cap persisted cookies
	// at 400 days, so this is the longest stay-signed-in a cookie can deliver.
	// The token itself carries no expiry and stays valid until the secret,
	// password, or revocation epoch changes.
	NeverSessionMaxAge = 400 * 24 * time.Hour
	// CLITokenHeader lets local CLI clients bypass the login gate, mirroring
	// upstream's x-9r-cli-token bypass in dashboardGuard.
	CLITokenHeader = "x-9r-cli-token"
)

// Secret returns the HS256 signing secret: JWT_SECRET if set, otherwise the
// persisted DATA_DIR/jwt-secret generated at config load.
func Secret() string {
	return config.LoadConfig().JWTSecret
}

// RequireLogin mirrors upstream's `settings.requireLogin !== false`: login is
// required unless the operator explicitly disabled it, and an unset value (or
// an unreadable settings row) means login is on.
func RequireLogin(repo *db.Repo) bool {
	raw, err := repo.GetSettingsRaw()
	if err != nil || raw == nil {
		return true
	}
	v, ok := raw["requireLogin"]
	if !ok {
		return true
	}
	b, ok := v.(bool)
	if !ok {
		return true
	}
	return b
}

// SessionTTL maps the stored sessionTimeout setting to a token lifetime. A zero
// duration means "never": the token carries no exp claim. An unset, unreadable,
// or unrecognized value falls back to TokenTTL, matching the dropdown's 24h
// default.
func SessionTTL(repo *db.Repo) time.Duration {
	if repo == nil {
		return TokenTTL
	}
	raw, err := repo.GetSettingsRaw()
	if err != nil || raw == nil {
		return TokenTTL
	}
	return SessionTTLFromSettings(raw)
}

// SessionTTLFromSettings is SessionTTL for an already-loaded settings map.
func SessionTTLFromSettings(raw map[string]any) time.Duration {
	value, _ := raw["sessionTimeout"].(string)
	if ttl, ok := SessionTTLValue(value); ok {
		return ttl
	}
	return TokenTTL
}

// SessionTTLValue parses one stored sessionTimeout value. The second result is
// false when the value is not one the dashboard offers.
func SessionTTLValue(value string) (time.Duration, bool) {
	switch value {
	case "15m":
		return 15 * time.Minute, true
	case "1h":
		return time.Hour, true
	case "24h":
		return 24 * time.Hour, true
	case "7d":
		return 7 * 24 * time.Hour, true
	case "never":
		return 0, true
	default:
		return 0, false
	}
}

// SessionClaims is the JWT payload. Upstream issues {authenticated:true} with a
// 24h expiry by default (plus oidc/saml identity claims on SSO logins); the
// configured sessionTimeout may shorten it, and "never" leaves exp at zero.
// iat/exp are added here so a token can be validated statelessly.
type SessionClaims struct {
	Authenticated bool   `json:"authenticated"`
	Oidc          bool   `json:"oidc,omitempty"`
	OidcName      string `json:"oidcName,omitempty"`
	OidcEmail     string `json:"oidcEmail,omitempty"`
	Saml          bool   `json:"saml,omitempty"`
	SamlName      string `json:"samlName,omitempty"`
	SamlEmail     string `json:"samlEmail,omitempty"`
	Iat           int64  `json:"iat"`
	Exp           int64  `json:"exp"`
	// TV is the revocation epoch the token was issued at; PH is a fingerprint
	// of the stored password hash. A password change bumps the epoch and
	// changes the fingerprint, so every token issued before it stops verifying.
	TV int    `json:"tv,omitempty"`
	PH string `json:"ph,omitempty"`
	// Jti uniquely identifies single-use tokens (such as pending 2FA logins)
	// so revoking one token issued in the same second never revokes a fresh one.
	Jti string `json:"jti,omitempty"`
}

type sessionEpoch struct {
	version     int
	fingerprint string
}

var currentSessionEpoch atomic.Pointer[sessionEpoch]

// SetSessionEpoch installs the revocation state the next token is stamped with
// and every later token is checked against.
func SetSessionEpoch(version int, fingerprint string) {
	markSessionStateFresh()
	currentSessionEpoch.Store(&sessionEpoch{version: version, fingerprint: fingerprint})
}

func sessionEpochNow() sessionEpoch {
	if e := currentSessionEpoch.Load(); e != nil {
		return *e
	}
	return sessionEpoch{}
}

// PasswordFingerprint is what a token carries so that ANY password change
// invalidates it — including a reset that writes a new hash without bumping
// the epoch. Hashed, never hashed-and-reversible: the token never reveals the
// stored hash.
func PasswordFingerprint(hash string) string {
	sum := sha256.Sum256([]byte(hash))
	return hex.EncodeToString(sum[:])
}

// SessionTokenVersion reads the stored revocation epoch from settings.
func SessionTokenVersion(raw map[string]any) int {
	if v, ok := raw["tokenVersion"].(float64); ok && v >= 0 {
		return int(v)
	}
	return 0
}

// claimsCurrent reports whether a verified token is still inside the current
// revocation epoch. The fingerprint must match even when the token has none:
// the version alone is a small number anybody could write.
func claimsCurrent(c *SessionClaims) bool {
	epoch := sessionEpochNow()
	return c.TV == epoch.version &&
		subtle.ConstantTimeCompare([]byte(c.PH), []byte(epoch.fingerprint)) == 1
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func expiryUnix(now time.Time, ttl time.Duration) int64 {
	if ttl <= 0 {
		return 0
	}
	return now.Add(ttl).Unix()
}

// Sign creates a signed HS256 JWT carrying the `authenticated` claim. A zero
// ttl means the token never expires.
func Sign(secret string, now time.Time, ttl time.Duration) (string, error) {
	return SignWith(secret, now, SessionClaims{Authenticated: true}, ttl)
}

// SignWith creates a signed HS256 JWT with extra claims (SSO login flows).
func SignWith(secret string, now time.Time, extra SessionClaims, ttl time.Duration) (string, error) {
	if secret == "" {
		return "", errors.New("no jwt secret available")
	}
	epoch := sessionEpochNow()
	payload, err := json.Marshal(SessionClaims{
		Authenticated: true,
		Oidc:          extra.Oidc,
		OidcName:      extra.OidcName,
		OidcEmail:     extra.OidcEmail,
		Saml:          extra.Saml,
		SamlName:      extra.SamlName,
		SamlEmail:     extra.SamlEmail,
		Iat:           now.Unix(),
		Exp:           expiryUnix(now, ttl),
		TV:            epoch.version,
		PH:            epoch.fingerprint,
		Jti:           extra.Jti,
	})
	if err != nil {
		return "", err
	}
	signingInput := b64([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + b64(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signingInput))
	return signingInput + "." + b64(mac.Sum(nil)), nil
}

// pendingSecret signs logins that still wait for a second factor. It differs
// from Secret, so a pending token can never pass as a session.
func pendingSecret() string {
	secret := Secret()
	if secret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("9router pending login"))
	return hex.EncodeToString(mac.Sum(nil))
}

// SignPending records an identity whose login is not finished yet.
func SignPending(claims SessionClaims, now time.Time, ttl time.Duration) (string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	claims.Jti = hex.EncodeToString(nonce[:])
	return SignWith(pendingSecret(), now, claims, ttl)
}

// PendingClaims returns the identity in a live SignPending token, or nil.
func PendingClaims(token string) *SessionClaims {
	return decodeClaims(token, pendingSecret())
}

var (
	revokedTokensMu sync.Mutex
	revokedTokens   = map[string]int64{} // sha256(token) -> expiry unix
)

const maxRevokedTokens = 10000

func tokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// RevokeToken makes a token unusable for the rest of its life. The digest is
// also stored, so a restart does not bring a logged-out session back.
func RevokeToken(token string) {
	if token == "" {
		return
	}
	now := time.Now()
	exp := now.Add(TokenTTL).Unix()
	if parts := strings.Split(token, "."); len(parts) == 3 {
		if raw, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
			var c SessionClaims
			if json.Unmarshal(raw, &c) == nil {
				switch {
				case c.Exp == 0:
					exp = now.Add(foreverRevoked).Unix()
				case c.Exp > now.Unix():
					exp = c.Exp
				}
			}
		}
	}
	key := tokenDigest(token)
	rememberRevokedToken(key, exp)
	persistRevokedToken(key, exp)
}

func rememberRevokedToken(key string, exp int64) {
	now := time.Now().Unix()
	revokedTokensMu.Lock()
	defer revokedTokensMu.Unlock()
	if _, known := revokedTokens[key]; !known && len(revokedTokens) >= maxRevokedTokens {
		for k, v := range revokedTokens {
			if v <= now {
				delete(revokedTokens, k)
			}
		}
		if len(revokedTokens) >= maxRevokedTokens {
			var oldestK string
			var oldestV int64
			for k, v := range revokedTokens {
				if oldestK == "" || v < oldestV {
					oldestK, oldestV = k, v
				}
			}
			delete(revokedTokens, oldestK)
		}
	}
	revokedTokens[key] = exp
}

// RevokeRequestSession ends the session the request carries. Logout is open to
// everybody, so a cookie that is not a live session is ignored instead of
// filling the revocation list.
func RevokeRequestSession(r *http.Request) {
	if r == nil {
		return
	}
	if c, err := r.Cookie(CookieName); err == nil && Verify(c.Value, Secret()) {
		RevokeToken(c.Value)
	}
}

func isTokenRevoked(token string) bool {
	if token == "" {
		return false
	}
	key := tokenDigest(token)
	now := time.Now().Unix()
	revokedTokensMu.Lock()
	defer revokedTokensMu.Unlock()
	exp, ok := revokedTokens[key]
	if !ok {
		return false
	}
	if exp <= now {
		delete(revokedTokens, key)
		return false
	}
	return true
}

// Verify checks a session token's signature, authenticated claim and expiry.
func Verify(token, secret string) bool { return decodeClaims(token, secret) != nil }

// SessionValid reports whether the request carries a valid session cookie.
func SessionValid(r *http.Request) bool {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return false
	}
	return Verify(c.Value, Secret())
}

// SessionClaimSet decodes the verified session payload, or nil when the
// request carries no valid auth_token cookie. The fields are the upstream SSO
// session payload (oidc/saml identity on SSO logins).
func SessionClaimSet(r *http.Request) *SessionClaims {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	return decodeClaims(c.Value, Secret())
}

func decodeClaims(token, secret string) *SessionClaims {
	refreshSessionState()
	if token == "" || secret == "" || isTokenRevoked(token) {
		return nil
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil
	}
	signingInput := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signingInput))
	got, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || subtle.ConstantTimeCompare(mac.Sum(nil), got) != 1 {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims SessionClaims
	if err := json.Unmarshal(raw, &claims); err != nil || !claims.Authenticated {
		return nil
	}
	if claims.Exp > 0 && time.Now().Unix() > claims.Exp {
		return nil
	}
	if !claimsCurrent(&claims) {
		return nil
	}
	return &claims
}

// SecureCookie decides the Secure flag of every login cookie. It is on unless
// the browser runs on this machine, where plain HTTP never leaves the host.
// AUTH_COOKIE_SECURE=true forces it, AUTH_COOKIE_SECURE=false is the opt-out
// for a dashboard served over plain HTTP on a trusted network.
func SecureCookie(r *http.Request) bool {
	if r != nil && (r.TLS != nil || (RequestIsFromTrustedProxy(r) && strings.EqualFold(r.Header.Get("x-forwarded-proto"), "https"))) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("AUTH_COOKIE_SECURE"))) {
	case "true":
		return true
	case "false":
		return false
	}
	return r == nil || !RequestIsLocal(r)
}

// SetCookie writes the session cookie (httpOnly, SameSite=Lax). A zero or
// negative ttl is "never": the cookie persists for NeverSessionMaxAge, the
// longest lifetime browsers honor.
func SetCookie(w http.ResponseWriter, r *http.Request, token string, ttl time.Duration) {
	maxAge := int(ttl.Seconds())
	if ttl <= 0 {
		maxAge = int(NeverSessionMaxAge.Seconds())
	}
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   SecureCookie(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	})
}

// ClearCookie expires the session cookie (logout). A request is needed to
// match the Secure flag the cookie was set with, so a browser on an HTTPS
// origin accepts the clear.
func ClearCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   SecureCookie(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// Login lockout mirrors upstream src/lib/auth/loginLimiter.js: 5 failures
// inside a 1h window locks one client bucket for 30s, then 2m, 10m, 30m.
// Buckets reset on success (or process restart) and on 1h of silence.
const (
	maxLoginFailsBeforeLock = 5
	loginFailWindow         = time.Hour
	// maxConcurrentLogins bounds password checks admitted at once across all
	// clients. The rest are told to retry instead of queueing without end.
	maxConcurrentLogins = 64
)

var loginLockSteps = []time.Duration{
	30 * time.Second,
	2 * time.Minute,
	10 * time.Minute,
	30 * time.Minute,
}

type loginAttempt struct {
	fails     int
	lockUntil time.Time
	lockLevel int
	lastFail  time.Time
	// inFlight counts guesses admitted but not judged yet. They count towards
	// the limit, or a burst would be answered before the first failure lands.
	inFlight int
}

var (
	loginMu       sync.Mutex
	loginAttempts = map[string]*loginAttempt{}
	loginsRunning int
)

// loginBucket maps a client address to the bucket it shares. IPv6 customers
// receive a whole /64, so every address in it is one client.
func loginBucket(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil || addr.Unmap().Is4() {
		return ip
	}
	prefix, err := addr.WithZone("").Prefix(64)
	if err != nil {
		return ip
	}
	return prefix.String()
}

// BeginLogin admits one credential check for the client. Every path that
// compares a password or a code calls it first and calls done afterwards. When
// ok is false the client waits retryAfter seconds.
func BeginLogin(ip string) (done func(), retryAfter int, ok bool) {
	loginMu.Lock()
	defer loginMu.Unlock()
	key := loginBucket(ip)
	e := loginEntryLocked(key)
	if e != nil {
		if remaining := time.Until(e.lockUntil); remaining > 0 {
			return nil, int(math.Ceil(remaining.Seconds())), false
		}
		if e.fails+e.inFlight >= maxLoginFailsBeforeLock {
			return nil, 1, false
		}
	}
	if loginsRunning >= maxConcurrentLogins {
		return nil, 1, false
	}
	if e == nil {
		e = addLoginBucketLocked(key)
	}
	e.inFlight++
	loginsRunning++
	var once sync.Once
	return func() {
		once.Do(func() {
			loginMu.Lock()
			defer loginMu.Unlock()
			e.inFlight--
			loginsRunning--
			if e.inFlight == 0 && e.lastFail.IsZero() && loginAttempts[key] == e {
				delete(loginAttempts, key)
			}
		})
	}, 0, true
}

func addLoginBucketLocked(key string) *loginAttempt {
	if len(loginAttempts) >= maxLoginBuckets {
		// Evict buckets silent for a full window; if still full (active
		// distributed scan), drop the oldest lastFail to stay bounded.
		sweepLoginBucketsLocked()
		if len(loginAttempts) >= maxLoginBuckets {
			evictOldestLoginBucketLocked()
		}
	}
	e := &loginAttempt{}
	loginAttempts[key] = e
	return e
}

// LoginLocked reports whether the client bucket is currently locked and how
// many whole seconds remain. Unknown state reads as unlocked.
func LoginLocked(ip string) (bool, int) {
	loginMu.Lock()
	defer loginMu.Unlock()
	e := loginEntryLocked(loginBucket(ip))
	if e == nil || e.lockUntil.IsZero() {
		return false, 0
	}
	remaining := time.Until(e.lockUntil)
	if remaining <= 0 {
		return false, 0
	}
	return true, int(math.Ceil(remaining.Seconds()))
}

const maxLoginBuckets = 5000

// RecordLoginFail bumps the failure bucket, locking it once the threshold is
// hit, and returns attempts left before the next lockout.
func RecordLoginFail(ip string) int {
	loginMu.Lock()
	key := loginBucket(ip)
	e := loginEntryLocked(key)
	if e == nil {
		e = addLoginBucketLocked(key)
	}
	e.fails++
	e.lastFail = time.Now()
	// The pre-reset count is the failed-sign-ins-in-this-window figure the
	// trust-inbox producer keys on: the lockout branch below zeroes the
	// bucket, and a post-reset read would never reach the threshold.
	failsInWindow := e.fails
	if e.fails >= maxLoginFailsBeforeLock {
		step := loginLockSteps[min(e.lockLevel, len(loginLockSteps)-1)]
		e.lockUntil = time.Now().Add(step)
		e.lockLevel++
		e.fails = 0
	}
	remaining := max(maxLoginFailsBeforeLock-e.fails, 0)
	loginMu.Unlock()
	if failsInWindow >= maxLoginFailsBeforeLock {
		fireLoginFailSink(ip, failsInWindow)
	}
	return remaining
}

// RecordLoginSuccess clears the client bucket after a good login.
func RecordLoginSuccess(ip string) {
	loginMu.Lock()
	defer loginMu.Unlock()
	delete(loginAttempts, loginBucket(ip))
}

var loginFailSink atomic.Pointer[func(ip string, fails int)]

// SetLoginFailSink wires the repeated-failed-signins producer. The receiver
// runs outside the login mutex with its own bounded context, so a slow or
// broken store must not hold the login path.
func SetLoginFailSink(fn func(ip string, fails int)) {
	if fn == nil {
		return
	}
	loginFailSink.Store(&fn)
}

func fireLoginFailSink(ip string, fails int) {
	defer func() { _ = recover() }() // best-effort: never break the login path
	if fn := loginFailSink.Load(); fn != nil {
		(*fn)(ip, fails)
	}
}

// ResetLoginLimiter drops every login bucket. Tests only.
func ResetLoginLimiter() {
	loginMu.Lock()
	defer loginMu.Unlock()
	loginAttempts = map[string]*loginAttempt{}
	loginsRunning = 0
}

// LoginLockout is one client bucket's lockout state for the operator view —
// the row shape of Pro's admin security center.
type LoginLockout struct {
	IP         string    `json:"ip"`
	Fails      int       `json:"fails"`
	LockLevel  int       `json:"lockLevel"`
	LockUntil  time.Time `json:"lockUntil"`
	LastFailAt time.Time `json:"lastFailAt"`
}

const maxListedLockouts = 100

// ListLoginLockouts returns the currently locked client buckets, newest lock
// first, capped at maxListedLockouts. A fail bucket below the lock threshold
// is not a lockout and is not listed.
func ListLoginLockouts() []LoginLockout {
	loginMu.Lock()
	defer loginMu.Unlock()
	now := time.Now()
	out := make([]LoginLockout, 0, len(loginAttempts))
	for ip, e := range loginAttempts {
		if e.lockUntil.After(now) {
			out = append(out, LoginLockout{
				IP:         ip,
				Fails:      e.fails,
				LockLevel:  e.lockLevel,
				LockUntil:  e.lockUntil,
				LastFailAt: e.lastFail,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LockUntil.After(out[j].LockUntil) })
	if len(out) > maxListedLockouts {
		out = out[:maxListedLockouts]
	}
	return out
}

// ClearLoginLockout clears exactly one client bucket — the per-IP unlock. It
// is the same reset a successful login gets.
func ClearLoginLockout(ip string) {
	RecordLoginSuccess(ip)
}

func sweepLoginBucketsLocked() {
	now := time.Now()
	for ip, e := range loginAttempts {
		if !e.lastFail.IsZero() && now.Sub(e.lastFail) > loginFailWindow &&
			(now.After(e.lockUntil) || e.lockUntil.IsZero()) {
			delete(loginAttempts, ip)
		}
	}
}

func evictOldestLoginBucketLocked() {
	var oldestIP string
	var oldest time.Time
	first, oldestLocked := true, false
	now := time.Now()
	for ip, e := range loginAttempts {
		if e.inFlight > 0 {
			continue
		}
		// A running lockout goes last: a scan from many addresses must not be
		// able to push it out and buy new guesses.
		locked := e.lockUntil.After(now)
		if first || oldestLocked && !locked || locked == oldestLocked && e.lastFail.Before(oldest) {
			oldestIP, oldest, oldestLocked, first = ip, e.lastFail, locked, false
		}
	}
	if !first {
		delete(loginAttempts, oldestIP)
	}
}

// loginEntryLocked returns the live bucket, pruning entries silent for a full
// window while unlocked (upstream FAIL_WINDOW_MS auto-reset).
func loginEntryLocked(ip string) *loginAttempt {
	e, ok := loginAttempts[ip]
	if !ok {
		return nil
	}
	if e.inFlight == 0 && !e.lastFail.IsZero() &&
		time.Since(e.lastFail) > loginFailWindow &&
		(time.Now().After(e.lockUntil) || e.lockUntil.IsZero()) {
		delete(loginAttempts, ip)
		return nil
	}
	return e
}
