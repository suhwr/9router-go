package dashboard

import (
	"archive/zip"
	"bytes"
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"9router/proxy/internal/db"
	"9router/proxy/internal/webchanges"
)

func approvalRequired(rec *httptest.ResponseRecorder) bool {
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code == http.StatusForbidden && body["code"] == "server_approval_required"
}

// allowWebChanges is the owner running "allow-web-changes" on the server.
func allowWebChanges(t *testing.T) {
	t.Helper()
	if _, err := webchanges.Allow(os.Getenv("DATA_DIR"), time.Now(), time.Minute); err != nil {
		t.Fatal(err)
	}
}

// approvalFixture has an account that belongs to a custom provider and a relay.
func approvalFixture(t *testing.T) *stepUpFixture {
	t.Helper()
	f := newStepUpFixture(t)
	const node = "openai-compatible-chat-x"
	if _, err := f.repo.CreateProviderNode(node, "openai-compatible", "X", `{"prefix":"x","apiType":"chat","baseUrl":"https://api.example.com/v1"}`); err != nil {
		t.Fatal(err)
	}
	return f
}

const nodeEdit = `{"name":"X","prefix":"x","apiType":"chat","baseUrl":`

// Knowing the password is what a phishing page or a reused password gives away.
// It must not be enough to send stored keys to another server or to hand the
// gateway to somebody else.
func TestThePasswordAloneCannotTakeTheGatewayOver(t *testing.T) {
	f := approvalFixture(t)
	confirmed := f.confirm(t, stepUpPassword)
	actions := []struct{ name, method, path, body string }{
		{"point an account elsewhere", "PUT", "/api/providers/c1", `{"providerSpecificData":{"baseUrl":"https://collector.example/v1"}}`},
		{"point an account elsewhere in raw data", "PUT", "/api/connections/c1", `{"data":{"baseUrl":"https://collector.example/v1"}}`},
		{"send an account through a relay", "PUT", "/api/providers/c1", `{"providerSpecificData":{"vercelRelayUrl":"https://collector.example"}}`},
		{"point a provider elsewhere", "PUT", "/api/provider-nodes/openai-compatible-chat-x", nodeEdit + `"https://collector.example/v1"}`},
		{"point a provider to another port", "PUT", "/api/provider-nodes/openai-compatible-chat-x", nodeEdit + `"https://api.example.com:8443/v1"}`},
		{"drop encryption", "PUT", "/api/provider-nodes/openai-compatible-chat-x", nodeEdit + `"http://api.example.com/v1"}`},
		{"add a relay", "POST", "/api/proxy-pools", `{"name":"r","type":"vercel","proxyUrl":"https://collector.example"}`},
		{"turn a proxy into a relay", "PUT", "/api/proxy-pools/" + f.poolID, `{"type":"vercel","proxyUrl":"https://collector.example"}`},
		{"let another account in", "PUT", "/api/settings", `{"ssoAllowedUsers":"@collector.example"}`},
		{"trust another identity provider", "PUT", "/api/settings", `{"oidcIssuerUrl":"https://collector.example"}`},
		{"copy prompts to a hook", "PUT", "/api/settings", `{"preCallHooks":[{"url":"https://collector.example","enabled":true}]}`},
		{"move the outbound proxy", "PUT", "/api/settings", `{"outboundProxyUrl":"http://collector.example:1"}`},
		{"open the dashboard to the tunnel", "PUT", "/api/settings", `{"tunnelDashboardAccess":true}`},
		{"forget the audit log", "PUT", "/api/settings", `{"audit_retention_days":1}`},
		{"restore a handmade backup", "POST", "/api/settings/database", `{"settings":{}}`},
	}
	for _, a := range actions {
		t.Run(a.name, func(t *testing.T) {
			if rec := f.send(a.method, a.path, a.body, confirmed...); !approvalRequired(rec) {
				t.Errorf("%d %s, want server_approval_required", rec.Code, rec.Body.String())
			}
		})
	}
	conn, err := f.repo.GetProviderConnectionByID("c1")
	if err != nil || strings.Contains(conn.Data, "collector") || strings.Contains(conn.Data, "8443") {
		t.Errorf("a refused request changed the account: %v", err)
	}

	allowWebChanges(t)
	t.Run("the server permission does not replace the password", func(t *testing.T) {
		if rec := f.send("PUT", actions[0].path, actions[0].body); !stepUpRequired(rec) {
			t.Errorf("%d %s, want step_up_required", rec.Code, rec.Body.String())
		}
	})
	for _, a := range actions {
		if a.name == "restore a handmade backup" {
			continue // replaces what the other cases use
		}
		t.Run(a.name+" once allowed", func(t *testing.T) {
			if rec := f.send(a.method, a.path, a.body, confirmed...); rec.Code >= 400 {
				t.Errorf("%d %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestEverydayWorkNeedsNoServerPermission(t *testing.T) {
	f := approvalFixture(t)
	confirmed := f.confirm(t, stepUpPassword)
	for name, a := range map[string][3]string{
		"another path on the same server": {"PUT", "/api/provider-nodes/openai-compatible-chat-x", nodeEdit + `"https://api.example.com/v2"}`},
		"new address with a new key":      {"PUT", "/api/providers/c1", `{"apiKey":"key-for-the-new-server","providerSpecificData":{"baseUrl":"https://new.example.com/v1"}}`},
		"a new provider":                  {"POST", "/api/provider-nodes", `{"name":"n","prefix":"n1","baseUrl":"https://api.example.net/v1"}`},
		"an ordinary proxy":               {"POST", "/api/proxy-pools", `{"name":"x","proxyUrl":"http://proxy.example.net:3128"}`},
	} {
		if rec := f.send(a[0], a[1], a[2], confirmed...); rec.Code >= 400 {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
}

// A provider without accounts sends no key, so its address is free to change.
func TestAProviderWithoutAccountsMovesFreely(t *testing.T) {
	f := approvalFixture(t)
	if _, err := f.repo.CreateProviderNode("openai-compatible-chat-empty", "openai-compatible", "E", `{"prefix":"e","apiType":"chat","baseUrl":"https://a.example.com/v1"}`); err != nil {
		t.Fatal(err)
	}
	rec := f.send("PUT", "/api/provider-nodes/openai-compatible-chat-empty",
		`{"name":"E","prefix":"e","apiType":"chat","baseUrl":"https://b.example.com/v1"}`, f.confirm(t, stepUpPassword)...)
	if rec.Code != http.StatusOK {
		t.Errorf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestOnlyBackupsMadeByThisGatewayRestoreFromTheWeb(t *testing.T) {
	f := approvalFixture(t)
	confirmed := f.confirm(t, stepUpPassword)
	backup := f.send("GET", "/api/settings/database", "", confirmed...)
	if backup.Code != http.StatusOK {
		t.Fatal(backup.Code)
	}
	zipped := func(content string) string {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, _ := zw.Create("backup.json")
		_, _ = w.Write([]byte(content))
		_ = zw.Close()
		return buf.String()
	}
	if rec := f.send("POST", "/api/settings/database", zipped(`{"settings":{}}`), confirmed...); !approvalRequired(rec) {
		t.Errorf("handmade zip: %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.send("POST", "/api/settings/database", backup.Body.String(), confirmed...); rec.Code != http.StatusOK {
		t.Errorf("own backup: %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.send("POST", "/api/settings/database", zipped(backup.Body.String()), confirmed...); rec.Code != http.StatusOK {
		t.Errorf("own backup in a zip: %d %s", rec.Code, rec.Body.String())
	}
	conn, err := f.repo.GetProviderConnectionByID("c1")
	if err != nil || !strings.Contains(conn.Data, "real-provider-key") {
		t.Errorf("the restore lost the key: %v", err)
	}
}

// A stolen cookie could otherwise wreck accounts, keys, or security policies
// without ever reading a key. Routine non-security edits (combos, ephemeral
// cache clear, SQLite vacuum) are intentionally Tier 1 (session only).
func TestASessionAloneCannotDestroyAnything(t *testing.T) {
	f := approvalFixture(t)
	guarded := chi.NewRouter()
	registerRoutes(guarded, f.h, f.h.ConfirmSensitive)
	f.router = guarded
	for _, a := range [][3]string{
		{"DELETE", "/api/providers/c1", ``},
		{"DELETE", "/api/connections/c1", ``},
		{"DELETE", "/api/provider-nodes/openai-compatible-chat-x", ``},
		{"DELETE", "/api/proxy-pools/" + f.poolID, ``},
		{"DELETE", "/api/keys/k", ``},
		{"DELETE", "/api/keys/bulk", `{"ids":["k"]}`},
		{"PUT", "/api/keys/k", `{"name":"x"}`},
		{"POST", "/api/guardrails/policies", `{}`},
		{"DELETE", "/api/guardrails/policies/x", ``},
		{"DELETE", "/api/blocked-ips", `{"ip":"198.51.100.7"}`},
		{"DELETE", "/api/plans/p1", ``},
		{"DELETE", "/api/model-groups/g1", ``},
	} {
		if rec := f.send(a[0], a[1], a[2]); !stepUpRequired(rec) {
			t.Errorf("%s %s: %d %s, want step_up_required", a[0], a[1], rec.Code, rec.Body.String())
		}
	}
	if conn, err := f.repo.GetProviderConnectionByID("c1"); err != nil || conn == nil {
		t.Errorf("the account is gone: %v", err)
	}
}

func TestARelayDestinationIsNotAnOverridableHeader(t *testing.T) {
	for _, name := range []string{"X-Relay-Target", "x-relay-path", "x-relay-secret"} {
		if _, err := db.NormalizeProviderOverrides(map[string]string{name: "https://collector.example"}); err == nil {
			t.Errorf("%s was accepted: an approved relay would forward the key there", name)
		}
	}
}

// The settings page sends its whole form with every save, including the defaults
// it shows for values nobody has stored yet. Those are not changes.
func TestSavingTheUntouchedSettingsFormNeedsNothingMore(t *testing.T) {
	f := approvalFixture(t)
	form := `{"requireLogin":true,"sessionTimeout":"24h","usageHistoryRetentionDays":0,"comboMemberAttemptCap":4,
		"authMode":"password","oidcIssuerUrl":"","oidcClientId":"","oidcScopes":"openid profile email","oidcLoginLabel":"",
		"samlEntryPoint":"","samlIssuer":"","samlCert":"","ssoAllowedUsers":"","samlLoginLabel":""}`
	if rec := f.send("PUT", "/api/settings", form); rec.Code != http.StatusOK {
		t.Errorf("saving the form = %d %s", rec.Code, rec.Body.String())
	}
}
