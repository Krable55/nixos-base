package source

import (
	"regexp"
	"strconv"
	"time"
)

// stampPattern is RFC 3339 as Go writes it: ASCII digits only, an upper-case T and Z, one to
// twelve fraction digits at most, and an explicit offset.
var stampPattern = regexp.MustCompile(
	`\A(\d{4})-(\d\d)-(\d\d)T(\d\d):(\d\d):(\d\d)(?:\.\d{1,12})?(?:Z|([+-])([01]\d|2[0-3]):([0-5]\d))\z`)

// parseStamp is the UTC instant of an RFC 3339 time that states its offset. Fractions of a
// second are dropped, which only shortens a token. It never consults local time.
func parseStamp(s string) (time.Time, bool) {
	m := stampPattern.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, false
	}
	var f [6]int
	for i := range f {
		f[i], _ = strconv.Atoi(m[i+1])
	}
	if f[0] < 1 { // there is no year 0
		return time.Time{}, false
	}
	t := time.Date(f[0], time.Month(f[1]), f[2], f[3], f[4], f[5], 0, time.UTC)
	// time.Date normalizes February 30th and hour 24; a real date reads back unchanged.
	if read := [6]int{t.Year(), int(t.Month()), t.Day(), t.Hour(), t.Minute(), t.Second()}; read != f {
		return time.Time{}, false
	}
	// Z has no sign or digits: Atoi of "" is 0, so the offset is zero.
	hours, _ := strconv.Atoi(m[8])
	minutes, _ := strconv.Atoi(m[9])
	offset := time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute
	if m[7] == "+" {
		offset = -offset
	}
	return t.Add(offset), true
}
