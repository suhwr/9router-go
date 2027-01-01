package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/handlers/dashboard"
)

// A session cookie is the easiest thing to steal. Every route of the real
// router that changes something must stop it, whichever group mounts the route,
// and a route added later is covered without touching this test.
func TestEveryChangingRouteAsksForThePassword(t *testing.T) {
	router, repo, _ := boundaryRouter(t)
	hash, err := bcrypt.GenerateFromPassword([]byte("a-real-password-1"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateSettingsRaw(map[string]any{"password": string(hash)}); err != nil {
		t.Fatal(err)
	}
	auth.LoadSessionEpoch(repo)
	token, err := auth.Sign(auth.Secret(), time.Now(), auth.TokenTTL)
	if err != nil {
		t.Fatal(err)
	}

	// Reached without a session: signing in, first-time setup, the callbacks of
	// the identity provider, files of the page itself, the video helper, which
	// takes a token only this process knows, and model traffic with its own keys.
	public := func(pattern string) bool {
		switch pattern {
		case "/api/auth/login", "/api/auth/logout", "/api/setup", "/api/auth/saml/acs", "/api/auth/sso/totp",
			"/api/hello", "/api/modality-bridge/video/extract",
			"/favicon.ico", "/favicon.svg", "/icons.svg", "/manifest.json", "/manifest.webmanifest", "/sw.js":
			return true
		}
		for _, prefix := range []string{
			"/assets/", "/icons/", "/providers/*", "/v1", "/audio", "/batches", "/chat/", "/embeddings", "/files", "/images", "/mcp", "/messages", "/moderations",
			"/multimodal-embeddings", "/rerank", "/responses", "/scrape", "/search", "/systemone", "/videos", "/web/",
		} {
			if strings.HasPrefix(pattern, prefix) {
				return true
			}
		}
		return false
	}
	checked := 0
	for _, c := range boundaryCases(t, router) {
		switch c.method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			continue
		}
		if c.pattern == "/api/vault/rotate" {
			t.Error("the master key can be changed over the network")
		}
		if public(c.pattern) || dashboard.SessionIsEnough(c.method, c.pattern) {
			continue
		}
		req := c.request()
		req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
		rec := httptest.NewRecorder()
		c.gate.ServeHTTP(rec, req)
		checked++
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "step_up_required") {
			t.Errorf("%s %s = %d %.120s, want step_up_required", c.method, c.pattern, rec.Code, rec.Body.String())
		}
	}
	if checked < 80 {
		t.Errorf("only %d routes were checked", checked)
	}
}

// What runs on the session alone is a deliberate list. These must never be on it.
func TestDangerousRoutesNeedMoreThanASession(t *testing.T) {
	for _, route := range []string{
		"POST /headroom/start", "POST /headroom/extras", "POST /api/headroom/restart",
		"POST /api/tunnel/enable", "POST /api/version/update", "POST /api/version/shutdown",
		"POST /api/system/restart", "POST /api/cli-tools/claude-settings", "DELETE /api/providers/{id}",
		"DELETE /api/connections/{id}", "DELETE /api/provider-nodes/{id}", "DELETE /api/proxy-pools/{id}",
		"DELETE /api/settings", "DELETE /api/keys/{id}", "DELETE /api/keys/bulk",
		"DELETE /api/blocked-ips", "DELETE /api/guardrails/policies/{id}",
		"DELETE /api/model-groups/{name}", "DELETE /api/plans/{id}",
		"POST /api/oauth/kiro/auto-import", "POST /api/oauth/commandcode/auto-import",
		"POST /api/a-route-added-later", "POST /admin/health/reset",
	} {
		method, pattern, _ := strings.Cut(route, " ")
		if dashboard.SessionIsEnough(method, pattern) {
			t.Errorf("%s runs on a session alone", route)
		}
	}
}

// The guard matches route patterns, so it has to see the real one while the
// request is on its way in. An unknown combo makes the preview harmless.
func TestTheGuardSeesTheRoutePattern(t *testing.T) {
	router, repo, _ := boundaryRouter(t)
	if err := repo.UpdateSettingsRaw(map[string]any{"password": "$2a$04$unusableunusableunusableunusableunusableunusableunusab"}); err != nil {
		t.Fatal(err)
	}
	token, err := auth.Sign(auth.Secret(), time.Now(), auth.TokenTTL)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/combos/no-such-combo/smart/preview", strings.NewReader("{}"))
	req.RemoteAddr = "203.0.113.9:1"
	req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "step_up_required") || rec.Code == http.StatusUnauthorized {
		t.Errorf("a preview asked for the password: %d %s", rec.Code, rec.Body.String())
	}
}
