package dashboard

import (
	json "encoding/json/v2"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"time"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/config"
	"9router/proxy/internal/db"
	"9router/proxy/internal/handlers/sso"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/webchanges"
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

// requireServer answers 403 unless the owner allowed this kind of change on the
// gateway machine. It guards what a password alone must not do: passwords get
// phished and reused, and these changes hand over the stored keys, the
// dashboard, or the evidence.
func (h *DashboardHandler) requireServer(w http.ResponseWriter, r *http.Request) bool {
	return h.requireStepUp(w, r) && h.requirePermission(w, r)
}

// requirePermission is requireServer for a caller whose password was checked.
func (h *DashboardHandler) requirePermission(w http.ResponseWriter, r *http.Request) bool {
	if trustedRequest(r) || h.nothingToConfirm(r) || webchanges.Allowed(config.ResolveDataDir(), time.Now()) {
		return true
	}
	noStore(w)
	handlerutil.WriteJSON(w, http.StatusForbidden, map[string]any{
		"error": "This change has to be allowed on the server first. Run \"9router-go allow-web-changes\" there, then try again within 15 minutes.",
		"code":  "server_approval_required",
	})
	return false
}

// ConfirmSensitive guards every dashboard route that changes something. A route
// nobody listed below asks for the password, so a new one starts out protected.
func (h *DashboardHandler) ConfirmSensitive(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch routeGuard(r.Method, chiRoutePattern(r, r.URL.Path)) {
		case guardServer:
			if !h.requireServer(w, r) {
				return
			}
		case guardPassword:
			if !h.requireStepUp(w, r) {
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

type guard int

const (
	guardNone guard = iota
	guardPassword
	guardServer
)

// serverRoutes start programs, write files of other programs, replace or stop
// the gateway, publish it, or erase history.
var serverRoutes = regexp.MustCompile(`^/api/(?:` + strings.Join([]string{
	`cli-tools/.+`,
	`tunnel/(?:enable|tailscale-enable|repair-origin)`,
	`version/(?:update|auto-update|shutdown)`,
	`headroom/(?:start|restart|extras)`,
	`proxy-pools/[a-z]+-deploy`,
	`providers/[a-z-]+/(?:browser-login|import-chrome)`,
	`settings/database/(?:prune|prune-usage)`,
}, "|") + `)$`)

// openRoutes need the session only. The first group decides in its handler,
// where it can see what changes; the rest runs a test, shows a preview or
// refreshes something, and leaves nothing behind that a second click cannot undo.
var openRoutes = regexp.MustCompile(`^/api/(?:` + strings.Join([]string{
	`(?:connections|providers|provider-nodes|proxy-pools)(?:/\{id\})?`,
	`settings`, `settings/database`, `auth/totp`,

	`auth/(?:login|logout|step-up)`, `auth/(?:oidc|saml)/test`, `chat`,
	`(?:connections|providers|proxy-pools)/\{id\}/test`, `(?:connections|providers)/\{id\}/reorder`,
	`(?:providers|provider-nodes)/validate`, `provider-nodes/\{id\}/icon/detect`,
	`proxy-pools/test-all`, `settings/(?:proxy-test|currency/refresh)`,
	`combos/\{id\}/(?:test-models|smart/load|smart/preview)`,
	`models/(?:test|sync|health|auto-disable|catalog-sync|live-catalog/refresh|disabled/\{provider\})`,
	`key-templates/preview`, `jailbreak/(?:preview|resolve)`, `tokensaver/(?:rtk|caveman)/test`,
	`playground/chat`, `evals/run`, `assess`, `chaos/run`, `notifications`,
	`(?:minimax|autoclaw)/checkins/\{connectionId\}`, `(?:freebuff|free-pi)/ad/impression`,
	`headroom/proxy(?:/\*)?`, `translator/console-logs/level`,
}, "|") + `)$`)

// SessionIsEnough reports whether a route pattern runs without a password check
// in front of it.
func SessionIsEnough(method, pattern string) bool { return routeGuard(method, pattern) == guardNone }

// routeGuard says what a route pattern asks for before it runs.
func routeGuard(method, pattern string) guard {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return guardNone
	}
	if !strings.HasPrefix(pattern, "/api/") {
		pattern = "/api" + pattern // the same handlers also answer without the prefix
	}
	switch {
	case serverRoutes.MatchString(pattern):
		return guardServer
	case method != http.MethodDelete && openRoutes.MatchString(pattern):
		return guardNone
	}
	return guardPassword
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

// serverSettings decide who gets in, where prompts and credentials go, and how
// long the evidence is kept. Changing one takes the server's permission.
var serverSettings = []string{
	"authMode", "ssoType", sso.AllowedUsersKey,
	"oidcIssuerUrl", "oidcClientId", "oidcClientSecret", "oidcScopes",
	"samlEntryPoint", "samlIssuer", "samlCert",
	"tunnelDashboardAccess", "tunnelToken", "tunnelCfApiToken", "tailscaleAuthKey",
	"outboundProxyEnabled", "outboundProxyUrl", "outboundNoProxy", "providerOverrides",
	"preCallHooks", "postCallHooks", "headroomUrl", "autoUpdate", db.AuditRetentionKey,
}

// passwordSettings take a recent password check.
var passwordSettings = append([]string{"sessionTimeout", "guardrailsEnabled", "autoBackupEnabled", "usageHistoryRetentionDays"}, db.SealedSettingKeys...)

// settingDefaults are what the settings page shows, and sends back, for a value
// nobody has stored.
var settingDefaults = map[string]any{
	"authMode": "password", "oidcScopes": "openid profile email", "usageHistoryRetentionDays": 0.0,
}

func changesServerSetting(current, updates map[string]any) bool {
	return updates["requireLogin"] == false && current["requireLogin"] != false ||
		changesSetting(serverSettings, current, updates)
}

func changesPasswordSetting(current, updates map[string]any) bool {
	return changesSetting(passwordSettings, current, updates)
}

// changesSetting ignores values that stay the same: the settings page sends the
// whole form with every save.
func changesSetting(keys []string, current, updates map[string]any) bool {
	for _, key := range keys {
		next, sent := updates[key]
		if !sent || emptySetting(next) && emptySetting(current[key]) {
			continue
		}
		if current[key] == nil && next == settingDefaults[key] {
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

// keepsSecretElsewhere reports whether a stored credential would travel to a
// server that did not receive it before. Entering a new key together with the
// new address is fine: whoever does that already has the key.
func keepsSecretElsewhere(before, after map[string]any) bool {
	if !db.ConnectionSecretsKept(before, after) {
		return false
	}
	known, next := map[string]bool{}, map[string]bool{}
	collectDestinations("", before, false, known)
	collectDestinations("", after, false, next)
	for target := range next {
		field, address, _ := strings.Cut(target, "=")
		// A request template shapes what is sent, not where it goes.
		same := known[target] || strings.Contains(strings.ToLower(field), "/customjson")
		for old := range known {
			oldField, oldAddress, _ := strings.Cut(old, "=")
			same = same || field == oldField && sameOrigin(oldAddress, address)
		}
		if !same {
			return true
		}
	}
	return false
}

// sameOrigin reports whether both URLs reach the same server the same way.
func sameOrigin(a, b string) bool {
	ua, errA := url.Parse(strings.TrimSpace(a))
	ub, errB := url.Parse(strings.TrimSpace(b))
	if errA != nil || errB != nil || ua.Host == "" {
		return false
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		return map[string]string{"http": "80", "https": "443"}[strings.ToLower(u.Scheme)]
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Hostname(), ub.Hostname()) &&
		port(ua) == port(ub) && ua.User.String() == ub.User.String()
}
