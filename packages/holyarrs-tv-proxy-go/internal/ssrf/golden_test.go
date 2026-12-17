package ssrf

import (
	"encoding/json"
	"os"
	"testing"
)

type golden struct {
	URLs []struct {
		In     string `json:"in"`
		OK     bool   `json:"ok"`
		Host   string `json:"host"`
		Target string `json:"target"`
		Family int    `json:"family"`
	} `json:"urls"`
	Queries []struct {
		Query  string `json:"query"`
		Family int    `json:"family"`
	} `json:"queries"`
	Redirects []struct {
		Base     string `json:"base"`
		Location string `json:"location"`
		OK       bool   `json:"ok"`
		Host     string `json:"host"`
		Target   string `json:"target"`
		Family   int    `json:"family"`
	} `json:"redirects"`
	Public []struct {
		Addr   string `json:"addr"`
		Python *bool  `json:"python"`
	} `json:"public"`
}

func loadGolden(t testing.TB) golden {
	t.Helper()
	raw, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var g golden
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

// Stricter than the oracle on purpose: a host over 253 bytes is not accepted.
func TestGoldenURLs(t *testing.T) {
	for _, c := range loadGolden(t).URLs {
		v, ok := ParseVideoURL(c.In)
		if ok != c.OK {
			t.Errorf("%q ok = %v, python %v", c.In, ok, c.OK)
			continue
		}
		if ok && (v.Host != c.Host || v.Target != c.Target || v.Family != c.Family) {
			t.Errorf("%q = %+v, python %q %q %d", c.In, v, c.Host, c.Target, c.Family)
		}
	}
}

func TestGoldenQueries(t *testing.T) {
	for _, c := range loadGolden(t).Queries {
		if got := familyOf(c.Query); got != c.Family {
			t.Errorf("%q family = %d, python %d", c.Query, got, c.Family)
		}
	}
}

// A redirect Python follows must resolve identically; one Python refuses
// must be refused. Where the oracle would follow a form this package
// deliberately refuses (see refusedOnPurpose) that is the only allowed gap.
func TestGoldenRedirects(t *testing.T) {
	for _, c := range loadGolden(t).Redirects {
		base, ok := ParseVideoURL(c.Base)
		if !ok {
			t.Fatalf("base %q", c.Base)
		}
		next, err := base.Redirect(c.Location)
		if err != nil {
			if c.OK && !refusedOnPurpose(c.Location) {
				t.Errorf("%q + %q refused (%v), python follows to %q", c.Base, c.Location, err, c.Target)
			}
			continue
		}
		if !c.OK {
			t.Errorf("%q + %q followed to %+v, python refuses", c.Base, c.Location, next)
			continue
		}
		if next.Host != c.Host || next.Target != c.Target || next.Family != c.Family {
			t.Errorf("%q + %q = %+v, python %q %q %d", c.Base, c.Location, next, c.Host, c.Target, c.Family)
		}
	}
}

// refusedOnPurpose lists the locations Python resolves but this package fails
// closed on: a scheme-relative "https:" without "//".
func refusedOnPurpose(location string) bool {
	switch location {
	case "https:/x", "https:x":
		return true
	}
	return false
}
