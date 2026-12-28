package sso

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"9router/proxy/internal/auth"
)

const testGatewayURL = "https://gateway.example.com"

// oidcLogin runs the real callback against a fake IdP that signs the given
// identity, and returns the response the browser would get.
func oidcLogin(t *testing.T, settings map[string]any, identity map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	t.Setenv("BASE_URL", testGatewayURL)
	t.Setenv("JWT_SECRET", "sso-allowlist-test-secret-0123456789abcdef")
	t.Setenv("DATA_DIR", t.TempDir())
	auth.ResetLoginLimiter()
	repo, cleanup := newTestRepo(t)
	t.Cleanup(cleanup)

	idp := newTestIdP(t)
	claims := idp.validClaims()
	delete(claims, "email")
	for k, v := range identity {
		claims[k] = v
	}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == discoveryPath {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer": claims["iss"], "jwks_uri": idp.jwksURI(),
				"authorization_endpoint": "https://idp.example.com/auth",
				"token_endpoint":         "http://" + r.Host + "/token",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id_token": idp.sign(t, claims), "token_type": "Bearer"})
	}))
	t.Cleanup(front.Close)

	stored := map[string]any{
		"authMode": "oidc", "oidcIssuerUrl": front.URL, "oidcClientId": "9router-client", "oidcClientSecret": "s",
	}
	for k, v := range settings {
		stored[k] = v
	}
	if err := repo.UpdateSettingsRaw(stored); err != nil {
		t.Fatalf("settings: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, testGatewayURL+oidcCallback+"?state=st&code=abc", nil)
	req.AddCookie(&http.Cookie{Name: oidcStateCookie, Value: "st"})
	req.AddCookie(&http.Cookie{Name: oidcNonceCookie, Value: "the-nonce"})
	req.AddCookie(&http.Cookie{Name: oidcVerifierCookie, Value: "v"})
	rec := httptest.NewRecorder()
	NewHandler(repo).HandleOIDCCallback(rec, req)
	return rec
}

func samlLogin(t *testing.T, settings map[string]any, email string) *httptest.ResponseRecorder {
	t.Helper()
	t.Setenv("BASE_URL", testGatewayURL)
	t.Setenv("JWT_SECRET", "sso-allowlist-test-secret-0123456789abcdef")
	t.Setenv("DATA_DIR", t.TempDir())
	auth.ResetLoginLimiter()
	repo, cleanup := newTestRepo(t)
	t.Cleanup(cleanup)
	idp := newTestSAMLIdP(t)
	stored := map[string]any{
		"authMode": "saml", "ssoType": "saml",
		"samlEntryPoint": "https://idp.example.com/sso", "samlIssuer": defaultSAMLIssuer, "samlCert": idp.certPEM,
	}
	for k, v := range settings {
		stored[k] = v
	}
	if err := repo.UpdateSettingsRaw(stored); err != nil {
		t.Fatalf("settings: %v", err)
	}
	samlReplayMu.Lock()
	clear(samlSeenIDs)
	samlReplayMu.Unlock()
	raw := idp.signedResponse(t, email, "Someone", testGatewayURL+samlACSPath, "_req1", time.Now().Add(5*time.Minute))
	form := url.Values{"SAMLResponse": {base64.StdEncoding.EncodeToString(raw)}}
	req := httptest.NewRequest(http.MethodPost, testGatewayURL+samlACSPath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: samlStateCookie, Value: "_req1"})
	rec := httptest.NewRecorder()
	NewHandler(repo).HandleSAMLACS(rec, req)
	return rec
}

func sessionCookie(rec *httptest.ResponseRecorder) string {
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.CookieName {
			return c.Value
		}
	}
	return ""
}

func requireNoSession(t *testing.T, rec *httptest.ResponseRecorder, wantReason string) {
	t.Helper()
	if sessionCookie(rec) != "" {
		t.Fatal("an identity outside the allowlist received an admin session")
	}
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "error="+wantReason) {
		t.Fatalf("location = %q, want error=%s", loc, wantReason)
	}
}

func allow(entries ...any) map[string]any { return map[string]any{AllowedUsersKey: entries} }

// Having an account at the identity provider proves who someone is, not that
// they may administer this gateway.
func TestOIDCLogin_RequiresAnAllowlistedIdentity(t *testing.T) {
	verified := map[string]any{"email": "operator@example.com", "email_verified": true}
	for name, tc := range map[string]struct {
		settings map[string]any
		identity map[string]any
		reason   string
	}{
		"no allowlist configured": {nil, verified, "sso_allowlist_required"},
		"different address":       {allow("someone-else@example.com"), verified, "sso_not_allowed"},
		"unverified address": {allow("operator@example.com"),
			map[string]any{"email": "operator@example.com", "email_verified": false}, "sso_email_unverified"},
		"verification not stated": {allow("operator@example.com"),
			map[string]any{"email": "operator@example.com"}, "sso_email_unverified"},
		"name claims are not an address": {allow("operator@example.com"),
			map[string]any{"preferred_username": "operator@example.com", "email_verified": true}, "sso_not_allowed"},
		"look-alike domain": {allow("@example.com"),
			map[string]any{"email": "x@evil-example.com", "email_verified": true}, "sso_not_allowed"},
		"two at signs": {allow("@example.com"),
			map[string]any{"email": "x@evil.com@example.com", "email_verified": true}, "sso_not_allowed"},
	} {
		t.Run(name, func(t *testing.T) {
			requireNoSession(t, oidcLogin(t, tc.settings, tc.identity), tc.reason)
		})
	}
}

