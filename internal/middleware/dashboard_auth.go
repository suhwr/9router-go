package middleware

import (
	"9router/proxy/internal/auth"
	"9router/proxy/internal/db"
	"9router/proxy/internal/handlerutil"
	"context"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	// DashboardEngineHeader opts an authenticated, same-origin dashboard UI test
	// runner (image/TTS/STT/embeddings/jailbreak) into using the signed dashboard
	// session cookie on engine endpoints without exposing raw API keys to the
	// browser. Because it is a non-simple custom header, browsers cannot attach
	// it cross-site without CORS preflight.
	DashboardEngineHeader = "X-9Router-Dashboard"
	// DashboardKeyIDHeader optionally scopes a dashboard engine test request to
	// an existing active API key by its row ID, resolved server-side (matching
	// HandlePlaygroundChat).
	DashboardKeyIDHeader = "X-9Router-Key-Id"
)

// IsAlwaysProtectedPath reports whether the path requires full admin session or CLI token,
// mirroring upstream ALWAYS_PROTECTED in src/dashboardGuard.js.
// Standard client API keys and requireLogin=false are forbidden here.

// PasswordHeaderCarriesOwnAuth names the one always-protected path whose handler
// re-verifies the dashboard password header itself.
//
// The header is a step-up credential the middleware cannot check on its own —
// verification needs the stored bcrypt hash, which lives in a repo the gate does
// not hold. So it is honoured only where the handler behind the gate validates
// the value: the backup download. Every other always-protected path keeps
// requiring a session or the CLI token, because none of them re-check it, and
// admitting the header by presence alone let any caller able to set one
// arbitrary header reach shutdown, self-update, health reset and the OAuth
// auto-imports.
const PasswordHeaderCarriesOwnAuth = "/api/settings/database"

// DashboardPasswordHeader is the step-up credential the backup download
// re-verifies itself. It lives here as well because the middleware has to let a
// request carrying it reach that verification.
const DashboardPasswordHeader = "x-9r-password"

func allowsPasswordHeader(path string) bool {
	return path == PasswordHeaderCarriesOwnAuth
}

func IsAlwaysProtectedPath(path string) bool {
	switch path {
	case "/api/shutdown",
		"/api/settings/database",
		"/api/settings/database/prune",
		"/api/settings/database/prune-usage",
		"/api/settings/database/vacuum",
		"/api/version/shutdown",
		"/api/version/update",
		// Restarting the process is a control action on the box, not a data
		// read: an engine client API key is a credential handed to a tenant and
		// must never be able to stop the gateway, and an install with login
		// disabled still must not expose it to anyone who can reach the port.
		"/api/system/restart",
		"/admin/health/reset",
		"/api/oauth/commandcode/auto-import",
		"/api/oauth/cursor/auto-import",
		"/api/oauth/kiro/auto-import",
		"/api/oauth/minimax-code/lease",
		// Blocklist management is an operator control: a client API key handed
		// to a tenant must never ban or unban IPs, and an install with login
		// disabled must not expose it to anyone who can reach the port.
		"/api/blocked-ips",
		// Lockout management is the same class of operator control: lifting a
		// login lockout re-opens the login route for that IP, so a client API
		// key must never do it. TOTP second factor (#2663) is the same class:
		// enabling it locks password login behind an authenticator code and
		// the setup response carries the pending secret, so a client API key
		// must never reach it — an install with login disabled included.
		"/api/security/lockouts",
		"/api/auth/totp",
		// Browser cookie and local login extraction read host credentials;
		// client API keys and requireLogin=false must never reach them.
		"/api/providers/gemini-web/import-chrome",
		"/api/providers/deepseek-web/import-chrome",
		"/api/providers/gemini-web/browser-login",
		"/api/providers/deepseek-web/browser-login":
		return true
	default:
		if strings.HasPrefix(path, "/api/providers/") && strings.HasSuffix(path, "/overrides") {
			return true
		}
		if (strings.HasPrefix(path, "/api/connections/") || strings.HasPrefix(path, "/api/providers/")) && strings.HasSuffix(path, "/renew-deepseek") {
			return true
		}
		return false
	}
}

var storageMaintenancePaths = map[string]bool{
	"/api/settings/database/prune":       true,
	"/api/settings/database/prune-usage": true,
	"/api/settings/database/vacuum":      true,
}

// RequireConsoleLogAuth gates console-log APIs to dashboard sessions or the
// local CLI token. Engine client API keys never grant access to operational
// logs, and requireLogin=false still allows an unauthenticated local dashboard.
func RequireConsoleLogAuth(repo *db.Repo) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !auth.LoginRequiredFor(repo, r) ||
				auth.SessionValid(r) ||
				auth.ValidCLIToken(r.Header.Get(auth.CLITokenHeader)) {
				if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
					if RejectCrossSiteDashboardMutation(w, r) {
						return
					}
				}
				next.ServeHTTP(w, r)
				return
			}
			handlerutil.WriteJSONError(w, http.StatusUnauthorized, "Unauthorized: dashboard session required")
		})
	}
}

