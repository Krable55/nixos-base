package ssrf

import (
	"errors"
	"net/netip"
)

// Fixed reasons, safe to log.
var (
	// ErrAddress: an answer is not an address, or is not public.
	ErrAddress = errors.New("address")
	// ErrNoAddress: every answer is public but none has the wanted family.
	ErrNoAddress = errors.New("no address")
)

// SelectAddress picks the address to dial from one DNS answer set. Every
// answer must parse and be Public, whichever one is used; the first answer of
// family (4 or 6, 0 for any) is returned. It performs no second lookup, so
// the address checked is the address dialled.
func SelectAddress(answers []string, family int) (netip.Addr, error) {
	parsed := make([]netip.Addr, len(answers))
	for i, answer := range answers {
		a, ok := parseIP(answer)
		if !ok || !Public(a) {
			return netip.Addr{}, ErrAddress
		}
		parsed[i] = a
	}
	for _, a := range parsed {
		if family == 0 || family == 4 && a.Is4() || family == 6 && a.Is6() {
			return a, nil
		}
	}
	return netip.Addr{}, ErrNoAddress
}
