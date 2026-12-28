package proxy

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// Allowing private addresses is for an ollama or a second gateway. The address
// that hands out a cloud server's own credentials is never a provider, and a
// host name can start pointing at it after the URL was checked.
func TestPrivateNetworkingNeverReachesCloudMetadata(t *testing.T) {
	addresses := []string{"169.254.169.254:80", "169.254.170.2:80", "100.100.100.200:80", "192.0.0.192:80", "[fd00:ec2::254]:80", "[::ffff:169.254.169.254]:80"}
	check := func(t *testing.T, ctx context.Context, dialer *net.Dialer) {
		t.Helper()
		for _, address := range addresses {
			if err := dialer.ControlContext(ctx, "tcp", address, nil); !errors.Is(err, ErrSSRFBlocked) {
				t.Errorf("%s: %v, want it refused", address, err)
			}
		}
		if err := dialer.ControlContext(ctx, "tcp", "192.168.1.10:11434", nil); err != nil {
			t.Errorf("a LAN provider was refused: %v", err)
		}
	}
	t.Run("per connection", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(WithAllowPrivateNetworking(t.Context()), time.Second)
		defer cancel()
		check(t, ctx, NewSafeDialer())
	})
	t.Run("global switch", func(t *testing.T) {
		t.Setenv("ALLOW_PRIVATE_NETWORKING", "true")
		check(t, t.Context(), NewSafeDialer())
	})
}
