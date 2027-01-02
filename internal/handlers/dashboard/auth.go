package dashboard

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	json "encoding/json/v2"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/config"
	"9router/proxy/internal/handlers/sso"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
	"9router/proxy/internal/middleware"
)

// resetHint points at the only recovery path: a command on the machine itself.
const resetHint = "Forgot password? Run `9router-go reset-password` on the machine the gateway runs on."

// maxLoginBodyBytes bounds what an anonymous caller can make the login route
// hold in memory: two passwords and a code fit many times over.
const maxLoginBodyBytes = 16 << 10

const (
	loginPendingCookie = "9router_login_pending"
	loginPendingTTL    = 5 * time.Minute
)

func setLoginPendingCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     loginPendingCookie,
		Value:    value,
		Path:     "/api/auth",
		HttpOnly: true,
		Secure:   auth.SecureCookie(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   maxAge,
	})
}

func readLoginPendingToken(r *http.Request) string {
	c, err := r.Cookie(loginPendingCookie)
	if err != nil || c == nil {
		return ""
	}
	return strings.TrimSpace(c.Value)
}

func hasValidLoginPending(r *http.Request) bool {
	token := readLoginPendingToken(r)
	if token == "" {
		return false
	}
	claims := auth.PendingClaims(token)
	return claims != nil && !claims.Oidc && !claims.Saml
}

func clearLoginPending(w http.ResponseWriter, r *http.Request) {
	if token := readLoginPendingToken(r); token != "" {
		auth.RevokeToken(token)
	}
	setLoginPendingCookie(w, r, "", -1)
}

