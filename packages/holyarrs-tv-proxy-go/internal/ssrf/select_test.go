package ssrf

import (
	"errors"
	"net/netip"
	"testing"
)

func TestSelectAddress(t *testing.T) {
	const v4, v6 = "203.0.114.9", "2607:f8b0::1"
	cases := []struct {
		name    string
		answers []string
		family  int
		want    string
		err     error
	}{
		{"first when unconstrained", []string{v4, v6}, 0, v4, nil},
		{"first v6 when unconstrained", []string{v6, v4}, 0, v6, nil},
		{"v6 wanted", []string{v4, v6}, 6, v6, nil},
		{"v4 wanted", []string{v6, v4}, 4, v4, nil},
		{"first of the family", []string{v4, "1.1.1.1"}, 4, v4, nil},
		{"none of the family", []string{v4}, 6, "", ErrNoAddress},
		{"no answers", nil, 0, "", ErrNoAddress},
		{"no answers v6", []string{}, 6, "", ErrNoAddress},
		{"private spoils the answer", []string{v4, "10.0.0.1"}, 4, "", ErrAddress},
		{"private spoils even when unused", []string{v4, "::1"}, 4, "", ErrAddress},
		{"private first", []string{"127.0.0.1", v4}, 0, "", ErrAddress},
		{"garbage", []string{v4, "not-an-address"}, 0, "", ErrAddress},
		{"empty string", []string{""}, 0, "", ErrAddress},
		{"zoned", []string{"fe80::1%en0"}, 0, "", ErrAddress},
		{"zoned public", []string{"2607:f8b0::1%en0"}, 0, "", ErrAddress},
		{"mapped", []string{"::ffff:142.250.1.1"}, 0, "", ErrAddress},
		{"leading zero", []string{"010.0.0.1"}, 0, "", ErrAddress},
		{"padded", []string{" 8.8.8.8"}, 0, "", ErrAddress},
		{"CIDR", []string{"8.8.8.8/32"}, 0, "", ErrAddress},
		{"bad family value", []string{v4}, 5, "", ErrNoAddress},
	}
	for _, c := range cases {
		got, err := SelectAddress(c.answers, c.family)
		if !errors.Is(err, c.err) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.err)
			continue
		}
		if c.err == nil && got != netip.MustParseAddr(c.want) {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
		if c.err != nil && got.IsValid() {
			t.Errorf("%s: returned %s with an error", c.name, got)
		}
	}
}

// Every excluded range is refused as a DNS answer, alone or beside a public one.
func TestSelectAddressRefusesEveryExcludedRange(t *testing.T) {
	for _, p := range append(append([]string{}, prefixStrings(ExcludedIPv4)...), prefixStrings(ExcludedIPv6)...) {
		pre := netip.MustParsePrefix(p)
		for _, a := range []netip.Addr{pre.Masked().Addr(), lastAddr(pre)} {
			for _, answers := range [][]string{{a.String()}, {"203.0.114.9", a.String()}, {a.String(), "203.0.114.9"}} {
				if _, err := SelectAddress(answers, 0); !errors.Is(err, ErrAddress) {
					t.Errorf("%v: err = %v", answers, err)
				}
			}
		}
	}
}

func prefixStrings(list []netip.Prefix) []string {
	out := make([]string, len(list))
	for i, p := range list {
		out[i] = p.String()
	}
	return out
}
