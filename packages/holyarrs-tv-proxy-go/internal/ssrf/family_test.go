package ssrf

import "testing"

func TestFamily(t *testing.T) {
	cases := []struct {
		query string
		want  int
	}{
		{"ip=2600%3A1700%3A%3A9&x=1", 6}, {"x=1&ip=203.0.113.9", 4}, {"x=1", 0}, {"ip=junk", 0}, {"", 0},
		{"ip=2600::9", 6}, {"ip=::ffff:1.2.3.4", 6}, {"ip=%3A%3Affff%3A1.2.3.4", 6}, {"ip=fe80::1%25en0", 6},
		{"ip=1.2.3.4&ip=2600::9", 4},             // first value wins
		{"ip=&ip=2600::9", 6},                    // blank values are dropped (parse_qs)
		{"ip&ip=2600::9", 6},                     // no "=" is dropped
		{"ip=junk&ip=1.2.3.4", 0},                // first non-blank wins even when it is not an address
		{"%69p=1.2.3.4", 4}, {"i%70=1.2.3.4", 4}, // names are decoded
		{"IP=1.2.3.4", 0}, {"ipx=1.2.3.4", 0}, {"xip=1.2.3.4", 0},
		{"ip=01.2.3.4", 0}, {"ip=1.2.3", 0}, {"ip=1.2.3.4.5", 0}, {"ip=256.1.1.1", 0},
		{"ip=+1.2.3.4", 0}, {"ip=1.2.3.4+", 0}, {"ip=%201.2.3.4", 0}, {"ip=1.2.3.4%00", 0},
		{"ip=1.2.3.4;x=1", 0}, // ";" is not a separator
		{"x=1;ip=1.2.3.4", 0},
		{"ip=%zz", 0}, {"ip=%ff", 0}, {"ip=::1%", 0}, {"ip=::1%/x", 0}, {"ip=::1%a%b", 0},
		{"a=b=c&ip=1.2.3.4", 4}, {"&&ip=1.2.3.4&&", 4},
	}
	for _, c := range cases {
		v, ok := ParseVideoURL("https://b.googlevideo.com/v?" + c.query)
		if !ok {
			t.Fatalf("%q refused", c.query)
		}
		if v.Family != c.want {
			t.Errorf("%q family = %d, want %d", c.query, v.Family, c.want)
		}
	}
}

func TestFamilyOr(t *testing.T) {
	a, _ := ParseVideoURL("https://b.googlevideo.com/v?ip=1.2.3.4")
	b, _ := ParseVideoURL("https://b.googlevideo.com/v")
	if got := b.FamilyOr(6); got != 6 {
		t.Errorf("kept = %d", got)
	}
	if got := a.FamilyOr(6); got != 4 {
		t.Errorf("replaced = %d", got)
	}
	if got := b.FamilyOr(0); got != 0 {
		t.Errorf("none = %d", got)
	}
}