// HandleAuthLogin handles POST /api/auth/login: verify the dashboard password
// and issue the session cookie. Mirrors upstream
// src/app/api/auth/login/route.js: progressive per-client lockout (429 +
// Retry-After), tunnel/tailscale gate, SSO-only gate, bcrypt hash first with
// INITIAL_PASSWORD / "123456" fallback, and no session cookie for a remote
// caller still on the well-known default password (CVE-2026-56679 class).
func (h *DashboardHandler) HandleAuthLogin(w http.ResponseWriter, r *http.Request) {
	ip := auth.LoginClientKey(r)
	if locked, retryAfter := auth.LoginLocked(ip); locked {
		writeLoginLocked(w, retryAfter)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxLoginBodyBytes))
	if err != nil {
		writePlainError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	defer r.Body.Close()

	var payload struct {
		Password    string `json:"password"`
		NewPassword string `json:"newPassword"`
		TotpCode    string `json:"totpCode"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writePlainError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	raw := settingsOrEmpty(h)

	if auth.TunnelLoginBlocked(r, raw) {
		writePlainError(w, http.StatusForbidden, "Dashboard access via tunnel is disabled")
		return
	}
	if msg, disabled := ssoPasswordDisabled(raw); disabled {
		writePlainError(w, http.StatusForbidden, msg)
		return
	}

	if !hasStoredPassword(raw) && config.LoadConfig().InitialPassword == "" {
		noStore(w)
		msg := "No password configured yet. Complete first-run setup from localhost, set INITIAL_PASSWORD, or run `9router-go reset-password` on the machine."
		if !nodeRequestIsLocal(r) {
			msg = "No password configured yet. Set INITIAL_PASSWORD or run `9router-go reset-password` on the server before remote access."
		}
		handlerutil.WriteJSON(w, http.StatusForbidden, map[string]any{
			"success":            false,
			"error":              msg,
			"mustChangePassword": true,
		})
		return
	}

	// Admission comes last before the check: a lockout that started while the
	// body was being read has to stop this guess too.
	done, retryAfter, ok := auth.BeginLogin(ip)
	if !ok {
		h.RecordLogin(r, http.StatusTooManyRequests, "")
		writeLoginLocked(w, retryAfter)
		return
	}
	defer done()

	// Step 2 resume: a low-end device often closes/reloads the browser tab
	// while the operator switches to an authenticator app. When the password
	// was already verified into a short-lived HttpOnly pending cookie, let the
	// code finish sign-in without re-typing the password.
	if payload.Password == "" && strings.TrimSpace(payload.TotpCode) != "" {
		// Re-read the epoch before accepting a pending cookie so a password
		// reset from another process invalidates any in-flight step-1 token.
		h.refreshSessionEpoch()
		pendingToken := readLoginPendingToken(r)
		pendingClaims := auth.PendingClaims(pendingToken)
		if pendingClaims == nil || pendingClaims.Oidc || pendingClaims.Saml {
			clearLoginPending(w, r)
			noStore(w)
			handlerutil.WriteJSON(w, http.StatusUnauthorized, map[string]any{
				"error":              "Your password check expired. Enter your password again.",
				"totpPendingExpired": true,
			})
			return
		}
		if mustChangeDefaultPassword(r, raw) {
			clearLoginPending(w, r)
			noStore(w)
			handlerutil.WriteJSON(w, http.StatusForbidden, map[string]any{
				"success": false,
				"error": "Default password must be changed before remote access. " +
					"Change it from the local machine (or set INITIAL_PASSWORD).",
				"mustChangePassword": true,
			})
			return
		}
		if !auth.TotpEnabled(h.Repo) || !auth.TotpVerifyLogin(h.Repo, payload.TotpCode) {
			remaining := auth.RecordLoginFail(ip)
			if locked, retryAfter := auth.LoginLocked(ip); locked {
				clearLoginPending(w, r)
				h.RecordLogin(r, http.StatusTooManyRequests, "")
				writeLoginLocked(w, retryAfter)
				return
			}
			h.RecordLogin(r, http.StatusUnauthorized, "")
			noStore(w)
			handlerutil.WriteJSON(w, http.StatusUnauthorized, map[string]any{
				"error":               "Invalid authenticator code. " + strconv.Itoa(remaining) + " attempt(s) left before lockout.",
				"remainingBeforeLock": remaining,
				"totpRequired":        true,
			})
			return
		}
		auth.RecordLoginSuccess(ip)
		clearLoginPending(w, r)
		h.refreshSessionEpoch()
		ttl := auth.SessionTTL(h.Repo)
		token, err := auth.Sign(auth.Secret(), time.Now(), ttl)
		if err != nil {
			writePlainError(w, http.StatusInternalServerError, "Failed to create session")
			return
		}
		auth.SetCookie(w, r, token, ttl)
		auth.GrantStepUp(w, r, token)
		h.RecordLogin(r, http.StatusOK, token)
		noStore(w)
		handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
			"success":            true,
			"mustChangePassword": false,
		})
		return
	}

	if h.verifyDashboardPassword(payload.Password) {
		// The fresh-install guard runs before ANY post-login branch: a remote
		// caller on the well-known default must not sidestep it by posting
		// newPassword together with the default password (issue #2832,
		// CVE-2026-56679 class).
		if mustChangeDefaultPassword(r, raw) {
			noStore(w)
			handlerutil.WriteJSON(w, http.StatusForbidden, map[string]any{
				"success": false,
				"error": "Default password must be changed before remote access. " +
					"Change it from the local machine (or set INITIAL_PASSWORD).",
				"mustChangePassword": true,
			})
			return
		}
		// TOTP second factor MUST be verified BEFORE clearing the lockout
		// bucket or allowing a password change: otherwise a caller with only
		// the password can brute-force TOTP indefinitely and change the admin
		// password (revoking all sessions) without the second factor.
		totpOn := auth.TotpEnabled(h.Repo)
		if totpOn && strings.TrimSpace(payload.TotpCode) == "" {
			// Refresh epoch before minting so the pending token binds to the
			// current password fingerprint and dies on any password change.
			h.refreshSessionEpoch()
			// Mint a short-lived HttpOnly pending cookie so switching to an
			// authenticator app on a low-end phone survives a tab reload.
			if pendingToken, err := auth.SignPending(auth.SessionClaims{}, time.Now(), loginPendingTTL); err == nil {
				setLoginPendingCookie(w, r, pendingToken, int(loginPendingTTL.Seconds()))
			}
			// The page does not know yet that a code is needed. Nothing was
			// guessed, so the lockout count stays as it is.
			h.RecordLogin(r, http.StatusUnauthorized, "")
			noStore(w)
			handlerutil.WriteJSON(w, http.StatusUnauthorized, map[string]any{
				"error":        "Enter the code from your authenticator app, or a backup code.",
				"totpRequired": true,
			})
			return
		}
		if totpOn && !auth.TotpVerifyLogin(h.Repo, payload.TotpCode) {
			remaining := auth.RecordLoginFail(ip)
			if locked, retryAfter := auth.LoginLocked(ip); locked {
				clearLoginPending(w, r)
				h.RecordLogin(r, http.StatusTooManyRequests, "")
				writeLoginLocked(w, retryAfter)
				return
			}
			h.RecordLogin(r, http.StatusUnauthorized, "")
			noStore(w)
			handlerutil.WriteJSON(w, http.StatusUnauthorized, map[string]any{
				"error":               "Invalid authenticator code. " + strconv.Itoa(remaining) + " attempt(s) left before lockout.",
				"remainingBeforeLock": remaining,
				"totpRequired":        true,
			})
			return
		}
		auth.RecordLoginSuccess(ip)
		clearLoginPending(w, r)
		// `9router-go reset-password` writes the store from another process.
		// Re-reading the epoch here drops every session from before the reset.
		h.refreshSessionEpoch()
		if payload.NewPassword != "" {
			if err := h.changeDashboardPassword(payload.Password, payload.NewPassword); err != nil {
				noStore(w)
				handlerutil.WriteJSON(w, http.StatusBadRequest, map[string]any{
					"success": false,
					"error":   err.Error(),
				})
				return
			}
			raw = settingsOrEmpty(h)
		}
		h.upgradePasswordHash(payload.Password, raw)
		ttl := auth.SessionTTL(h.Repo)
		token, err := auth.Sign(auth.Secret(), time.Now(), ttl)
		if err != nil {
			writePlainError(w, http.StatusInternalServerError, "Failed to create session")
			return
		}
		auth.SetCookie(w, r, token, ttl)
		auth.GrantStepUp(w, r, token)
		// Attribute the success to the session it just created, so an operator's
		// later actions trace back to this login in the audit log.
		h.RecordLogin(r, http.StatusOK, token)
		noStore(w)
		handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
			"success":            true,
			"mustChangePassword": false,
		})
		return
	}

	remaining := auth.RecordLoginFail(ip)
	if locked, retryAfter := auth.LoginLocked(ip); locked {
		h.RecordLogin(r, http.StatusTooManyRequests, "")
		writeLoginLocked(w, retryAfter)
		return
	}
	h.RecordLogin(r, http.StatusUnauthorized, "")
	noStore(w)
	handlerutil.WriteJSON(w, http.StatusUnauthorized, map[string]any{
		"error":               "Invalid password. " + strconv.Itoa(remaining) + " attempt(s) left before lockout.",
		"remainingBeforeLock": remaining,
	})
}

// upgradePasswordHash replaces a bcrypt verifier with Argon2id while the
// plaintext is at hand. A failed write keeps the old verifier, which still works.
func (h *DashboardHandler) upgradePasswordHash(password string, raw map[string]any) {
	stored, _ := raw["password"].(string)
	if !auth.PasswordNeedsRehash(stored) {
		return
	}
	hashed, err := auth.HashPassword(password)
	if err != nil {
		return
	}
	if err := h.Repo.UpdateSettingsRaw(map[string]any{"password": hashed}); err != nil {
		log.Warn("auth", "password verifier not upgraded", "error", err)
		return
	}
	h.refreshSessionEpoch()
}

func (h *DashboardHandler) HandleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if middleware.RejectCrossSiteDashboardMutation(w, r) {
		return
	}
	// Audit the logout before clearing the cookie: the actor is read from the
	// session that is about to disappear.
	h.RecordLogout(r)
	clearLoginPending(w, r)
	auth.RevokeRequestSession(r)
	auth.ClearCookie(w, r)
	noStore(w)
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

// HandleAuthStatus handles GET /api/auth/status.
// Unauthenticated callers receive only the minimal fields required to render
// the login screen (no internal authMode/initialPasswordSet/requestIsLocal
// configuration fingerprinting). Authenticated sessions (or open local mode
// when login is disabled) receive the full status payload.
func (h *DashboardHandler) HandleAuthStatus(w http.ResponseWriter, r *http.Request) {
	raw := settingsOrEmpty(h)
	h.refreshSessionEpoch()
	claims := auth.SessionClaimSet(r)
	authenticated := claims != nil
	requireLogin := auth.LoginRequiredFor(h.Repo, r)
	hasPwd := hasStoredPassword(raw)
	initialPwdSet := config.LoadConfig().InitialPassword != ""
	isLocal := nodeRequestIsLocal(r)
	needsSetup := !hasPwd && !initialPwdSet && isLocal && requireLogin

	authMode := stringOr(raw, "authMode", "password")
	ssoType := stringOr(raw, "ssoType", "oidc")
	allowlistOK := sso.AllowlistConfigured(raw)
	oidcReady := oidcConfigured(raw) && allowlistOK
	samlReady := samlConfigured(raw) && allowlistOK
	isSsoEnabled := authMode == "sso" || authMode == "oidc" || authMode == "saml" || authMode == "both"
	activeSsoType := ssoTypeOf(raw, authMode)
	oidcAvail := isSsoEnabled && activeSsoType == "oidc" && oidcReady
	samlAvail := isSsoEnabled && activeSsoType == "saml" && samlReady
	_, passwordDisabled := ssoPasswordDisabled(raw)

	out := map[string]any{
		"requireLogin":                 requireLogin,
		"authenticated":                authenticated,
		"needsSetup":                   needsSetup,
		"passwordDisabled":             passwordDisabled,
		"totpPending":                  !authenticated && auth.TotpEnabled(h.Repo) && hasValidLoginPending(r),
		"oidcConfigured":               oidcReady,
		"oidcAvailable":                oidcAvail,
		"oidcLoginLabel":               loginLabel(raw, "oidcLoginLabel", "Sign in with OIDC"),
		"samlConfigured":               samlReady,
		"samlAvailable":                samlAvail,
		"samlLoginLabel":               loginLabel(raw, "samlLoginLabel", "Sign in with SAML SSO"),
		"appName":                      stringOr(raw, appNameSettingKey, ""),
		"loginLogo":                    stringOr(raw, loginLogoSettingKey, ""),
		"appLogoUrl":                   stringOr(raw, appLogoUrlSettingKey, ""),
		"faviconUrl":                   stringOr(raw, faviconUrlSettingKey, ""),
		"loginTitle":                   stringOr(raw, loginTitleSettingKey, ""),
		"loginSubtitle":                stringOr(raw, loginSubtitleSettingKey, ""),
		"loginBgUrl":                   stringOr(raw, loginBgUrlSettingKey, ""),
		"loginBgBlur":                  boolOr(raw, loginBgBlurSettingKey, false),
		"loginHideDefaultPasswordHint": boolOr(raw, loginHideDefaultPasswordKey, false),
		"hideBrandFooter":              boolOr(raw, hideBrandFooterSettingKey, false),
		"accentColor":                  stringOr(raw, accentColorSettingKey, ""),
		"loginCardStyle":               stringOr(raw, loginCardStyleSettingKey, "glass"),
	}

	if authenticated || !requireLogin {
		displayName, loginMethod := "Password user", "Password"
		var oidcName, oidcEmail, samlName, samlEmail *string
		var oidcLogin, samlLogin bool
		if claims != nil {
			switch {
			case claims.Saml:
				samlLogin = true
				loginMethod = "SAML"
				samlName, samlEmail = strPtr(claims.SamlName), strPtr(claims.SamlEmail)
				displayName = firstNonEmptyStr(claims.SamlName, claims.SamlEmail, "SAML user")
			case claims.Oidc:
				oidcLogin = true
				loginMethod = "OIDC"
				oidcName, oidcEmail = strPtr(claims.OidcName), strPtr(claims.OidcEmail)
				displayName = firstNonEmptyStr(claims.OidcName, claims.OidcEmail, "OIDC user")
			}
		}
		out["authMode"] = authMode
		out["ssoType"] = ssoType
		out["hasPassword"] = hasPwd
		out["requestIsLocal"] = isLocal
		out["initialPasswordSet"] = initialPwdSet
		out["displayName"] = displayName
		out["loginMethod"] = loginMethod
		out["oidcName"] = oidcName
		out["oidcEmail"] = oidcEmail
		out["oidcLogin"] = oidcLogin
		out["samlName"] = samlName
		out["samlEmail"] = samlEmail
		out["samlLogin"] = samlLogin
		out["appTagline"] = stringOr(raw, appTaglineSettingKey, "")
		out["appSubtitle"] = stringOr(raw, appSubtitleSettingKey, "")
		out["footerText"] = stringOr(raw, footerTextSettingKey, "")
	}

	noStore(w)
	handlerutil.WriteJSON(w, http.StatusOK, out)
}

// HandleRequireLogin handles GET /api/settings/require-login. Unlike upstream
// it also returns `authenticated` so the SPA can trust the server about the
// session instead of a client-side flag.
func (h *DashboardHandler) HandleRequireLogin(w http.ResponseWriter, r *http.Request) {
	raw := settingsOrEmpty(h)
	requireLogin := auth.LoginRequiredFor(h.Repo, r)
	authenticated := auth.SessionValid(r)
	out := map[string]any{
		"requireLogin":                 requireLogin,
		"authenticated":                authenticated,
		"appName":                      stringOr(raw, "appName", ""),
		"appLogoUrl":                   stringOr(raw, "appLogoUrl", ""),
		"faviconUrl":                   stringOr(raw, "faviconUrl", ""),
		"loginTitle":                   stringOr(raw, "loginTitle", ""),
		"loginSubtitle":                stringOr(raw, "loginSubtitle", ""),
		"loginBgUrl":                   stringOr(raw, "loginBgUrl", ""),
		"loginBgBlur":                  boolOr(raw, "loginBgBlur", false),
		"loginHideDefaultPasswordHint": boolOr(raw, "loginHideDefaultPasswordHint", false),
		"hideBrandFooter":              boolOr(raw, "hideBrandFooter", false),
		"accentColor":                  stringOr(raw, "accentColor", ""),
		"loginCardStyle":               stringOr(raw, "loginCardStyle", "glass"),
	}
	if !requireLogin || authenticated {
		// Post-auth details and external addresses are not for anonymous visitors.
		out["appSubtitle"] = stringOr(raw, "appSubtitle", "")
		out["footerText"] = stringOr(raw, "footerText", "")
		out["tunnelDashboardAccess"] = boolOr(raw, "tunnelDashboardAccess", false)
		out["tunnelUrl"] = stringOr(raw, "tunnelUrl", "")
		out["tailscaleUrl"] = stringOr(raw, "tailscaleUrl", "")
	}
	noStore(w)
	handlerutil.WriteJSON(w, http.StatusOK, out)
}

func settingsOrEmpty(h *DashboardHandler) map[string]any {
	raw, err := h.Repo.GetSettingsRaw()
	if err != nil || raw == nil {
		return map[string]any{}
	}
	return raw
}

func hasStoredPassword(raw map[string]any) bool {
	hash, _ := raw["password"].(string)
	return hash != ""
}

func stringOr(m map[string]any, key, fallback string) string {
	if v, ok := m[key].(string); ok && v != "" {
		return v
	}
	return fallback
}

func boolOr(m map[string]any, key string, fallback bool) bool {
	if v, ok := m[key].(bool); ok {
		return v
	}
	return fallback
}

// noStore marks auth responses uncacheable (upstream NO_STORE_HEADERS).
func noStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
}

// writeLoginLocked answers 429 with the upstream lockout shape and header.
func writeLoginLocked(w http.ResponseWriter, retryAfter int) {
	w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	noStore(w)
	handlerutil.WriteJSON(w, http.StatusTooManyRequests, map[string]any{
		"error":      "Too many failed attempts. Try again in " + strconv.Itoa(retryAfter) + "s. " + resetHint,
		"retryAfter": retryAfter,
		"resetHint":  resetHint,
	})
}

// ssoPasswordDisabled mirrors upstream's SSO-only gate: when authMode is sso
// (or the legacy oidc/saml values) and the matching IdP is configured,
// password login is rejected with the provider-specific message.
func ssoPasswordDisabled(raw map[string]any) (string, bool) {
	mode, _ := raw["authMode"].(string)
	switch mode {
	case "sso", "saml", "oidc":
	default:
		return "", false
	}
	// With nobody on the SSO allowlist, password login is the only way in.
	if !sso.AllowlistConfigured(raw) {
		return "", false
	}
	if ssoTypeOf(raw, mode) == "saml" {
		if samlConfigured(raw) {
			return "Password login is disabled. Use SAML SSO sign in.", true
		}
		return "", false
	}
	if oidcConfigured(raw) {
		return "Password login is disabled. Use OIDC sign in.", true
	}
	return "", false
}

func ssoTypeOf(raw map[string]any, authMode string) string {
	if v := strings.ToLower(strings.TrimSpace(stringOr(raw, "ssoType", ""))); v != "" {
		return v
	}
	if authMode == "saml" {
		return "saml"
	}
	return "oidc"
}

// oidcConfigured mirrors upstream isOidcConfigured: issuer + client ID +
// client secret must all be present.
func oidcConfigured(raw map[string]any) bool {
	return trimTrailingSlashes(stringOr(raw, "oidcIssuerUrl", "")) != "" &&
		strings.TrimSpace(stringOr(raw, "oidcClientId", "")) != "" &&
		strings.TrimSpace(stringOr(raw, "oidcClientSecret", "")) != ""
}

// samlConfigured mirrors upstream isSamlConfigured: entry point + IdP cert.
func samlConfigured(raw map[string]any) bool {
	return strings.TrimSpace(stringOr(raw, "samlEntryPoint", "")) != "" &&
		strings.TrimSpace(stringOr(raw, "samlCert", "")) != ""
}

func trimTrailingSlashes(v string) string {
	return strings.TrimRight(strings.TrimSpace(v), "/")
}

func loginLabel(raw map[string]any, key, fallback string) string {
	if v := strings.TrimSpace(stringOr(raw, key, "")); v != "" {
		return v
	}
	return fallback
}

// mustChangeDefaultPassword mirrors upstream's remote fresh-install guard: the
// well-known default password on a non-local connection forces a rotation
// before any session cookie is issued.
func mustChangeDefaultPassword(r *http.Request, raw map[string]any) bool {
	return !hasStoredPassword(raw) &&
		config.LoadConfig().InitialPassword == "" &&
		!nodeRequestIsLocal(r)
}

// strPtr maps an empty identity claim to JSON null (upstream status shape).
func strPtr(v string) *string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return &v
}
