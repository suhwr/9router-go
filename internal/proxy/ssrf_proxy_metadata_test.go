package proxy

import (
	"context"
	"errors"
	"testing"
)

// Regression: NewSafeTransportForProxy inserts the caller's proxyUrl host into
// proxyAllowlist, which must NEVER override cloud metadata SSRF blocking.
func TestSafeTransportForProxyBlocksCloudMetadata(t *testing.T) {
	for _, target := range []string{
		"http://169.254.169.254:80",
		"http://100.100.100.200:80",
		"http://[fd00:ec2::254]:80",
	} {
		tr := NewSafeTransportForProxy(target)
		if tr.DialContext == nil {
			t.Fatalf("%s: expected non-nil DialContext", target)
		}
		var addr string
		switch target {
		case "http://169.254.169.254:80":
			addr = "169.254.169.254:80"
		case "http://100.100.100.200:80":
			addr = "100.100.100.200:80"
		default:
			addr = "[fd00:ec2::254]:80"
		}
		conn, err := tr.DialContext(context.Background(), "tcp", addr)
		if conn != nil {
			_ = conn.Close()
		}
		if !errors.Is(err, ErrSSRFBlocked) {
			t.Errorf("DialContext(%s) err = %v, want ErrSSRFBlocked", addr, err)
		}
	}
}
