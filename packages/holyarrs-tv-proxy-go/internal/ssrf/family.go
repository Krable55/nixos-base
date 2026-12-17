package ssrf

import (
	"net/netip"
	"strings"
)

// FamilyOr is the address family this URL binds to, else the one carried from
// the previous hop (a redirect without ip= keeps the family; one with ip=
// replaces it). 0 means unconstrained.
func (v Video) FamilyOr(previous int) int {
	if v.Family != 0 {
		return v.Family
	}
	return previous
}

// parseIP parses an address as Python's ipaddress.ip_address does for the
// forms googlevideo and DNS produce: dotted-decimal IPv4 without leading
// zeros, or IPv6 with an optional non-empty zone containing no "%" or "/".
func parseIP(s string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, false
	}
	if z := addr.Zone(); z != "" && strings.ContainsAny(z, "%/") {
		return netip.Addr{}, false
	}
	return addr, true
}

// familyOf is the version of the first non-blank ip= query value, like
// parse_qs(query)["ip"][0]: "&" separates, "+" is a space, %XX decodes, a
// field without "=" or with an empty value is dropped.
func familyOf(query string) int {
	for _, field := range strings.Split(query, "&") {
		name, value, found := strings.Cut(field, "=")
		if !found || value == "" || unquote(name) != "ip" {
			continue
		}
		addr, ok := parseIP(unquote(value))
		switch {
		case !ok:
			return 0
		case addr.Is4():
			return 4
		default:
			return 6
		}
	}
	return 0
}

// unquote is urllib.parse.unquote_plus: invalid escapes stay literal. Bytes
// that are not UTF-8 survive as bytes, which no address parses from.
func unquote(s string) string {
	if !strings.ContainsAny(s, "+%") {
		return s
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '+':
			out = append(out, ' ')
		case c == '%' && i+2 < len(s) && hexval(s[i+1]) >= 0 && hexval(s[i+2]) >= 0:
			out = append(out, byte(hexval(s[i+1])<<4|hexval(s[i+2])))
			i += 2
		default:
			out = append(out, c)
		}
	}
	return string(out)
}

func hexval(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}
