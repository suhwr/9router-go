package auth

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
)

func ParseCIDRList(raw string) []netip.Prefix {
	var list []netip.Prefix
	for _, part := range strings.Split(raw, ",") {
		s := strings.TrimSpace(part)
		if s == "" {
			continue
		}
		if p, err := netip.ParsePrefix(s); err == nil {
			list = append(list, p)
			continue
		}
		if addr, err := netip.ParseAddr(s); err == nil {
			addr = addr.Unmap()
			bits := 32
			if addr.Is6() {
				bits = 128
			}
			list = append(list, netip.PrefixFrom(addr, bits))
		}
	}
	return list
}

var defaultCloudflareCIDRStrings = []string{
	"173.245.48.0/20",
	"103.21.244.0/22",
	"103.22.200.0/22",
	"103.31.4.0/22",
	"141.101.64.0/18",
	"108.162.192.0/18",
	"190.93.240.0/20",
	"188.114.96.0/20",
	"197.234.240.0/22",
	"198.41.128.0/17",
	"162.158.0.0/15",
	"104.16.0.0/13",
	"104.24.0.0/14",
	"172.64.0.0/13",
	"131.0.72.0/22",
	"2400:cb00::/32",
	"2606:4700::/32",
	"2803:f800::/32",
	"2405:b500::/32",
	"2405:8100::/32",
	"2a06:98c0::/29",
	"2c0f:f248::/32",
}

var defaultTrustedCIDRStrings = []string{
	"127.0.0.0/8",
	"::1/128",
}

func parsePrefixList(cidrs []string) []netip.Prefix {
	res := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		if p, err := netip.ParsePrefix(c); err == nil {
			res = append(res, p)
		}
	}
	return res
}

var (
	cfCIDRsOnce        sync.Once
	cfCIDRsParsed      []netip.Prefix
	defaultTrustOnce   sync.Once
	defaultTrustParsed []netip.Prefix
)

// DefaultCloudflareCIDRs returns standard Cloudflare CIDRs (both IPv4 and IPv6).
func DefaultCloudflareCIDRs() []netip.Prefix {
	cfCIDRsOnce.Do(func() { cfCIDRsParsed = parsePrefixList(defaultCloudflareCIDRStrings) })
	return cfCIDRsParsed
}

// DefaultTrustedProxies is what TRUST_PROXY=true trusts: a proxy on this
// machine. Trusting whole private ranges would let every neighbour on the
// network choose its own client address, so other proxies go in TRUSTED_PROXIES.
func DefaultTrustedProxies() []netip.Prefix {
	defaultTrustOnce.Do(func() { defaultTrustParsed = parsePrefixList(defaultTrustedCIDRStrings) })
	return defaultTrustParsed
}

var (
	trustedProxiesMu   sync.Mutex
	trustedProxiesKey  string
	trustedProxiesList []netip.Prefix
)

func trustedProxiesFor(raw string) []netip.Prefix {
	trustedProxiesMu.Lock()
	defer trustedProxiesMu.Unlock()
	if raw == trustedProxiesKey {
		return trustedProxiesList
	}
	trustedProxiesKey = raw
	trustedProxiesList = ParseCIDRList(raw)
	return trustedProxiesList
}

// IsIPInPrefixes checks if unmapped IP matches any prefix.
func IsIPInPrefixes(ip netip.Addr, prefixes []netip.Prefix) bool {
	ip = ip.Unmap()
	for _, p := range prefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// ResolveClientIP resolves client IP from direct socket address and forwarded headers.
func ResolveClientIP(r *http.Request, trustedCIDRs []netip.Prefix, trustCloudflare bool, cfCIDRs []netip.Prefix) string {
	ip, _ := resolveClient(r, trustedCIDRs, trustCloudflare, cfCIDRs)
	return ip
}

// resolveClient walks from the socket peer outward and stops at the first hop
// that is not a trusted proxy. viaCloudflare reports that this hop is a trusted
// Cloudflare edge, which is the only case where the CF-* headers were written
// by Cloudflare and not by the caller. The edge may be the socket peer or a hop
// recorded by a trusted local proxy (client -> Cloudflare -> Caddy -> router).
func resolveClient(r *http.Request, trustedCIDRs []netip.Prefix, trustCloudflare bool, cfCIDRs []netip.Prefix) (ip string, viaCloudflare bool) {
	remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		remoteHost = r.RemoteAddr
	}
	remoteIP, err := netip.ParseAddr(strings.TrimSpace(remoteHost))
	if err != nil {
		return remoteHost, false
	}
	remoteIP = remoteIP.Unmap()

	if trustCloudflare && IsIPInPrefixes(remoteIP, cfCIDRs) {
		if client, ok := cloudflareClient(r); ok {
			return client, true
		}
		viaCloudflare = true
	}

	if !IsIPInPrefixes(remoteIP, trustedCIDRs) {
		return remoteIP.String(), viaCloudflare
	}

	if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
		parts := strings.Split(strings.Join(xff, ","), ",")
		for i := len(parts) - 1; i >= 0; i-- {
			raw := strings.TrimSpace(parts[i])
			if raw == "" {
				continue
			}
			addr, err := netip.ParseAddr(raw)
			if err != nil {
				return remoteIP.String(), viaCloudflare // Fail closed on malformed hop
			}
			addr = addr.Unmap()
			if trustCloudflare && IsIPInPrefixes(addr, cfCIDRs) {
				if client, ok := cloudflareClient(r); ok {
					return client, true
				}
				return addr.String(), true
			}
			if !IsIPInPrefixes(addr, trustedCIDRs) {
				return addr.String(), viaCloudflare
			}
		}
	}
	return remoteIP.String(), viaCloudflare
}

