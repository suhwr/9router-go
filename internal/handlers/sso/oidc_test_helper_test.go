package sso

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func setOIDCHTTPClientForTest(t *testing.T, c *http.Client) {
	t.Helper()
	prev := oidcHTTPClient
	oidcHTTPClient = c
	t.Cleanup(func() { oidcHTTPClient = prev })
}

func TestOIDCHTTPClient_BlocksPrivateAndMetadataByDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if _, err := oidcHTTPClient.Get(srv.URL); err == nil {
		t.Fatal("default oidcHTTPClient must block loopback targets")
	}
	if _, err := oidcHTTPClient.Get("http://169.254.169.254/latest/meta-data/"); err == nil {
		t.Fatal("default oidcHTTPClient must block cloud metadata targets")
	}
}