func TestOIDCLogin_AdmitsAnAllowlistedIdentity(t *testing.T) {
	for name, tc := range map[string]struct{ settings, identity map[string]any }{
		"exact address, any case": {allow("Operator@Example.com"),
			map[string]any{"email": "operator@example.com", "email_verified": true}},
		"verified sent as text": {allow("operator@example.com"),
			map[string]any{"email": "operator@example.com", "email_verified": "true"}},
		"whole domain": {allow("@example.com"),
			map[string]any{"email": "operator@example.com", "email_verified": true}},
		"subject, for providers that never state email_verified": {allow("sub:user-123"), map[string]any{}},
		"list typed as text": {map[string]any{AllowedUsersKey: "a@example.com, operator@example.com"},
			map[string]any{"email": "operator@example.com", "email_verified": true}},
	} {
		t.Run(name, func(t *testing.T) {
			rec := oidcLogin(t, tc.settings, tc.identity)
			if token := sessionCookie(rec); !auth.Verify(token, auth.Secret()) {
				t.Fatalf("allowlisted identity got no valid session; location %q", rec.Header().Get("Location"))
			}
		})
	}
}

func TestSAMLLogin_RequiresAnAllowlistedIdentity(t *testing.T) {
	requireNoSession(t, samlLogin(t, nil, "operator@example.com"), "sso_allowlist_required")
	requireNoSession(t, samlLogin(t, allow("boss@example.com"), "operator@example.com"), "sso_not_allowed")
	rec := samlLogin(t, allow("operator@example.com"), "operator@example.com")
	if token := sessionCookie(rec); !auth.Verify(token, auth.Secret()) {
		t.Fatalf("allowlisted identity got no valid session; location %q", rec.Header().Get("Location"))
	}
}

// Without an allowlist nobody can sign in through SSO, so a save that also
// turns the password off would lock everyone out.
func TestSSOOnlyModeNeedsAnAllowlist(t *testing.T) {
	merged := map[string]any{
		"authMode": "oidc", "oidcIssuerUrl": "https://idp.example.com", "oidcClientId": "c", "oidcClientSecret": "s",
		SSOLastTestOKKey: map[string]any{"oidc": map[string]any{"fingerprint": fingerprintOIDC("https://idp.example.com", "c", "s")}},
	}
	if err := CheckSSOOnlyGate(merged); err == nil {
		t.Fatal("SSO-only mode was accepted without an allowlist")
	}
	merged[AllowedUsersKey] = []any{"operator@example.com"}
	if err := CheckSSOOnlyGate(merged); err != nil {
		t.Fatalf("SSO-only mode with an allowlist refused: %v", err)
	}
}

// Provider fields without a chosen mode are a half-finished form, not consent
// to open SSO.
func TestSSOStaysClosedUntilTheModeIsChosen(t *testing.T) {
	settings := allow("operator@example.com")
	settings["authMode"] = ""
	verified := map[string]any{"email": "operator@example.com", "email_verified": true}
	requireNoSession(t, oidcLogin(t, settings, verified), "oidc_not_configured")
	requireNoSession(t, samlLogin(t, settings, "operator@example.com"), "saml_not_configured")
}

func postSSOTotp(h *Handler, pending, code string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/auth/sso/totp", strings.NewReader(`{"totpCode":"`+code+`"}`))
	if pending != "" {
		req.AddCookie(&http.Cookie{Name: pendingCookie, Value: pending})
	}
	rec := httptest.NewRecorder()
	h.HandleSSOTotp(rec, req)
	return rec
}

func TestSSOLoginWaitsForTheAuthenticator(t *testing.T) {
	t.Setenv("JWT_SECRET", "sso-allowlist-test-secret-0123456789abcdef")
	t.Setenv("DATA_DIR", t.TempDir())
	auth.ResetLoginLimiter()
	repo, cleanup := newTestRepoWithKV(t)
	defer cleanup()
	if err := repo.UpdateSettingsRaw(allow("operator@example.com")); err != nil {
		t.Fatal(err)
	}
	secret, _, codes, err := auth.TotpStartSetup(repo)
	if err != nil {
		t.Fatal(err)
	}
	code, _ := auth.TotpCode(secret, time.Now())
	if !auth.TotpEnable(repo, code) {
		t.Fatal("enable authenticator")
	}

	h := NewHandler(repo)
	rec := httptest.NewRecorder()
	h.completeLogin(rec, httptest.NewRequest(http.MethodGet, testGatewayURL+oidcCallback, nil),
		identity{Email: "operator@example.com", EmailVerified: true}, auth.SessionClaims{Oidc: true})
	if sessionCookie(rec) != "" {
		t.Fatal("SSO login skipped the authenticator")
	}
	var pending string
	for _, c := range rec.Result().Cookies() {
		if c.Name == pendingCookie {
			pending = c.Value
		}
	}
	if pending == "" {
		t.Fatalf("no pending login; location %q", rec.Header().Get("Location"))
	}
	if auth.Verify(pending, auth.Secret()) {
		t.Fatal("the pending token works as a session")
	}

	if rec := postSSOTotp(h, "", codes[0]); rec.Code != http.StatusUnauthorized || sessionCookie(rec) != "" {
		t.Fatalf("a code without a pending login = %d, want 401 and no session", rec.Code)
	}
	if rec := postSSOTotp(h, pending, "000000"); rec.Code != http.StatusUnauthorized || sessionCookie(rec) != "" {
		t.Fatalf("a wrong code = %d, want 401 and no session", rec.Code)
	}
	rec = postSSOTotp(h, pending, codes[0])
	if rec.Code != http.StatusOK || !auth.Verify(sessionCookie(rec), auth.Secret()) {
		t.Fatalf("a valid code = %d, want 200 and a session: %s", rec.Code, rec.Body.String())
	}
	if rec := postSSOTotp(h, pending, codes[1]); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a finished login was reused: %d", rec.Code)
	}
}
