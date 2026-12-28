package tunnel

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// The downloaded program runs with the user's rights and carries all dashboard
// traffic, so a file that differs from the pinned release must never run.
func TestCloudflaredDownloadMustMatchThePinnedDigest(t *testing.T) {
	asset, err := assetName()
	if err != nil || strings.HasSuffix(asset, ".tgz") {
		t.Skip("covered on platforms with a plain binary")
	}
	t.Setenv("DATA_DIR", t.TempDir())
	previousURL, previousLookup := releaseBaseURL, binLookPathFn
	t.Cleanup(func() { releaseBaseURL, binLookPathFn = previousURL, previousLookup })
	binLookPathFn = func(string) (string, error) { return "", os.ErrNotExist }
	planted := append(append([]byte{}, magicFor()[0]...), make([]byte, minBinarySize)...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(planted) }))
	t.Cleanup(srv.Close)
	releaseBaseURL = srv.URL

	if path, err := EnsureCloudflared(t.Context()); err == nil {
		t.Fatalf("a program with an unknown digest was installed at %s", path)
	}
	if _, err := os.Stat(BinPath()); !os.IsNotExist(err) {
		t.Errorf("the rejected program stayed on disk: %v", err)
	}
}

func TestEveryPlatformHasAPinnedDigest(t *testing.T) {
	for _, asset := range []string{
		"cloudflared-windows-amd64.exe", "cloudflared-windows-386.exe", "cloudflared-darwin-amd64.tgz",
		"cloudflared-darwin-arm64.tgz", "cloudflared-linux-amd64", "cloudflared-linux-arm64", "cloudflared-linux-386",
	} {
		if len(pinnedDigests[asset]) != 64 {
			t.Errorf("%s has no pinned SHA-256", asset)
		}
	}
	if strings.Contains(releaseBaseURL, "latest") {
		t.Errorf("a moving release cannot match a pinned digest: %s", releaseBaseURL)
	}
}
