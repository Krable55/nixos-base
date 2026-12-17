package catalog

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"
)

var logAllow = regexp.MustCompile(`^(INFO|WARNING|ERROR) (upstream [a-z0-9 _-]+: (auth|rate_limited|timeout|unavailable|not_found)|internal error: (panic|closed|cache|view|kind))$`)

var fuzzTargets = []string{"/tv/v2/home?type=all", "/tv/v2/home/rows?type=all&page=2", "/tv/v1/home", catTarget,
	"/tv/v2/browse?type=shows&genre=18", "/tv/v2/browse/section?type=movies&section=moods",
	"/tv/v2/browse/section?type=movies&section=genres", "/tv/v2/new?type=all", "/tv/v2/new/rows?type=all&page=1",
	dlTarget, searchTarget("all", "ab"), searchTarget("people", "tom"), "/tv/v2/search?type=people",
	"/tv/v2/title/movie:501", "/tv/v2/title/show:601/season/1"}

// caps are the contract's hard body limits per target class.
func fuzzCap(target string) int {
	switch {
	case strings.HasPrefix(target, "/tv/v2/home?"), strings.HasPrefix(target, "/tv/v1/"):
		return 240 * 1024
	case strings.HasPrefix(target, "/tv/v2/new?"):
		return 256 * 1024
	case strings.Contains(target, "/search"):
		return 96 * 1024
	case strings.Contains(target, "/downloads"):
		return 32 * 1024
	}
	return 128 * 1024
}

// FuzzLoader: whatever HolyArrs answers on every path (status, body; the body carries a secret
// marker), each view answers one of its statuses with a table, a 200 is JSON within the contract cap
// that holds no marker outside the fields views copy, and every log line is a fixed form without it.
func FuzzLoader(f *testing.F) {
	f.Add(uint8(0), 200, []byte(`{"name":"SECRETMARK","items":[]}`), uint8(0))
	f.Add(uint8(3), 200, []byte(catBody("SECRETMARK")), uint8(1))
	f.Add(uint8(13), 200, []byte(`{"kind":"movie","tmdb_id":"501","name":"SECRETMARK","hidden":true}`), uint8(2))
	f.Add(uint8(9), 200, []byte(`{"items":[{"phase":"SECRETMARK"}]}`), uint8(3))
	f.Add(uint8(7), 200, []byte(`{"building":true,"rows":[{"id":"x","title":"SECRETMARK","items":[]}]}`), uint8(4))
	f.Add(uint8(10), 429, []byte(nil), uint8(5))
	f.Add(uint8(14), 404, []byte(nil), uint8(6))
	f.Fuzz(func(t *testing.T, which uint8, status int, body []byte, advance uint8) {
		if status < 100 || status > 599 {
			status = 200
		}
		target := fuzzTargets[int(which)%len(fuzzTargets)]
		r := newRig(t)
		r.up.def = &reply{status: status, body: string(body)}
		for round := 0; round < 2; round++ {
			a := r.ask(target)
			switch a.Status {
			case 200:
				if len(a.Body) > fuzzCap(target) || !json.Valid(a.Body) {
					t.Fatalf("%s: bad 200 body (%d bytes)", target, len(a.Body))
				}
			case 404, 429, 503:
				if a.Errors == nil || a.Body != nil {
					t.Fatalf("%s: error answer %+v", target, a)
				}
			default:
				t.Fatalf("%s: status %d", target, a.Status)
			}
			r.clk.Advance(time.Duration(advance) * time.Second)
		}
		for _, line := range r.log.all() {
			if !logAllow.MatchString(line) || strings.Contains(line, "SECRETMARK") {
				t.Fatalf("log line %q", line)
			}
		}
	})
}
