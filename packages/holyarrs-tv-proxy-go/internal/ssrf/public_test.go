package ssrf

import (
	"net/netip"
	"testing"
)

func addr(t testing.TB, s string) netip.Addr {
	t.Helper()
	a, err := netip.ParseAddr(s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestPublicOrdinaryAddresses(t *testing.T) {
	for _, s := range []string{"8.8.8.8", "142.250.1.1", "1.1.1.1", "203.0.114.0", "2607:f8b0::1", "2600:1700::9",
		"2a00:1450:4001::1", "2001:4860:4860::8888", "2620:0:ccc::2"} {
		if !Public(addr(t, s)) {
			t.Errorf("%s not public", s)
		}
	}
}

func TestPublicRefusesInvalidAndZoned(t *testing.T) {
	if Public(netip.Addr{}) {
		t.Error("zero Addr public")
	}
	if Public(addr(t, "fe80::1%en0")) || Public(addr(t, "2607:f8b0::1%en0")) {
		t.Error("zoned address public")
	}
}

// Every excluded range: first, second, middle and last address are refused.
func TestEveryExcludedRangeIsRefused(t *testing.T) {
	for _, p := range append(append([]netip.Prefix{}, ExcludedIPv4...), ExcludedIPv6...) {
		first, last := p.Masked().Addr(), lastAddr(p)
		for _, a := range []netip.Addr{first, first.Next(), last, last.Prev()} {
			if Public(a) {
				t.Errorf("%s (in %s) is public", a, p)
			}
		}
	}
}

// The addresses just outside an excluded range are either public or covered by
// another entry: no gap hides between two ranges that should be adjacent, and
// no entry is wider than the table says.
func TestRangeNeighbours(t *testing.T) {
	for _, p := range append(append([]netip.Prefix{}, ExcludedIPv4...), ExcludedIPv6...) {
		for _, n := range []netip.Addr{p.Masked().Addr().Prev(), lastAddr(p).Next()} {
			if !n.IsValid() || n.BitLen() != p.Addr().BitLen() {
				continue
			}
			if Public(n) == covered(n) {
				t.Errorf("neighbour %s of %s: public=%v covered=%v", n, p, Public(n), covered(n))
			}
		}
	}
}

// covered is the table lookup (and the IPv6 gate) written independently of Public.
func covered(a netip.Addr) bool {
	tables := ExcludedIPv4
	if a.Is6() {
		tables = ExcludedIPv6
		if !globalUnicastV6.Contains(a) {
			return true
		}
	}
	for _, p := range tables {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func lastAddr(p netip.Prefix) netip.Addr {
	a := p.Masked().Addr()
	b := a.AsSlice()
	for i := p.Bits(); i < len(b)*8; i++ {
		b[i/8] |= 0x80 >> (i % 8)
	}
	out, _ := netip.AddrFromSlice(b)
	return out
}

func TestSpecificBoundaries(t *testing.T) {
	cases := []struct {
		addr string
		want bool
	}{
		{"9.255.255.255", true}, {"10.0.0.0", false}, {"10.255.255.255", false}, {"11.0.0.0", true},
		{"100.63.255.255", true}, {"100.64.0.0", false}, {"100.127.255.255", false}, {"100.128.0.0", true},
		{"126.255.255.255", true}, {"127.0.0.0", false}, {"127.255.255.255", false}, {"128.0.0.0", true},
		{"169.253.255.255", true}, {"169.254.0.0", false}, {"169.254.255.255", false}, {"169.255.0.0", true},
		{"172.15.255.255", true}, {"172.16.0.0", false}, {"172.31.255.255", false}, {"172.32.0.0", true},
		{"192.167.255.255", true}, {"192.168.0.0", false}, {"192.168.255.255", false}, {"192.169.0.0", true},
		{"198.17.255.255", true}, {"198.18.0.0", false}, {"198.19.255.255", false}, {"198.20.0.0", true},
		{"223.255.255.255", true}, {"224.0.0.0", false}, {"239.255.255.255", false}, {"240.0.0.0", false},
		{"255.255.255.255", false}, {"0.0.0.0", false}, {"0.255.255.255", false}, {"1.0.0.0", true},
		{"192.0.0.0", false}, {"192.0.0.255", false}, {"192.0.1.0", true}, {"192.0.2.0", false},
		{"192.0.2.255", false}, {"192.0.3.0", true}, {"198.51.99.255", true}, {"198.51.100.0", false},
		{"198.51.100.255", false}, {"198.51.101.0", true}, {"203.0.112.255", true}, {"203.0.113.0", false},
		{"203.0.113.255", false}, {"203.0.114.0", true},
		{"::", false}, {"::1", false}, {"::2", false}, {"::ffff:10.0.0.1", false}, {"::ffff:142.250.1.1", false},
		{"64:ff9b::a00:1", false}, {"64:ff9b::808:808", false}, {"100::1", false}, {"fc00::1", false},
		{"fdff:ffff::1", false}, {"fe80::1", false}, {"febf::1", false}, {"fec0::1", false},
		{"ff02::1", false}, {"ff0e::1", false}, {"2001:db8::1", false}, {"2001:db7:ffff::1", true},
		{"2001:db9::1", true}, {"2001::1", false}, {"2001:1ff::1", false}, {"2001:200::1", true},
		{"2002:a00:1::1", false}, {"2001:ffff::1", true}, {"2003::1", true}, {"1fff:ffff::1", false},
		{"2000::1", true}, {"3fff::1", false}, {"3fff:fff:ffff::1", false}, {"3fff:1000::1", true},
		{"3ffe::1", true}, {"4000::1", false}, {"5f00::1", false}, {"8000::1", false}, {"e000::1", false},
		{"2a00::1", true}, {"3fff:1000::", true},
	}
	for _, c := range cases {
		if got := Public(addr(t, c.addr)); got != c.want {
			t.Errorf("Public(%s) = %v, want %v", c.addr, got, c.want)
		}
	}
}

// Never less strict than the oracle (golden: deployed Python 3.13.15). Where this package refuses
// and Python allows are listed here, each with its reason.
var stricterThanPython = prefixes(
	"192.0.0.0/24",    // Python 3.11 allows 192.0.0.9, .10 and others inside the IETF block
	"192.31.196.0/24", // AS112-v4: Python has no entry
	"192.52.193.0/24", // AMT: Python has no entry
	"192.88.99.0/24",  // deprecated 6to4 relay: Python has no entry
	"192.175.48.0/24", // AS112 delegation: Python has no entry
	"3fff::/20",       // RFC 9637 documentation prefix, newer than Python 3.11
)

func inAny(a netip.Addr, list []netip.Prefix) bool {
	for _, p := range list {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func TestGoldenPublic(t *testing.T) {
	for _, c := range loadGolden(t).Public {
		if c.Python == nil {
			t.Fatalf("%s: oracle could not parse it", c.Addr)
		}
		got := Public(addr(t, c.Addr))
		if got && !*c.Python {
			t.Errorf("%s: Go public, Python refuses (less strict)", c.Addr)
		}
		if !got && *c.Python {
			if !inAny(addr(t, c.Addr), stricterThanPython) {
				t.Errorf("%s: Go refuses, Python allows, not documented", c.Addr)
			}
		}
	}
}

// Python 3.11 and 3.13 disagree on these (3.13 refuses; 3.11 allowed), and 3.13
// renders IPv4-mapped addresses dotted. The verdict here must not depend on
// either: refused, in both spellings.
func TestInterpreterVersionNeutralVerdicts(t *testing.T) {
	for _, s := range []string{"192.0.0.127", "192.0.0.254", "192.0.0.255", "192.0.0.9", "192.0.0.10",
		"3fff::", "3fff::1", "3fff:fff:ffff:ffff:ffff:ffff:ffff:ffff"} {
		if Public(addr(t, s)) {
			t.Errorf("%s public", s)
		}
	}
	for _, pair := range [][2]string{{"::ffff:0:0", "::ffff:0.0.0.0"}, {"::ffff:0:1", "::ffff:0.0.0.1"},
		{"::ffff:7fff:ffff", "::ffff:127.255.255.255"}, {"::ffff:ffff:fffe", "::ffff:255.255.255.254"},
		{"::ffff:ffff:ffff", "::ffff:255.255.255.255"}, {"::ffff:8efa:101", "::ffff:142.250.1.1"}} {
		a, b := addr(t, pair[0]), addr(t, pair[1])
		if a != b || Public(a) || Public(b) {
			t.Errorf("%v: equal=%v public=%v/%v", pair, a == b, Public(a), Public(b))
		}
		for _, answers := range [][]string{{pair[0]}, {pair[1]}, {"203.0.114.9", pair[1]}} {
			if _, err := SelectAddress(answers, 0); err == nil {
				t.Errorf("%v selected", answers)
			}
		}
	}
}
