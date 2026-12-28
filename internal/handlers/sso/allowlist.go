package sso

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	json "encoding/json/v2"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
)

// AllowedUsersKey names the setting that lists who may sign in through SSO.
// An entry is an address ("operator@example.com"), a whole domain
// ("@example.com"), or a provider subject ("sub:00u1abcd") for providers that
// never state whether an address is verified.
const AllowedUsersKey = "ssoAllowedUsers"

const (
	reasonAllowlistRequired = "sso_allowlist_required"
	reasonNotAllowed        = "sso_not_allowed"
	reasonEmailUnverified   = "sso_email_unverified"

	// pendingCookie carries an identity the provider confirmed while the
	// gateway still waits for its own second factor.
	pendingCookie = "sso_pending"
	pendingTTL    = 5 * time.Minute
	pendingLogin  = "/login?sso=totp"
)

type identity struct {
	Subject       string
	Email         string
	EmailVerified bool
}

// Enabled reports whether the operator turned SSO on. Filled-in provider
// fields alone do not: an unset mode means password login.
func Enabled(settings map[string]any) bool {
	switch strings.ToLower(strings.TrimSpace(settingString(settings, "authMode"))) {
	case "sso", "oidc", "saml", "both":
		return true
	}
	return false
}

// AllowlistConfigured reports whether anybody can sign in through SSO.
func AllowlistConfigured(settings map[string]any) bool { return len(allowedUsers(settings)) > 0 }

func allowedUsers(settings map[string]any) []string {
	var raw []string
	switch v := settings[AllowedUsersKey].(type) {
	case string:
		raw = strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '\r' })
	case []string:
		raw = v
	case []any:
		for _, entry := range v {
			if s, ok := entry.(string); ok {
				raw = append(raw, s)
			}
		}
	}
	entries := raw[:0:0]
	for _, entry := range raw {
		if entry = strings.TrimSpace(entry); entry != "" && entry != "@" && entry != "sub:" {
			entries = append(entries, entry)
		}
	}
	return entries
}

// refusal returns why an identity may not administer this gateway, or "".
func refusal(settings map[string]any, id identity) string {
	entries := allowedUsers(settings)
	if len(entries) == 0 {
		return reasonAllowlistRequired
	}
	email := plainAddress(id.Email)
	emailListed := false
	for _, entry := range entries {
		if subject, ok := strings.CutPrefix(entry, "sub:"); ok {
			if id.Subject != "" && subject == id.Subject {
				return ""
			}
			continue
		}
		entry = strings.ToLower(entry)
		if email == "" {
			continue
		}
		if entry == email || strings.HasPrefix(entry, "@") && strings.HasSuffix(email, entry) {
			emailListed = true
		}
	}
	switch {
	case !emailListed:
		return reasonNotAllowed
	case !id.EmailVerified:
		return reasonEmailUnverified
	}
	return ""
}

// plainAddress lower-cases an address, or returns "" for anything that two
// systems could read differently: several at signs, spaces, non-ASCII letters.
func plainAddress(email string) string {
	email = strings.TrimSpace(email)
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || domain == "" || strings.Contains(domain, "@") {
		return ""
	}
	for _, r := range email {
		if r <= ' ' || r > '~' {
			return ""
		}
	}
	return strings.ToLower(email)
}

func claimIsTrue(claims map[string]any, name string) bool {
	switch v := claims[name].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(v, "true")
	}
	return false
}

// completeLogin turns a confirmed identity into a session, or refuses it. With
// an authenticator enabled the session waits for the code, exactly like a
// password login does.
func (h *Handler) completeLogin(w http.ResponseWriter, r *http.Request, id identity, claims auth.SessionClaims) {
	settings, err := h.Repo.GetSettingsRaw()
	if err != nil {
		redirectToLoginError(w, r, "sso_settings_unavailable")
		return
	}
	if reason := refusal(settings, id); reason != "" {
		log.Warn("sso", "login refused", "reason", reason, "client", auth.LoginClientIP(r))
		h.recordLogin(r, http.StatusForbidden, "")
		redirectToLoginError(w, r, reason)
		return
	}
	if auth.TotpEnabled(h.Repo) {
		token, err := auth.SignPending(claims, time.Now(), pendingTTL)
		if err != nil {
			redirectToLoginError(w, r, "sso_session_failed")
			return
		}
		h.setPendingCookie(w, r, token, int(pendingTTL.Seconds()))
		http.Redirect(w, r, pendingLogin, http.StatusFound)
		return
	}
	if err := h.startSession(w, r, claims); err != nil {
		redirectToLoginError(w, r, "sso_session_failed")
		return
	}
	http.Redirect(w, r, "/dashboard", http.StatusFound)
}

func (h *Handler) startSession(w http.ResponseWriter, r *http.Request, claims auth.SessionClaims) error {
	ttl := auth.SessionTTL(h.Repo)
	token, err := auth.SignWith(auth.Secret(), time.Now(), claims, ttl)
	if err != nil {
		return err
	}
	auth.SetCookie(w, r, token, ttl)
	auth.GrantStepUp(w, r, token)
	h.recordLogin(r, http.StatusOK, token)
	return nil
}

func (h *Handler) recordLogin(r *http.Request, status int, token string) {
	if h.OnLogin != nil {
		h.OnLogin(r, status, token)
	}
}

func (h *Handler) setPendingCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: pendingCookie, Value: value, Path: "/api/auth/sso", HttpOnly: true,
		Secure: auth.SecureCookie(r), SameSite: http.SameSiteStrictMode, MaxAge: maxAge,
	})
}

// HandleSSOTotp finishes an SSO login that waits for the authenticator code.
func (h *Handler) HandleSSOTotp(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ip := auth.LoginClientKey(r)
	token, _ := readCookie(r, pendingCookie)
	claims := auth.PendingClaims(token)
	if claims == nil {
		writeError(w, http.StatusUnauthorized, "The sign-in expired. Start again with your SSO provider.")
		return
	}
	var body struct {
		TotpCode string `json:"totpCode"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.UnmarshalRead(r.Body, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	done, retryAfter, ok := auth.BeginLogin(ip)
	if !ok {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		handlerutil.WriteJSON(w, http.StatusTooManyRequests, map[string]any{
			"error": "Too many failed attempts. Try again later.", "retryAfter": retryAfter,
		})
		return
	}
	defer done()
	if !auth.TotpVerifyLogin(h.Repo, body.TotpCode) {
		remaining := auth.RecordLoginFail(ip)
		h.recordLogin(r, http.StatusUnauthorized, "")
		handlerutil.WriteJSON(w, http.StatusUnauthorized, map[string]any{
			"error": "Invalid authenticator code.", "remainingBeforeLock": remaining, "totpRequired": true,
		})
		return
	}
	auth.RecordLoginSuccess(ip)
	auth.RevokeToken(token)
	h.setPendingCookie(w, r, "", -1)
	if err := h.startSession(w, r, *claims); err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to create session")
		return
	}
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}
