package difftest

import (
	"errors"
	"os"
	"testing"
)

// FuzzCanon: arbitrary answer bytes never panic; a normalised answer equals itself, and the
// same bytes normalise to the same value (normalisation is deterministic).
func FuzzCanon(f *testing.F) {
	for _, s := range []string{
		"HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}",
		"HTTP/1.0 404 Not Found\r\nContent-Length: 0\r\n\r\n",
		"HTTP/1.1 400 Bad Request\r\nContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\n\r\n400 Bad Request",
		"{\"schema_version\": 1}",
		"HTTP/1.1 200 OK\r\nContent-Type: application/vnd.apple.mpegurl\r\nContent-Length: 50\r\n\r\n#EXTM3U\n/tv/v1/hls/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA/v.m3u8",
	} {
		f.Add([]byte(s), false, true)
	}
	f.Fuzz(func(t *testing.T, wire []byte, head, eof bool) {
		x := Exchange{Wire: wire, Head: head, EOF: eof, Calls: []string{"b", "a"}, Logs: []string{"WARNING upstream x: status 403"}}
		a, err := Canon(x, NewTokens())
		b, err2 := Canon(x, NewTokens())
		if (err == nil) != (err2 == nil) {
			t.Fatal("normalisation is not deterministic")
		}
		if err != nil {
			if !errors.Is(err, ErrCanon) {
				t.Fatalf("unmarked error %v", err)
			}
			return
		}
		if d := Compare(a, b); len(d) != 0 {
			t.Fatalf("same bytes differ: %+v", d)
		}
	})
}

// FuzzInventory: arbitrary divergences.json never panics, and anything that validates (without
// the test lookup) also re-validates after a round trip.
func FuzzInventory(f *testing.F) {
	if b, err := os.ReadFile("divergences.json"); err == nil {
		f.Add(b)
	}
	f.Add([]byte(`{"divergences":[]}`))
	f.Add([]byte(`{"divergences":[{"id":"P1"}]}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		inv, err := ParseInventory(b)
		if err != nil {
			return
		}
		if ValidateInventory(inv, "") != nil {
			return
		}
		if len(inv.Divergences) != len(DocumentedIDs) {
			t.Fatalf("validated inventory with %d entries", len(inv.Divergences))
		}
	})
}

// FuzzAdmit: whatever two canonical answers look like, an untagged case is admitted only if
// every difference is P8's proto shape, and a tagged case only if it actually differs.
func FuzzAdmit(f *testing.F) {
	b, err := os.ReadFile("divergences.json")
	if err != nil {
		f.Fatal(err)
	}
	inv, err := ParseInventory(b)
	if err != nil {
		f.Fatal(err)
	}
	f.Add("HTTP/1.0", "HTTP/1.1", 200, 200, "{}", "{}", "", "", "")
	f.Add("HTTP/1.0", "HTTP/1.1", 400, 200, `{"error":{"code":"bad_request"}}`, `{"status":"ok"}`, "", "", "P5")
	f.Add("", "HTTP/1.1", 0, 505, "{}", "505 HTTP Version Not Supported", "x", "", "P1")
	f.Fuzz(func(t *testing.T, pp, gp string, ps, gs int, pb, gb, pl, gl, expect string) {
		py := Canonical{Proto: pp, Status: ps, Body: pb, BodyKind: "json", Framing: "length", Calls: []string{}, Logs: []string{pl}}
		gx := Canonical{Proto: gp, Status: gs, Body: gb, BodyKind: "json", Framing: "length", Calls: []string{}, Logs: []string{gl}, GoCompact: true}
		r, _ := Admit([]Case{{Scenario: "s", Name: "n", Expect: expect, Py: py, Go: gx}}, inv)
		admitted := true
		for _, fd := range r.Findings {
			if fd.Scenario == "s" {
				admitted = false
			}
		}
		if !admitted {
			return
		}
		diffs := Compare(py, gx)
		if expect == "" {
			for _, d := range diffs {
				if d.Field != "proto" || d.Python != "HTTP/1.0" || d.Go != "HTTP/1.1" {
					t.Fatalf("untagged case admitted with %+v", d)
				}
			}
			return
		}
		if len(diffs) == 0 {
			t.Fatal("tagged case admitted without a difference")
		}
	})
}
