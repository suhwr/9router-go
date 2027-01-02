package sso

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestVerifyOIDCIDTokenRejectsAlgorithmConfusionAndUnknownKid(t *testing.T) {
	idp := newTestIdP(t)
	enc := base64.RawURLEncoding.EncodeToString

	t.Run("RS256 to HS256 confusion using public key bytes", func(t *testing.T) {
		header := fmt.Sprintf(`{"alg":"HS256","typ":"JWT","kid":%q}`, idp.kid)
		claimsJSON, _ := json.Marshal(idp.validClaims())
		unsigned := enc([]byte(header)) + "." + enc(claimsJSON)
		mac := hmac.New(sha256.New, idp.key.PublicKey.N.Bytes())
		mac.Write([]byte(unsigned))
		token := unsigned + "." + enc(mac.Sum(nil))

		if _, err := verifyOIDCIDToken(context.Background(), token,
			"https://idp.example.com", "9router-client", idp.jwksURI(), "the-nonce"); err == nil {
			t.Fatal("HS256 algorithm confusion token was accepted")
		}
	})

	t.Run("unknown kid rejected", func(t *testing.T) {
		origKid := idp.kid
		idp.kid = "unknown-kid-999"
		token := idp.sign(t, idp.validClaims())
		idp.kid = origKid

		if _, err := verifyOIDCIDToken(context.Background(), token,
			"https://idp.example.com", "9router-client", idp.jwksURI(), "the-nonce"); err == nil {
			t.Fatal("token with unknown kid was accepted")
		}
	})
}

func TestHandleOIDCStartIgnoresForgedRedirectHostAndCallbackRejectsStateReplay(t *testing.T) {
	repo, cleanup := newTestRepo(t)
	defer cleanup()
	h := NewHandler(repo)

	idp := newTestIdP(t)
	mux := http.NewServeMux()
	var srvURL string
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 srvURL,
			"authorization_endpoint": srvURL + "/authorize",
			"token_endpoint":         srvURL + "/token",
			"jwks_uri":               idp.jwksURI(),
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id_token": "not-used-on-replay"})
	})
	discSrv := httptest.NewServer(mux)
	defer discSrv.Close()
	srvURL = discSrv.URL
	setOIDCHTTPClientForTest(t, discSrv.Client())

	if err := repo.UpdateSettingsRaw(map[string]any{
		"authMode":         "oidc",
		"oidcIssuerUrl":    srvURL,
		"oidcClientId":     "9router-client",
		"oidcClientSecret": "client-secret",
		"ssoAllowedUsers":  []any{"operator@example.com"},
	}); err != nil {
		t.Fatalf("seed settings: %v", err)
	}

	// Untrusted X-Forwarded-Host must not hijack redirect_uri.
	t.Setenv("TRUST_PROXY", "")
	t.Setenv("TRUSTED_PROXIES", "")
	t.Setenv("BASE_URL", "")
	startReq := httptest.NewRequest(http.MethodGet, "https://gateway.example.com/api/auth/oidc/start", nil)
	startReq.RemoteAddr = "198.51.100.5:43210"
	startReq.Header.Set("X-Forwarded-Host", "evil.attacker.example")
	startRec := httptest.NewRecorder()
	h.HandleOIDCStart(startRec, startReq)
	if startRec.Code != http.StatusFound {
		t.Fatalf("OIDC start = %d, want 302", startRec.Code)
	}
	loc, err := url.Parse(startRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse Location: %v", err)
	}
	redir := loc.Query().Get("redirect_uri")
	if strings.Contains(redir, "evil.attacker.example") {
		t.Fatalf("redirect_uri hijacked by untrusted X-Forwarded-Host: %q", redir)
	}

	// State is single-use: once consumed, replaying the same state/code fails.
	state := loc.Query().Get("state")
	if state == "" {
		t.Fatal("missing state parameter")
	}
	var stateCookie *http.Cookie
	for _, c := range startRec.Result().Cookies() {
		if c.Name == oidcStateCookie {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatal("missing OIDC state cookie")
	}

	cb1 := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/callback?code=c1&state="+url.QueryEscape(state), nil)
	cb1.AddCookie(stateCookie)
	rec1 := httptest.NewRecorder()
	h.HandleOIDCCallback(rec1, cb1)

	// Replaying the same callback state/cookie must fail with state mismatch (never mint a session).
	cb2 := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/callback?code=c1&state="+url.QueryEscape(state), nil)
	cb2.AddCookie(stateCookie)
	rec2 := httptest.NewRecorder()
	h.HandleOIDCCallback(rec2, cb2)
	if loc2 := rec2.Header().Get("Location"); !strings.Contains(loc2, "error=") {
		t.Fatalf("replayed OIDC callback did not redirect to error: status=%d location=%q", rec2.Code, loc2)
	}
}
