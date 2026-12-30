package netguard

import (
	"net"
	"testing"
)

func FuzzParseIPAndPrivacy(f *testing.F) {
	seeds := []string{
		"127.0.0.1",
		"::1",
		"::ffff:127.0.0.1",
		"::ffff:169.254.169.254",
		"[::1%25eth0]",
		"fe80::1%eth0",
		"169.254.169.254",
		"fd00:ec2::254",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"100.64.0.1",
		"0.0.0.0",
		"8.8.8.8",
		"1.1.1.1",
		"2606:4700:4700::1111",
		"0177.0.0.1",
		"2130706433",
		"",
		"localhost",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		ip := ParseIP(raw)
		if ip == nil {
			return
		}
		// Security invariants: loopback, unspecified, link-local, RFC1918, and
		// cloud metadata IPs MUST always classify as private/reserved.
		if ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsPrivate() {
			if !IsPrivateOrReserved(ip) {
				t.Fatalf("SECURITY INVARIANT VIOLATION: %q (parsed %s) must be IsPrivateOrReserved=true", raw, ip)
			}
		}
		if ip.Equal(net.ParseIP("169.254.169.254")) || ip.Equal(net.ParseIP("fd00:ec2::254")) {
			if !IsCloudMetadata(ip) || !IsPrivateOrReserved(ip) {
				t.Fatalf("SECURITY INVARIANT VIOLATION: cloud metadata %s not blocked", ip)
			}
		}
	})
}
