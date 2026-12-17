package ssrf

import (
	"net/netip"
)

func prefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(list))
	for i, s := range list {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// ExcludedIPv4 is the IANA IPv4 special-purpose registry plus multicast and
// the reserved class E block. It is the whole of what Public refuses in IPv4,
// and is a superset of what the Python oracle's public() refuses.
var ExcludedIPv4 = prefixes(
	"0.0.0.0/8",       // "this network", includes 0.0.0.0
	"10.0.0.0/8",      // private
	"100.64.0.0/10",   // carrier-grade NAT
	"127.0.0.0/8",     // loopback
	"169.254.0.0/16",  // link local, cloud metadata
	"172.16.0.0/12",   // private
	"192.0.0.0/24",    // IETF protocol assignments (whole block, stricter than Python)
	"192.0.2.0/24",    // documentation TEST-NET-1
	"192.31.196.0/24", // AS112-v4
	"192.52.193.0/24", // AMT
	"192.88.99.0/24",  // deprecated 6to4 relay anycast
	"192.168.0.0/16",  // private
	"192.175.48.0/24", // direct delegation AS112
	"198.18.0.0/15",   // benchmarking
	"198.51.100.0/24", // documentation TEST-NET-2
	"203.0.113.0/24",  // documentation TEST-NET-3
	"224.0.0.0/4",     // multicast
	"240.0.0.0/4",     // reserved, includes 255.255.255.255 broadcast
)

// ExcludedIPv6 lists the special-purpose IPv6 blocks. Only 2000::/3 is
// allocated as global unicast, so Public requires membership of it first; the
// entries outside it are kept so the table documents every refused form,
// including the ones that embed an IPv4 address.
var ExcludedIPv6 = prefixes(
	"::/128",         // unspecified
	"::1/128",        // loopback
	"::ffff:0:0/96",  // IPv4-mapped
	"64:ff9b::/96",   // NAT64 well-known prefix
	"64:ff9b:1::/48", // local-use NAT64
	"100::/64",       // discard-only
	"2001::/23",      // IETF protocol assignments incl. Teredo 2001::/32, benchmarking, ORCHID
	"2001:db8::/32",  // documentation
	"2002::/16",      // 6to4
	"3fff::/20",      // documentation (RFC 9637)
	"5f00::/16",      // SRv6 SIDs
	"fc00::/7",       // unique local
	"fe80::/10",      // link local
	"fec0::/10",      // deprecated site local
	"ff00::/8",       // multicast
)

var globalUnicastV6 = netip.MustParsePrefix("2000::/3")

// Public reports whether a is an ordinary global unicast address that may be
// connected to. An invalid or zoned address is never public.
func Public(a netip.Addr) bool {
	if !a.IsValid() || a.Zone() != "" {
		return false
	}
	table := ExcludedIPv4
	if a.Is6() {
		if a.Is4In6() || !globalUnicastV6.Contains(a) {
			return false
		}
		table = ExcludedIPv6
	}
	for _, p := range table {
		if p.Contains(a) {
			return false
		}
	}
	return true
}
