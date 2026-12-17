package token

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

var tokenShape = regexp.MustCompile(`^[A-Za-z0-9_-]{32}$`)

// FuzzLifecycle drives arbitrary operation sequences and checks invariants that must hold in any
// state: one live token at most, revoked or replaced tokens never answer again, allowances stay in
// range, snapshots never change, and every refusal is a known error.
func FuzzLifecycle(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	f.Add([]byte{0, 0, 0, 3, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7})
	f.Add([]byte{0, 9, 9, 9, 0, 1, 2, 7, 8, 8, 3, 3})
	f.Fuzz(func(t *testing.T, script []byte) {
		c := newClock()
		tb := newTable(t, c)
		type seen struct {
			e       Entry
			url     string
			revoked bool
		}
		var all []seen
		titles := []string{movie, show}
		closedTable := false
		for i := 0; i+1 < len(script); i += 2 {
			op, arg := script[i]%10, int(script[i+1])
			switch op {
			case 0, 1:
				src := Source{Audio: arg&1 == 1, Expires: c.Wall().Add(time.Duration(arg) * 10 * time.Second)}
				if arg&2 == 2 {
					src.URL = "u" + string(rune('a'+arg%26))
				}
				e, _, err := tb.Hold(uint64(arg%5), titles[arg%2], src)
				switch {
				case err == nil:
					if !tokenShape.MatchString(e.Token()) {
						t.Fatalf("bad token %q", e.Token())
					}
					fresh := true
					for k := range all {
						if all[k].e.Token() == e.Token() {
							fresh = false
						}
					}
					if fresh {
						for k := range all {
							all[k].revoked = true // a new token replaces every older one
						}
						all = append(all, seen{e: e, url: e.URL()})
					}
				case closedTable:
					// A request with an unusable expiry is refused as 404 before the table's state matters.
					if err != ErrClosed && status(err) != 404 {
						t.Fatalf("closed table error %v", err)
					}
				default:
					if s := status(err); s != 404 && s != 503 {
						t.Fatalf("unexpected error %v", err)
					}
				}
			case 2:
				c.Advance(time.Duration(arg) * 7 * time.Second)
			case 3:
				if len(all) > 0 {
					k := arg % len(all)
					tb.Revoke(all[k].e.Token())
					if _, ok := tb.Get(all[k].e.Token()); ok {
						t.Fatal("live after Revoke")
					}
					all[k].revoked = true
				}
			case 4:
				tb.RevokeAll()
				for k := range all {
					all[k].revoked = true
				}
			case 5:
				if arg%16 == 0 {
					tb.Close()
					closedTable = true
					for k := range all {
						all[k].revoked = true
					}
				}
			case 6:
				if len(all) > 0 {
					a := all[arg%len(all)].e.Allowance()
					n := a.Take(int64(arg) << 20)
					a.Refund(n / 3)
				}
			case 7:
				tb.Get(strings.Repeat(string(rune('A'+arg%26)), arg%40))
			}
			live := 0
			for _, s := range all {
				_, ok := tb.Get(s.e.Token())
				if ok {
					live++
					if s.revoked {
						t.Fatalf("revoked/replaced token answers")
					}
				}
				if s.revoked != closedCh(s.e.Revoked()) && s.revoked {
					t.Fatal("revoked token's channel is open")
				}
				if s.e.URL() != s.url {
					t.Fatal("snapshot mutated")
				}
				if l := s.e.Allowance().Left(); l < 0 || l > AllowanceCap {
					t.Fatalf("allowance %d", l)
				}
			}
			if live > 1 {
				t.Fatalf("%d live tokens", live)
			}
		}
	})
}

func FuzzGetNeverMatchesAnythingButTheToken(f *testing.F) {
	f.Add("")
	f.Add("AAAAAAAAAAABAAAAAAAAAAIAAAAAAAAA")
	f.Add(strings.Repeat("é", 32))
	f.Add("AAAAAAAAAAABAAAAAAAAAAIAAAAAAAAA\x00")
	f.Fuzz(func(t *testing.T, s string) {
		c := newClock()
		tb := newTable(t, c)
		e := hold(t, tb, c, movie, mp4)
		_, ok := tb.Get(s)
		if ok != (s == e.Token()) {
			t.Fatalf("Get(%q) = %v", s, ok)
		}
	})
}