// isEngineAPIPath lists the /api paths that exist for engine clients: the model
// list and the Ollama-compatible chat. Every other /api path is management.
func isEngineAPIPath(method, path string) bool {
	switch method {
	case http.MethodGet, http.MethodHead:
		return path == "/api/models" || path == "/api/tags" ||
			path == "/api/v1/models" || strings.HasPrefix(path, "/api/v1/models/")
	case http.MethodPost:
		return path == "/api/chat"
	}
	return false
}

// enginePaths are the routes an engine API key opens, together with everything
// below them. The same routes also answer under /v1 and /v1beta.
var enginePaths = []string{
	"/audio", "/batches", "/changelog", "/chat/completions", "/embeddings", "/files",
	"/images", "/mcp", "/me", "/messages", "/moderations", "/models", "/multimodal-embeddings", "/rerank",
	"/responses", "/scrape", "/search", "/systemone", "/tags", "/videos", "/web/fetch",
}

func isEnginePath(path string) bool {
	if rest, ok := strings.CutPrefix(path, "/v1beta"); ok {
		path = rest
	}
	for strings.HasPrefix(path, "/v1/") {
		path = path[len("/v1"):]
	}
	for _, p := range enginePaths {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

// RequireEngineAuth gates the engine router. Model traffic needs an API key,
// or an explicit same-origin authenticated dashboard test request carrying
// X-9Router-Dashboard: 1 + a valid signed session cookie (so built-in media
// and jailbreak test utilities work without exposing raw sk-... keys to the
// browser). The router also carries management routes (/headroom starts
// processes and installs packages), so any path not listed in enginePaths goes
// through the dashboard gate and is closed to engine keys.
func RequireEngineAuth(repo *db.Repo, guards ...func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		engine := RequireApiKey(repo)(next)
		guarded := next
		for _, guard := range slices.Backward(guards) {
			guarded = guard(guarded)
		}
		management := RequireDashboardAuth(repo)(guarded)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isEnginePath(r.URL.Path) {
				if ExtractApiKey(r) == "" &&
					r.Header.Get(DashboardEngineHeader) == "1" &&
					auth.SessionValid(r) {
					if RejectCrossSiteDashboardMutation(w, r) {
						return
					}
					ctx := r.Context()
					if keyID := strings.TrimSpace(r.Header.Get(DashboardKeyIDHeader)); keyID != "" {
						if repo == nil {
							handlerutil.WriteJSONError(w, http.StatusServiceUnavailable, "repository unavailable")
							return
						}
						apiKeyObj, err := repo.GetApiKeyByID(keyID)
						if err != nil || apiKeyObj == nil || apiKeyObj.IsActive != 1 {
							handlerutil.WriteJSONError(w, http.StatusBadRequest, "unknown or inactive API key")
							return
						}
						if isApiKeyExpired(apiKeyObj, time.Now()) {
							handlerutil.WriteJSONError(w, http.StatusBadRequest, "API key expired")
							return
						}
						ctx = context.WithValue(ctx, ApiKeyContextKey, apiKeyObj)
					}
					next.ServeHTTP(w, r.WithContext(ctx))
					return
				}
				engine.ServeHTTP(w, r)
				return
			}
			management.ServeHTTP(w, r)
		})
	}
}

// CallerIsDashboardPrivileged reports whether the request should be served
// secret material, as opposed to an engine client key.
//
// The dashboard gate admits three kinds of caller: a valid session cookie, the
// local CLI token, and — when requireLogin is off — anything at all. The first
// two are operator credentials. The third is not a credential, but it is the
// default local install reaching its own dashboard over loopback and the only
// way that install could manage keys at all; excluding it would show an
// operator with login disabled a table of masks and no way to reveal one.
// An engine client key is the single excluded caller: it is handed to a client
// app, and F-6 existed so it could not dump the rest of the key set.
func CallerIsDashboardPrivileged(repo *db.Repo, r *http.Request) bool {
	if !auth.LoginRequiredFor(repo, r) {
		return true
	}
	return auth.SessionValid(r) ||
		auth.ValidCLIToken(r.Header.Get(auth.CLITokenHeader))
}