func cloudflareClient(r *http.Request) (string, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("CF-Connecting-IP")))
	if err != nil {
		return "", false
	}
	return addr.Unmap().String(), true
}

// proxyTrustFromEnv reads which hops may name the client.
func proxyTrustFromEnv() (trusted []netip.Prefix, trustCloudflare bool) {
	trustProxy := strings.EqualFold(strings.TrimSpace(os.Getenv("TRUST_PROXY")), "true")
	if raw := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES")); raw != "" {
		trusted = trustedProxiesFor(raw)
	} else if trustProxy {
		trusted = DefaultTrustedProxies()
	}
	return trusted, strings.EqualFold(strings.TrimSpace(os.Getenv("TRUST_CLOUDFLARE")), "true")
}

// HasTrustedProxy reports whether TRUST_PROXY or TRUSTED_PROXIES is configured.
func HasTrustedProxy() bool {
	trusted, _ := proxyTrustFromEnv()
	return len(trusted) > 0
}

// RequestIsFromTrustedProxy reports whether the direct socket peer of r is
// listed in TRUSTED_PROXIES (or is on this machine when
// TRUST_PROXY=true). Only then may X-Forwarded-* headers be trusted.
func RequestIsFromTrustedProxy(r *http.Request) bool {
	if r == nil {
		return false
	}
	trusted, _ := proxyTrustFromEnv()
	if len(trusted) == 0 {
		return false
	}
	remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		remoteHost = r.RemoteAddr
	}
	remoteIP, err := netip.ParseAddr(strings.TrimSpace(remoteHost))
	if err != nil {
		return false
	}
	return IsIPInPrefixes(remoteIP, trusted)
}

// HidesClientBehindProxy reports that a local proxy forwarded the request but
// no trusted proxy is configured, so every client is recorded as the proxy.
func HidesClientBehindProxy(r *http.Request, resolvedIP string) bool {
	if r.Header.Get("X-Forwarded-For") == "" {
		return false
	}
	addr, err := netip.ParseAddr(resolvedIP)
	if err != nil || !addr.Unmap().IsLoopback() {
		return false
	}
	trusted, _ := proxyTrustFromEnv()
	return len(trusted) == 0
}

// LoginClientIP buckets login attempts. The stamped x-9r-real-ip is trusted
// only with the per-process peer proof (upstream trustedPeer); a TRUST_PROXY
// or TRUSTED_PROXIES is honored with right-to-left multi-hop CIDR validation.
func LoginClientIP(r *http.Request) string {
	if token := os.Getenv("NINEROUTER_PEER_TOKEN"); token != "" {
		if subtle.ConstantTimeCompare(
			[]byte(r.Header.Get("x-9r-peer-token")),
			[]byte(token),
		) == 1 {
			if ip := strings.TrimSpace(r.Header.Get("x-9r-real-ip")); ip != "" {
				return ip
			}
		}
	}

	trusted, trustCF := proxyTrustFromEnv()
	ip := ResolveClientIP(r, trusted, trustCF, DefaultCloudflareCIDRs())
	if ip == "" {
		return "unknown"
	}
	return ip
}

// ClientCountry returns the two-letter country code the request claims, for
// the spam ranking's display-only flag (issue #2661, Pro's countryFromHeaders
// behaviour). cf-ipcountry is just as forgeable as cf-connecting-ip, so it is
// read only through the same trust gate that lets a cf-connecting-ip override
// the socket address: a trusted Cloudflare edge, reached directly or through a
// trusted proxy. Anything else returns "": the capture records no country
// rather than a client-chosen one.
func ClientCountry(r *http.Request) string {
	raw := strings.TrimSpace(r.Header.Get("CF-IPCountry"))
	if len(raw) != 2 {
		return ""
	}
	trusted, trustCF := proxyTrustFromEnv()
	if !trustCF {
		return ""
	}
	if _, viaCloudflare := resolveClient(r, trusted, trustCF, DefaultCloudflareCIDRs()); !viaCloudflare {
		return ""
	}
	code := strings.ToUpper(raw)
	if code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' {
		return ""
	}
	return code
}

// LoginClientKey is the bucket that counts wrong passwords for this request.
// It depends strictly on the resolved client IP (never on the mere presence of
// an untrusted X-Forwarded-For header, so toggling headers cannot split or
// double the lockout budget). Non-loopback IPv6 addresses are normalized to
// their /64 prefix so rotating host bits inside a single /64 cannot evade the
// login lockout.
func LoginClientKey(r *http.Request) string {
	ip := LoginClientIP(r)
	if addr, err := netip.ParseAddr(ip); err == nil {
		addr = addr.Unmap()
		if addr.Is6() && !addr.IsLoopback() {
			return netip.PrefixFrom(addr, 64).Masked().String()
		}
	}
	return ip
}
