package oauth

import (
	"context"
	"strings"
	"testing"
)

// authcode.go passes the OAuth access token in the query string to userinfo
// endpoints. A transport error must never leak that token back in the error.
func TestFetchOAuthUserInfo_RedactsAccessTokenOnTransportError(t *testing.T) {
	const secret = "ya29.fake-oauth-access-token-secret"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := fetchOAuthUserInfo(ctx, "https://example.invalid/oauth2/v1/userinfo?access_token="+secret, secret)
	if err == nil {
		t.Fatal("expected cancelled request to fail")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("transport error leaked OAuth access_token: %v", err)
	}
}
