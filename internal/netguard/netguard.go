package netguard

import (
	"net"
	"strings"
)

// ParseIP answers the address a literal host names, ignoring an IPv6 zone.
//
// net.ParseIP reports nil for a zoned literal ("::1%lo", "fd00:ec2::254%eth0"),
// so a caller that treats nil as "not an address" skips its check and lets the
// literal through. A zone names the interface a packet leaves by — it changes
// which link the packet uses, never where it is going. Every guard in this
// repository therefore has to read the two forms the same way, which is what
// this function is for; use it instead of net.ParseIP on a host taken from a
// URL or a dial address.
func ParseIP(host string) net.IP {
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	return net.ParseIP(host)
}

var cidrBlocks = func() []*net.IPNet {
	specs := []string{
		"100.64.0.0/10",   // RFC6598 carrier-grade NAT; 100.100.100.200 is Alibaba's metadata service
		"192.0.0.0/24",    // RFC6890 IETF protocol assignments, incl. Oracle's 192.0.0.192 metadata
		"192.0.2.0/24",    // RFC5737 TEST-NET-1 documentation range
		"198.18.0.0/15",   // RFC2544 benchmark range, used by some VM host-internal networks
		"192.88.99.0/24",  // deprecated 6to4 relay anycast
		"198.51.100.0/24", // RFC5737 documentation ranges: never a real image host
		"203.0.113.0/24",
		"240.0.0.0/4",    // reserved for future use / limited broadcast (incl. 255.255.255.255)
		"::/128",         // unspecified
		"64:ff9b::/96",   // RFC6052 well-known NAT64 prefix
		"64:ff9b:1::/48", // RFC8215 local-use NAT64
		"100::/64",       // RFC6666 discard-only prefix
		"2001::/32",      // RFC4380 Teredo tunneling
		"2001:db8::/32",  // documentation
		"2002::/16",      // RFC3056 6to4
		"fec0::/10",      // deprecated site-local
	}
	return parseBlocks(specs...)
}()

// IsPrivateOrReserved reports whether an address belongs to loopback, private,
// link-local, cloud-metadata, carrier-grade-NAT, documentation or benchmark
// space — any destination an outbound request has no business reaching unless
// the operator asked for it by name.
func IsPrivateOrReserved(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		if ip4.IsLoopback() || ip4.IsPrivate() || ip4.IsLinkLocalUnicast() ||
			ip4.IsLinkLocalMulticast() || ip4.IsUnspecified() || ip4.IsMulticast() ||
			ip4[0] == 0 {
			return true
		}
	} else if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	for _, block := range cidrBlocks {
		if block.Contains(ip) {
			return true
		}
	}
	for _, block := range nat64WellKnownPrefix {
		if block.Contains(ip) {
			return true
		}
	}
	return false
}

var cloudMetadataBlocks = parseBlocks(
	"169.254.0.0/16",     // IPv4 link-local: AWS/GCP/Azure/DigitalOcean IMDS, AWS ECS (169.254.170.2)
	"100.100.100.200/32", // Alibaba Cloud
	"192.0.0.192/32",     // Oracle Cloud
	"fe80::/10",          // IPv6 link-local, which is where an IPv6 IMDS lives
	"fd00:ec2::254/128",  // AWS IMDS over IPv6
)

var nat64WellKnownPrefix = parseBlocks("64:ff9b::/96", "64:ff9b:1::/48")

// IsCloudMetadata reports whether ip is an address where a cloud hands a server
// its own credentials. No provider lives there, so allowing private networking
// never covers it. Also unwraps NAT64-synthesized IPv6 addresses (64:ff9b::/96).
func IsCloudMetadata(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, block := range cloudMetadataBlocks {
		if block.Contains(ip) {
			return true
		}
	}
	if ip16 := ip.To16(); ip16 != nil && ip.To4() == nil {
		if nat64WellKnownPrefix[0].Contains(ip16) {
			embedded := net.IPv4(ip16[12], ip16[13], ip16[14], ip16[15])
			for _, block := range cloudMetadataBlocks {
				if block.Contains(embedded) {
					return true
				}
			}
		}
	}
	return false
}

func parseBlocks(specs ...string) []*net.IPNet {
	blocks := make([]*net.IPNet, 0, len(specs))
	for _, spec := range specs {
		if _, block, err := net.ParseCIDR(spec); err == nil {
			blocks = append(blocks, block)
		}
	}
	return blocks
}