// RequireAdminAuth ensures that only requests with a valid dashboard session
// (auth_token cookie) or local CLI token (x-9r-cli-token) can proceed. Client
// API keys are rejected.
//
// The password header is admitted on exactly one path — the backup download —
// whose handler re-verifies it against the stored hash before exporting.
// Without that exception the re-check was unreachable over HTTP, so the step-up
// path existed only in tests mounting the handler directly, and an operator
// scripting a backup had no credential that worked from outside the process.
// The scoping is load-bearing: this gate fronts /api/version/shutdown,
// /api/version/update and /admin/health/reset, whose handlers verify no
// credential of their own, so accepting the header by presence there turned an
// arbitrary header into remote shutdown, remote self-update, and a health reset.
func RequireAdminAuth() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if auth.SessionValid(r) ||
				auth.ValidCLIToken(r.Header.Get(auth.CLITokenHeader)) ||
				allowsPasswordHeader(r.URL.Path) && r.Header.Get(DashboardPasswordHeader) != "" {
				if RejectCrossSiteDashboardMutation(w, r) {
					return
				}
				next.ServeHTTP(w, r)
				return
			}
			handlerutil.WriteJSONError(w, http.StatusUnauthorized, "Unauthorized: admin session or CLI token required")
		})
	}
}

// RequireDashboardAuth gates the management API. It admits a login session, the
// local CLI token, or a request from this machine when login is off.
//
// An engine API key is not a management credential. It is handed to client
// applications, and when it was accepted here one leaked key was enough to turn
// login off and read every provider credential. The only exceptions are the
// client-facing paths in isEngineAPIPath.
func RequireDashboardAuth(repo *db.Repo) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		engine := RequireApiKey(repo)(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Always-protected routes strictly require valid session cookie or CLI token (upstream parity).
			// API keys and requireLogin=false are forbidden here. The dashboard
			// password header is admitted only on the backup download, which
			// re-verifies it against the stored hash — without that the step-up
			// credential could never reach the handler over HTTP, so a scripted
			// backup had no working credential (issue #47). The other
			// always-protected paths verify no credential themselves, so a header
			// present on them must not count as anything (see allowsPasswordHeader).
			if IsAlwaysProtectedPath(r.URL.Path) {
				if auth.SessionValid(r) ||
					auth.ValidCLIToken(r.Header.Get(auth.CLITokenHeader)) ||
					allowsPasswordHeader(r.URL.Path) && r.Header.Get(DashboardPasswordHeader) != "" {
					if RejectCrossSiteDashboardMutation(w, r) {
						return
					}
					next.ServeHTTP(w, r)
					return
				}
				// The three storage-maintenance actions are the one exception:
				// with login off the dashboard operator has no session to
				// present, and refusing them there leaves the profile page
				// with buttons that can only ever answer 401. An install that
				// requires a login keeps the full gate above.
				if storageMaintenancePaths[r.URL.Path] && !auth.LoginRequiredFor(repo, r) {
					if RejectCrossSiteDashboardMutation(w, r) {
						return
					}
					next.ServeHTTP(w, r)
					return
				}
				handlerutil.WriteJSONError(w, http.StatusUnauthorized, "Unauthorized: admin session or CLI token required")
				return
			}

			// POST /api/chat is an engine inference endpoint and must always
			// authenticate with an API key, never ride requireLogin=false.
			if r.Method == http.MethodPost && r.URL.Path == "/api/chat" {
				engine.ServeHTTP(w, r)
				return
			}

			if CallerIsDashboardPrivileged(repo, r) {
				if RejectCrossSiteDashboardMutation(w, r) {
					return
				}
				next.ServeHTTP(w, r)
				return
			}
			if isEngineAPIPath(r.Method, r.URL.Path) {
				engine.ServeHTTP(w, r)
				return
			}
			handlerutil.WriteJSONError(w, http.StatusUnauthorized, "Unauthorized: dashboard session required")
		})
	}
}

// RequireDashboardPage redirects browser navigations to /login when login is
// required and the session cookie is missing, mirroring upstream's
// dashboardGuard redirect for /dashboard routes. A tunnel/tailscale host with
// dashboard access disabled is also bounced to /login (upstream parity).
func RequireDashboardPage(repo *db.Repo) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			loginRequired := auth.LoginRequiredFor(repo, r)
			if loginRequired && tunnelPageBlocked(repo, r) {
				http.Redirect(w, r, "/login", http.StatusFound)
				return
			}
			if !loginRequired || auth.SessionValid(r) {
				next.ServeHTTP(w, r)
				return
			}
			http.Redirect(w, r, "/login", http.StatusFound)
		})
	}
}

func tunnelPageBlocked(repo *db.Repo, r *http.Request) bool {
	raw, err := repo.GetSettingsRaw()
	if err != nil || raw == nil {
		return false
	}
	return auth.TunnelLoginBlocked(r, raw)
}
