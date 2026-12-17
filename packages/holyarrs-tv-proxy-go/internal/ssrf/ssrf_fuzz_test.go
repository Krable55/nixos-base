package ssrf

import (
	"strings"
	"testing"
)

func FuzzParseVideoURL(f *testing.F) {
	for _, c := range loadGolden(f).URLs {
		f.Add(c.In)
	}
	f.Add("https://b.googlevideo.com/v?ip=::1")
	f.Fuzz(func(t *testing.T, in string) {
		v, ok := ParseVideoURL(in)
		if !ok {
			if v != (Video{}) {
				t.Fatalf("refused but returned %+v", v)
			}
			return
		}
		if !strings.HasSuffix(v.Host, ".googlevideo.com") || strings.ContainsAny(v.Host, ":@/?#\\ ") || len(v.Host) > maxHost {
			t.Fatalf("host %q from %q", v.Host, in)
		}
		if !strings.HasPrefix(v.Target, "/") || !printable(v.Target) || strings.Contains(v.Target, "#") {
			t.Fatalf("target %q from %q", v.Target, in)
		}
		if v.Family != 0 && v.Family != 4 && v.Family != 6 {
			t.Fatalf("family %d", v.Family)
		}
		// Idempotent: the parts rebuild a URL that parses to the same thing.
		again, ok := ParseVideoURL("https://" + v.Host + v.Target)
		if !ok || again.Host != v.Host || again.Target != v.Target {
			t.Fatalf("not stable: %q -> %+v -> %+v", in, v, again)
		}
	})
}

func FuzzRedirect(f *testing.F) {
	for _, c := range loadGolden(f).Redirects {
		f.Add(c.Base, c.Location)
	}
	f.Fuzz(func(t *testing.T, base, location string) {
		b, ok := ParseVideoURL(base)
		if !ok {
			return
		}
		next, err := b.Redirect(location)
		if err != nil {
			if next != (Video{}) {
				t.Fatalf("error with %+v", next)
			}
			return
		}
		if !strings.HasSuffix(next.Host, ".googlevideo.com") || strings.ContainsAny(next.Host, ":@/?#\\ ") {
			t.Fatalf("%q + %q -> host %q", base, location, next.Host)
		}
		if !printable(location) {
			t.Fatalf("unprintable location accepted: %q", location)
		}
		if _, ok := ParseVideoURL("https://" + next.Host + next.Target); !ok {
			t.Fatalf("%q + %q -> %+v does not revalidate", base, location, next)
		}
	})
}

func FuzzSelectAddress(f *testing.F) {
	for _, c := range loadGolden(f).Public {
		f.Add(c.Addr, "203.0.114.9", 0)
	}
	f.Add("2607:f8b0::1", "::1", 6)
	f.Fuzz(func(t *testing.T, a, b string, family int) {
		got, err := SelectAddress([]string{a, b}, family)
		if err != nil {
			if got.IsValid() {
				t.Fatal("address returned with error")
			}
			return
		}
		if !Public(got) {
			t.Fatalf("selected non-public %s from %q %q", got, a, b)
		}
		pa, oka := parseIP(a)
		pb, okb := parseIP(b)
		if !oka || !okb || !Public(pa) || !Public(pb) {
			t.Fatalf("selected despite bad answer: %q %q", a, b)
		}
		switch family {
		case 4:
			if !got.Is4() {
				t.Fatal("wrong family")
			}
		case 6:
			if !got.Is6() {
				t.Fatal("wrong family")
			}
		}
	})
}

func FuzzFamilyOf(f *testing.F) {
	for _, c := range loadGolden(f).Queries {
		f.Add(c.Query)
	}
	f.Fuzz(func(t *testing.T, q string) {
		if v := familyOf(q); v != 0 && v != 4 && v != 6 {
			t.Fatal(v)
		}
	})
}
