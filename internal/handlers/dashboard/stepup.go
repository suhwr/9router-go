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

// requireStepUp answers 403 unless the caller proved their password recently
// (Tier 2: password-only for 60 minutes, or any live strong confirmation).
func (h *DashboardHandler) requireStepUp(w http.ResponseWriter, r *http.Request) bool {
	return h.requireConfirmation(w, r, false)
}

// requireStrongStepUp answers 403 unless the caller proved their password AND
// 2FA (when enabled) recently (Tier 3/4: strong confirmation for 30 minutes).
// A password-only confirmation ("p") is never accepted here.
func (h *DashboardHandler) requireStrongStepUp(w http.ResponseWriter, r *http.Request) bool {
	return h.requireConfirmation(w, r, true)
}

func (h *DashboardHandler) requireConfirmation(w http.ResponseWriter, r *http.Request, strong bool) bool {
	if strong {
		if h.steppedUpStrong(r) {
			return true
		}
	} else if h.steppedUp(r) {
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
	totpRequired := method == "password" && strong && auth.TotpEnabled(h.Repo)
	if totpRequired {
		message = "Confirm your password and authenticator code to continue."
	}
	noStore(w)
	handlerutil.WriteJSON(w, http.StatusForbidden, map[string]any{
		"error":        message,
		"code":         "step_up_required",
		"method":       method,
		"totpRequired": totpRequired,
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
	return h.verifyStepUpPasswordOnly(r, r.Header.Get(passwordHeader))
}

func (h *DashboardHandler) steppedUpStrong(r *http.Request) bool {
	if trustedRequest(r) || auth.StepUpStrongValid(r, time.Now()) {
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

// requireServer answers 403 unless the owner passed strong confirmation and
// allowed this kind of change on the gateway machine. It guards what a password
// alone must not do: passwords get phished and reused, and these changes hand
// over the stored keys, the dashboard, or the evidence.
func (h *DashboardHandler) requireServer(w http.ResponseWriter, r *http.Request) bool {
	return h.requireStrongStepUp(w, r) && h.requirePermission(w, r)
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
// nobody listed below asks for the password (Tier 2), so a new one starts out
// protected.
func (h *DashboardHandler) ConfirmSensitive(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch routeGuard(r.Method, chiRoutePattern(r, r.URL.Path)) {
		case guardServer:
			if !h.requireServer(w, r) {
				return
			}
		case guardStrong:
			if !h.requireStrongStepUp(w, r) {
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
	guardStrong
	guardServer
)

// serverRoutes start programs, write files of other programs, replace or stop
// the gateway, publish it, or erase history (Tier 4: password + 2FA + server).
var serverRoutes = regexp.MustCompile(`^/api/(?:` + strings.Join([]string{
	`cli-tools/.+`,
	`tunnel/(?:enable|tailscale-enable|repair-origin)`,
	`version/(?:update|auto-update|shutdown)`,
	`system/restart`,
	`headroom/(?:start|restart|extras)`,
	`proxy-pools/[a-z]+-deploy`,
	`providers/[a-z-]+/(?:browser-login|import-chrome)`,
	`providers/\{id\}/overrides`,
	`(?:connections|providers)/\{id\}/renew-deepseek`,
	`oauth/[a-z-]+/auto-import`,
	`settings/database/(?:prune|prune-usage)`,
}, "|") + `)$`)

// strongRoutes mint, import, rotate, alter, or delete gateway API keys,
// access-control plans/model-groups, and safety/prompt-injection controls
// (Tier 3: password + 2FA when enabled, 30 min).
// PUT /api/keys/{id}/toggle is excluded so disabling a leaked key stays one click
// while re-enabling checks requireStrongStepUp inside the handler.
var strongRoutes = regexp.MustCompile(`^/api/(?:` + strings.Join([]string{
	`keys`,
	`keys/(?:import|bulk)`,
	`keys/\{id\}(?:/(?:rotate|reset-quota|models))?`,
	`plans`,
	`plans/\{id\}`,
	`model-groups`,
	`model-groups/\{name\}`,
	`guardrails(?:/policies(?:/\{id\})?|/\{id\})?`,
	`jailbreak(?:/(?:presets(?:/\{id\})?|models))?`,
}, "|") + `)$`)

// strongDeleteRoutes require Tier 3 (password + 2FA) for destructive deletes of
// core infrastructure or unbanning blocked IPs (POST /api/blocked-ips stays Tier 2
// so operators can ban an active attacker quickly).
var strongDeleteRoutes = regexp.MustCompile(`^/api/(?:` + strings.Join([]string{
	`(?:connections|providers|provider-nodes|proxy-pools)(?:/\{id\})?`,
	`blocked-ips`,
}, "|") + `)$`)

// openRoutes need the session only for non-DELETE methods (Tier 1). The first
// group decides in its handler, where it can see what changes; the second runs
// a test, preview, or refresh; the third covers routine operational edits that
// carry no credentials, external destinations, or access-control changes.
var openRoutes = regexp.MustCompile(`^/api/(?:` + strings.Join([]string{
	`(?:connections|providers|provider-nodes|proxy-pools)(?:/\{id\})?`,
	`settings`, `settings/database`, `auth/totp`, `keys/\{id\}/toggle`,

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

	`combos`, `combos/\{id\}`, `combos/(?:auto-free|auto-family|presets|reconcile)`,
	`prompts`, `prompts/\{slug\}/rollback`,
	`variants`, `variants/\{name\}`,
	`model-breakers/reset`, `model-breakers/\{provider\}/\{model\}/reset`,
	`cache/semantic/invalidate`,
	`models/custom`, `providers/\{id\}/models/\{model\}/caps`,
	`intelligence/(?:sync|overrides)`,
	`provider-nodes/\{id\}/(?:limits|quota/reset)`, `provider-nodes/availability`,
	`evals/suites`, `chaos/config`, `settings/database/vacuum`,
}, "|") + `)$`)

// openDeleteRoutes is the explicit allowlist of non-destructive daily DELETE
// actions that run on a session alone. Deleting connections, providers, nodes,
// proxy pools, settings, blocked IPs, guardrails, plans, model groups, or API
// keys is never on this list.
var openDeleteRoutes = regexp.MustCompile(`^/api/(?:` + strings.Join([]string{
	`combos/\{id\}`,
	`variants/\{name\}`,
	`cache`, `cache/entries`,
	`translator/console-logs`,
	`models/custom/\{key\}`, `providers/\{id\}/models`,
	`intelligence/(?:sync|overrides)`,
	`evals/suites/\{id\}`,
	`chaos/config`,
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
	case strongRoutes.MatchString(pattern):
		return guardStrong
	case method == http.MethodDelete && strongDeleteRoutes.MatchString(pattern):
		return guardStrong
	case method == http.MethodDelete && openDeleteRoutes.MatchString(pattern):
		return guardNone
	case method != http.MethodDelete && openRoutes.MatchString(pattern):
		return guardNone
	}
	return guardPassword
}

// HandleAuthStepUp handles POST /api/auth/step-up {password, totpCode, requireTotp}:
// it confirms the current session at either password-only (60m, Tier 2) or
// strong (30m, Tier 3/4) level depending on what the caller proved.
func (h *DashboardHandler) HandleAuthStepUp(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	session, err := r.Cookie(auth.CookieName)
	if err != nil || !auth.SessionValid(r) {
		writePlainError(w, http.StatusUnauthorized, "Sign in first")
		return
	}
	var body struct {
		Password    string `json:"password"`
		TotpCode    string `json:"totpCode"`
		RequireTotp bool   `json:"requireTotp"`
	}
	if err := json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 4096), &body); err != nil {
		writePlainError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	ip := auth.LoginClientKey(r)
	totpEnabled := auth.TotpEnabled(h.Repo)
	wantStrong := body.RequireTotp || strings.TrimSpace(body.TotpCode) != "" || !totpEnabled
	if wantStrong {
		if !h.checkPassword(r, body.Password, body.TotpCode) {
			if locked, retryAfter := auth.LoginLocked(ip); locked {
				writeLoginLocked(w, retryAfter)
				return
			}
			msg := "Wrong password."
			if totpEnabled {
				msg = "Wrong password or authenticator code."
			}
			handlerutil.WriteJSON(w, http.StatusUnauthorized, map[string]any{
				"error": msg, "totpRequired": totpEnabled,
			})
			return
		}
		auth.GrantStepUp(w, r, session.Value)
		handlerutil.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "level": "strong"})
		return
	}
	if !h.checkPasswordOnly(r, body.Password) {
		if locked, retryAfter := auth.LoginLocked(ip); locked {
			writeLoginLocked(w, retryAfter)
			return
		}
		handlerutil.WriteJSON(w, http.StatusUnauthorized, map[string]any{
			"error": "Wrong password.", "totpRequired": false,
		})
		return
	}
	auth.GrantStepUpPassword(w, r, session.Value)
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "level": "password"})
}

// serverSettings decide who gets in, where prompts and credentials go, and how
// long the evidence is kept. Changing one takes strong confirmation plus the
// server's permission.
var serverSettings = []string{
	"authMode", "ssoType", sso.AllowedUsersKey,
	"oidcIssuerUrl", "oidcClientId", "oidcClientSecret", "oidcScopes",
	"samlEntryPoint", "samlIssuer", "samlCert",
	"tunnelDashboardAccess", "tunnelToken", "tunnelCfApiToken", "tailscaleAuthKey",
	"outboundProxyEnabled", "outboundProxyUrl", "outboundNoProxy", "providerOverrides",
	"preCallHooks", "postCallHooks", "webhookUrl", "headroomUrl", "autoUpdate", db.AuditRetentionKey,
}

// strongSettings alter session lifetime or stored encrypted secrets (Tier 3:
// password + 2FA when enabled).
var strongSettings = append([]string{"sessionTimeout"}, db.SealedSettingKeys...)

// passwordSettings take a recent password check (Tier 2: password only).
var passwordSettings = []string{"guardrailsEnabled", "autoBackupEnabled", "usageHistoryRetentionDays", "webhookEnabled", "webhookEvents"}

// settingDefaults are what the settings page shows, and sends back, for a value
// nobody has stored.
var settingDefaults = map[string]any{
	"authMode": "password", "oidcScopes": "openid profile email", "usageHistoryRetentionDays": 0.0,
}

func changesServerSetting(current, updates map[string]any) bool {
	return updates["requireLogin"] == false && current["requireLogin"] != false ||
		changesSetting(serverSettings, current, updates)
}

func changesStrongSetting(current, updates map[string]any) bool {
	return changesSetting(strongSettings, current, updates)
}

func changesPasswordSetting(current, updates map[string]any) bool {
	return changesSetting(passwordSettings, current, updates)
}

func changesProviderStrategies(current, updates map[string]any) bool {
	return changesSetting([]string{"providerStrategies"}, current, updates)
}

// providerStrategiesNeedsServer reports whether a providerStrategies update
// routes any provider through an edge relay pool (which sees plaintext API
// keys and prompts).
func (h *DashboardHandler) providerStrategiesNeedsServer(current, updates map[string]any) bool {
	if !changesProviderStrategies(current, updates) || h == nil || h.Repo == nil {
		return false
	}
	nextMap, _ := updates["providerStrategies"].(map[string]any)
	curMap, _ := current["providerStrategies"].(map[string]any)
	hasActiveRelay := false
	checkedActiveRelay := false
	anyActiveRelay := func() bool {
		if checkedActiveRelay {
			return hasActiveRelay
		}
		checkedActiveRelay = true
		for _, id := range h.Repo.ActivePoolIDs() {
			if h.poolIsEdgeRelay(id) {
				hasActiveRelay = true
				break
			}
		}
		return hasActiveRelay
	}
	for provider, raw := range nextMap {
		entry, _ := raw.(map[string]any)
		if entry == nil {
			continue
		}
		var prev map[string]any
		if curMap != nil {
			prev, _ = curMap[provider].(map[string]any)
		}
		poolID := strings.TrimSpace(handlerutil.GetString(entry, "proxyPoolId"))
		prevPoolID := strings.TrimSpace(handlerutil.GetString(prev, "proxyPoolId"))
		if poolID != "" && poolID != "__none__" && poolID != prevPoolID &&
			(h.poolIsEdgeRelay(poolID) || h.providerUsesPlainHTTP(provider)) {
			return true
		}
		rot := strings.TrimSpace(handlerutil.GetString(entry, "proxyRotateStrategy"))
		prevRot := strings.TrimSpace(handlerutil.GetString(prev, "proxyRotateStrategy"))
		if db.IsProxyPoolRotation(rot) && rot != prevRot && (anyActiveRelay() || h.providerUsesPlainHTTP(provider)) {
			return true
		}
	}
	return false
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
