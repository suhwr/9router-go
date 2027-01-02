package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"9router/proxy/internal/db"
)

func TestDefaultWebhookClientBlocksLoopbackAndMetadataSSRF(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_NETWORKING", "")
	ResetForTest()
	defer ResetForTest()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Do NOT swap httpClient: exercise the real default SSRF-safe client.
	for _, target := range []string{
		srv.URL,
		"http://169.254.169.254/latest/meta-data/",
	} {
		SetSource(sourceFor(&db.SettingsData{
			WebhookEnabled: true,
			WebhookUrl:     target,
			WebhookSecret:  "s3cret",
			WebhookEvents:  db.WebhookEventsConfig{Usage: true},
		}))
		Notify("usage", map[string]any{"event": "usage", "model": "m"})
	}
	time.Sleep(350 * time.Millisecond)

	if got := hits.Load(); got != 0 {
		t.Fatalf("SSRF guard allowed %d outbound webhook hit(s) to loopback", got)
	}
}

func TestWebhookSignatureRejectsTamperedPayload(t *testing.T) {
	ResetForTest()
	defer ResetForTest()
	srv, ch := receiver(t, 1)
	SetSource(sourceFor(&db.SettingsData{
		WebhookEnabled: true,
		WebhookUrl:     srv.URL,
		WebhookSecret:  "top-secret-key",
		WebhookEvents:  db.WebhookEventsConfig{Error: true},
	}))
	Notify("error", map[string]any{"event": "error", "status": 502})
	d := waitOne(t, ch)

	tampered := append([]byte{}, d.body...)
	tampered[0] ^= 0x01
	mac := hmac.New(sha256.New, []byte("top-secret-key"))
	mac.Write(tampered)
	if "sha256="+hex.EncodeToString(mac.Sum(nil)) == d.signature {
		t.Fatal("tampered body matched original HMAC signature")
	}
}
