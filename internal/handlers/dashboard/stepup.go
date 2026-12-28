package dashboard

import (
	json "encoding/json/v2"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"time"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/config"
	"9router/proxy/internal/db"
	"9router/proxy/internal/handlers/sso"
	"9router/proxy/internal/handlerutil"
)

const totpHeader = "x-9r-totp"

// requireStepUp answers 403 unless the caller proved who they are recently. A
// copied session cookie is the most likely thing to be stolen, so it must not
// be enough to take keys out or to leave a way back in.
func (h *DashboardHandler) requireStepUp(w http.ResponseWriter, r *http.Request) bool {
	if h.steppedUp(r) {
		return true
	}
	// Nothing to confirm without a session, and a wrong password is a failed
	// attempt, not an invitation to try the other way.
	if !auth.SessionValid(r) || r.Header.Get(passwordHeader) != "" {
		writePlainError(w, http.StatusUnauthorized, "Invalid password")
		return false
	}
	method, message := "password", "Confirm your password to continue."
	if _, disabled := ssoPasswordDisabled(settingsOrEmpty(h)); disabled {
		method, message = "sso", "Sign in again with your SSO provider to continue."
	}
	noStore(w)
	handlerutil.WriteJSON(w, http.StatusForbidden, map[string]any{
		"error":        message,
		"code":         "step_up_required",
		"method":       method,
		"totpRequired": auth.TotpEnabled(h.Repo),
	})
	return false
}

func (h *DashboardHandler) steppedUp(r *http.Request) bool {
	if trustedRequest(r) || auth.StepUpValid(r, time.Now()) {
		return true
	}
	if h.nothingToConfirm(r) {
		return true
	}
	return h.verifyStepUpPassword(r, r.Header.Get(passwordHeader))
}

// nothingToConfirm covers the machine's own user on an install that has no
// password, or whose owner turned login off for local use.
func (h *DashboardHandler) nothingToConfirm(r *http.Request) bool {
	raw := settingsOrEmpty(h)
	hasPassword := hasStoredPassword(raw) || config.LoadConfig().InitialPassword != ""
	return auth.RequestIsLocal(r) && (!hasPassword || !auth.LoginRequiredFor(h.Repo, r))
}

// ConfirmSensitive asks for the password before the routes whose handlers live
// in several packages. Handlers that depend on what changes call requireStepUp
// themselves.
func (h *DashboardHandler) ConfirmSensitive(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sensitiveRoute(r.Method, r.URL.Path) && !h.requireStepUp(w, r) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sensitiveRoute lists the changes a copied cookie must not be enough for.
func sensitiveRoute(method, path string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	switch path {
	case "/api/headroom/extras", // installs programs
		"/api/security/lockouts", "/api/blocked-ips", // reopens password guessing, or locks the owner out
		"/api/settings/database/prune", "/api/settings/database/prune-usage", // removes the traces
		"/api/system/restart":
		return true
	}
	for _, prefix := range []string{
		"/api/oauth/",     // adds accounts, which then receive prompts
		"/api/tunnel/",    // publishes the gateway
		"/api/cli-tools/", // writes configuration files of other programs
		"/api/version/",   // replaces or stops the gateway
	} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	if strings.HasPrefix(path, "/api/providers/") {
		return strings.HasSuffix(path, "/overrides") ||
			strings.HasSuffix(path, "/browser-login") || strings.HasSuffix(path, "/import-chrome")
	}
	return strings.HasPrefix(path, "/api/proxy-pools/") && strings.HasSuffix(path, "-deploy")
}

// HandleAuthStepUp handles POST /api/auth/step-up {password, totpCode}: it
// confirms the current session for the next few minutes.
func (h *DashboardHandler) HandleAuthStepUp(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	session, err := r.Cookie(auth.CookieName)
	if err != nil || !auth.SessionValid(r) {
		writePlainError(w, http.StatusUnauthorized, "Sign in first")
		return
	}
	var body struct {
		Password string `json:"password"`
		TotpCode string `json:"totpCode"`
	}
	if err := json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 4096), &body); err != nil {
		writePlainError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	ip := auth.LoginClientKey(r)
	if !h.checkPassword(r, body.Password, body.TotpCode) {
		if locked, retryAfter := auth.LoginLocked(ip); locked {
			writeLoginLocked(w, retryAfter)
			return
		}
		handlerutil.WriteJSON(w, http.StatusUnauthorized, map[string]any{
			"error": "Wrong password or authenticator code.", "totpRequired": auth.TotpEnabled(h.Repo),
		})
		return
	}
	auth.GrantStepUp(w, r, session.Value)
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

// sensitiveSettings decide who gets in, or where data and credentials go.
var sensitiveSettings = append([]string{
	"authMode", "ssoType", sso.AllowedUsersKey,
	"oidcIssuerUrl", "oidcClientId", "oidcScopes",
	"samlEntryPoint", "samlIssuer", "samlCert",
	"sessionTimeout", "tunnelDashboardAccess",
	"outboundProxyEnabled", "outboundNoProxy",
	"preCallHooks", "postCallHooks", "headroomUrl", "autoUpdate",
}, db.SealedSettingKeys...)

// changesSensitiveSetting ignores values that stay the same: the settings page
// sends the whole form with every save.
func changesSensitiveSetting(current, updates map[string]any) bool {
	if updates["requireLogin"] == false && current["requireLogin"] != false {
		return true
	}
	for _, key := range sensitiveSettings {
		next, sent := updates[key]
		if !sent || emptySetting(next) && emptySetting(current[key]) {
			continue
		}
		if key == "sessionTimeout" && !outlives(next, current) {
			continue
		}
		if !reflect.DeepEqual(current[key], next) {
			return true
		}
	}
	return false
}

// outlives reports whether the submitted session lifetime is longer than the
// one in force. Shortening it only helps the owner.
func outlives(next any, current map[string]any) bool {
	value, _ := next.(string)
	ttl, valid := auth.SessionTTLValue(value)
	inForce := auth.SessionTTLFromSettings(current)
	return valid && inForce > 0 && (ttl <= 0 || ttl > inForce)
}

func emptySetting(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

// destinationField matches the fields of a connection that decide which server
// receives its credential. Region and resource names are part of a host name.
var destinationField = regexp.MustCompile(`(?i)(url|uri|host|endpoint|origin|domain|server|relay|region|location|resource|customjson)$`)

// destinationChanged reports whether after sends the credential anywhere before
// did not.
func destinationChanged(before, after map[string]any) bool {
	known := map[string]bool{}
	collectDestinations("", before, false, known)
	next := map[string]bool{}
	collectDestinations("", after, false, next)
	for target := range next {
		if !known[target] {
			return true
		}
	}
	return false
}

func collectDestinations(path string, value any, isDestination bool, out map[string]bool) {
	switch x := value.(type) {
	case map[string]any:
		for key, item := range x {
			if key == "allowPrivateNetworking" && item == true {
				out[path+"/"+key] = true
			}
			collectDestinations(path+"/"+key, item, isDestination || destinationField.MatchString(key), out)
		}
	case []any:
		for _, item := range x {
			collectDestinations(path, item, isDestination, out)
		}
	case string:
		if s := strings.TrimSpace(x); s != "" && (isDestination || strings.Contains(s, "://")) {
			out[path+"="+strings.TrimRight(s, "/")] = true
		}
	}
}
