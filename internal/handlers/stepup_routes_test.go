package handlers

import (
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/webchanges"
)

// With only a copied cookie, none of these may be reached: each one plants an
// account or a program that receives prompts, reopens password guessing, stops
// the gateway, or removes the traces. Only the gate runs here, never the
// action (see boundaryCase).
func TestASessionAloneCannotReachSensitiveRoutes(t *testing.T) {
	router, _, _ := boundaryRouter(t)
	token, err := auth.Sign(auth.Secret(), time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	guarded := map[string]bool{
		"PUT /api/providers/{id}/overrides":            true,
		"POST /api/providers/gemini-web/browser-login": true, "POST /api/providers/gemini-web/import-chrome": true,
		"POST /api/providers/deepseek-web/browser-login": true, "POST /api/providers/deepseek-web/import-chrome": true,
		"POST /api/proxy-pools/vercel-deploy": true, "POST /api/proxy-pools/deno-deploy": true,
		"POST /api/proxy-pools/cloudflare-deploy": true, "POST /api/proxy-pools/netlify-deploy": true,
		"POST /api/headroom/extras": true, "DELETE /api/headroom/extras": true,
		"POST /api/security/lockouts": true,
		"POST /api/blocked-ips":       true, "DELETE /api/blocked-ips": true,
		"POST /api/settings/database/prune": true, "POST /api/settings/database/prune-usage": true,
		"POST /api/system/restart": true,
	}
	seen, needPermission := 0, 0
	dir := os.Getenv("DATA_DIR")
	for _, c := range boundaryCases(t, router) {
		if c.method == http.MethodGet || c.method == http.MethodHead || c.method == http.MethodOptions {
			continue
		}
		want := guarded[c.method+" "+c.pattern]
		for _, prefix := range []string{"/api/oauth/", "/api/tunnel/", "/api/cli-tools/", "/api/version/"} {
			want = want || strings.HasPrefix(c.pattern, prefix)
		}
		if !want {
			continue
		}
		seen++
		req := c.request()
		req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
		rec := httptest.NewRecorder()
		c.gate.ServeHTTP(rec, req)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusForbidden || body["code"] != "step_up_required" {
			t.Errorf("%s %s with a session alone = %d", c.method, c.pattern, rec.Code)
		}

		confirmed := httptest.NewRecorder()
		auth.GrantStepUp(confirmed, req, token)
		opens := func() bool {
			return c.reached(func(r *http.Request) {
				r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
				for _, cookie := range confirmed.Result().Cookies() {
					r.AddCookie(cookie)
				}
			})
		}
		if opens() {
			continue
		}
		// The rest also needs the machine's owner.
		needPermission++
		if _, err := webchanges.Allow(dir, time.Now(), time.Minute); err != nil {
			t.Fatal(err)
		}
		if !opens() {
			t.Errorf("%s %s stays closed for its owner", c.method, c.pattern)
		}
		if err := webchanges.Stop(dir); err != nil {
			t.Fatal(err)
		}
	}
	if seen < len(guarded)+40 {
		t.Errorf("only %d sensitive routes found; the list no longer matches the router", seen)
	}
	if needPermission < 30 {
		t.Errorf("only %d routes need the permission from the server", needPermission)
	}
}

// Tests and previews are one click; settings have their own check in the handler.
func TestEverydayRoutesDoNotAskForThePassword(t *testing.T) {
	router, _, _ := boundaryRouter(t)
	token, err := auth.Sign(auth.Secret(), time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	everyday := map[string]bool{
		"GET /api/connections": true, "GET /api/tunnel/status": true, "GET /api/headroom/extras": true,
		"PUT /api/settings": true, "POST /api/combos/{id}/smart/preview": true, "POST /api/connections/{id}/test": true,
		"GET /api/version": true,
	}
	found := 0
	for _, c := range boundaryCases(t, router) {
		if !everyday[c.method+" "+c.pattern] {
			continue
		}
		found++
		if !c.reached(func(r *http.Request) { r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token}) }) {
			t.Errorf("%s %s asks for more than a session", c.method, c.pattern)
		}
	}
	if found < len(everyday) {
		t.Errorf("found %d of %d routes", found, len(everyday))
	}
}
