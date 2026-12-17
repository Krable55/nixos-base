package views

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

var relAt = time.Date(2026, 12, 5, 20, 15, 0, 0, time.UTC)

func relIDs(id int64, scope string) string { return fmt.Sprintf("rl-%016x", id) }

func relGroups(g string) string { return "gk-" + fmt.Sprintf("%016x", len(g)) }

func relPart(t *testing.T, body string) Part {
	t.Helper()
	raw, err := Decode([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	v := ReleasesSpec("movie:438631", 55, "").Parse(raw)
	if v == nil {
		t.Fatalf("unusable: %s", body)
	}
	return Part{Fetched: relAt, Value: v}
}

// The contract's first example, rebuilt from an upstream answer that also carries every private
// field the TV must never see.
const relUpstream = `{"releases":[
{"id":1001,"name":"Dune.2021.2160p.WEB-DL.DV.Atmos-FLUX","size":18253611008,"protocol":"usenet","state":"chosen",
 "source_id":4,"source_name":"NZBgeek","info_url":"https://nzbgeek.example/x","slot_id":900,"version":"4K","title_id":55,
 "title_name":"Dune","episode":"S01E02","published_at":"2026-12-02T20:00:00Z","outcome":"chosen","passed":true,"rank":1,
 "points":120,"step":"2160p_web","needs_force":false,"reasons":[{"code":"rank.first","effect":"rank","text":"best of FLUX"}],
 "read":{"resolution":2160,"source":"webdl","codec":"hevc","hdr":["dv"],"atmos":true,"group":"FLUX"},
 "verdict":{"group":"FLUX"}},
{"id":1002,"name":"x","size":11811160064,"protocol":"torrent","state":"judged","published_at":"2025-10-21T12:00:00Z",
 "passed":true,"rank":2,"points":85,"step":"1080p_bluray","needs_force":false,
 "reasons":[{"code":"rank.lost","effect":"rank","text":"lost to FLUX"}],
 "read":{"resolution":1080,"source":"BluRay","codec":"x264","audio":"DTS-HD MA","channels":"5.1","group":"GRP2"}},
{"id":1003,"name":"x.CAM","size":1395864371,"protocol":"torrent","state":"refused","passed":false,"rank":0,"points":0,
 "step":"cam","needs_force":true,"reasons":[{"code":"step.not_allowed","effect":"fail","text":"CAM by 10.0.0.1"}]},
{"id":1004,"name":"x-BAD","size":0,"protocol":"usenet","state":"refused","passed":false,"rank":0,"points":0,
 "step":"1080p_web","needs_force":true,"reasons":[{"code":"points.total","effect":"add","text":"x"},
 {"code":"hard.blocked_group","effect":"fail","text":"BAD is blocked"}],"read":{"resolution":1080,"source":"webrip","group":"BAD"}}
],"total":37,"limit":100,"offset":0,"running_job_ids":[],"rules_changed":false}`

func TestReleasesContractExample(t *testing.T) {
	r, body, err := BuildReleases("movie:438631", relPart(t, relUpstream), allowAll, relIDs, relGroups)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schema_version":2,"generated_at":"2026-12-05T20:15:00Z","scope":"movie:438631","building":false,` +
		`"rules_changed":false,"all_count":37,"good_count":2,"releases":[` +
		`{"id":"rl-00000000000003e9","quality":"2160p_web","resolution":2160,"tags":["2160p","WEB-DL","HEVC","DV","Atmos"],` +
		`"size":18253611008,"age_days":3,"protocol":"usenet","points":120,"rank":1,"status":"chosen","good":true,` +
		`"reason":"best","group_key":"gk-0000000000000004","actions":["never","block"]},` +
		`{"id":"rl-00000000000003ea","quality":"1080p_bluray","resolution":1080,"tags":["1080p","BluRay","AVC","DTS-HD MA","5.1"],` +
		`"size":11811160064,"age_days":410,"protocol":"torrent","points":85,"rank":2,"status":"available","good":true,` +
		`"reason":"ranked_lower","group_key":"gk-0000000000000004","actions":["pick","never","block"]},` +
		`{"id":"rl-00000000000003eb","quality":"cam","tags":[],"size":1395864371,"protocol":"torrent","status":"refused",` +
		`"good":false,"reason":"quality_not_allowed","actions":["never"]},` +
		`{"id":"rl-00000000000003ec","quality":"1080p_web","resolution":1080,"tags":["1080p","WEBRip"],"protocol":"usenet",` +
		`"status":"blocked","good":false,"reason":"group_blocked","group_key":"gk-0000000000000003","actions":[]}]}`
	if string(body) != want {
		t.Fatalf("body\n got %s\nwant %s", body, want)
	}
	if !r.NoStore() || !r.CORS() {
		t.Fatal("releases must be no-store and CORS-readable")
	}
	for _, bad := range []string{"Dune", "FLUX", "GRP2", "BAD", "NZBgeek", "nzbgeek", "10.0.0.1", "S01E02", "4K", "900",
		"\"55\"", "verdict", "name", "info_url", "text", "slot", "episode", "1001"} {
		if strings.Contains(string(body), bad) {
			t.Fatalf("leak %q: %s", bad, body)
		}
	}
}

func TestReleasesEmpty(t *testing.T) {
	cases := []struct{ name, upstream, want string }{
		{"never searched", `{"releases":[],"total":0,"running_job_ids":[71],"rules_changed":false}`,
			`"building":true,"rules_changed":false,"all_count":0,"good_count":0,"empty_reason":"not_searched","releases":[]}`},
		{"searched", `{"releases":[],"total":0,"running_job_ids":[],"rules_changed":true,` +
			`"last_search":{"failed":false,"found":0,"dropped":2,"dropped_sources":["NZBgeek"]}}`,
			`"building":false,"rules_changed":true,"all_count":0,"good_count":0,"empty_reason":"nothing_found","releases":[]}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, body, err := BuildReleases("show:90228/season/1", relPart(t, c.upstream), allowAll, relIDs, relGroups)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(string(body), c.want) || strings.Contains(string(body), "NZBgeek") {
				t.Fatalf("body %s", body)
			}
		})
	}
}

func relOne(t *testing.T, fields string) map[string]any {
	t.Helper()
	up := `{"releases":[{"id":7,"protocol":"usenet","state":"judged","passed":true,"rank":1,"points":1,` + fields +
		`}],"total":1,"running_job_ids":[],"rules_changed":false}`
	_, body, err := BuildReleases("movie:1", relPart(t, up), allowAll, relIDs, relGroups)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Releases []map[string]any `json:"releases"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Releases) != 1 {
		return nil
	}
	return v.Releases[0]
}

func TestReleaseStatusAndReason(t *testing.T) {
	cases := []struct {
		fields, status, reason string
		good                   bool
	}{
		{`"state":"chosen","reasons":[{"code":"rank.first","effect":"rank"}]`, "chosen", "best", true},
		{`"state":"held","reasons":[{"code":"wait.hold","effect":"hold"},{"code":"rank.first","effect":"rank"}]`, "held", "waiting", true},
		{`"state":"seen","reasons":[]`, "available", "other", true},
		{`"state":"passed_over","reasons":[{"code":"better.not_better","effect":"warn"},{"code":"better.not_better","effect":"fail"}]`,
			"available", "not_better", true},
		{`"state":"turned_down","reasons":[{"code":"rank.first","effect":"rank"},{"code":"turned_down.reason","effect":"fail","text":"turned down: lang"}]`,
			"never", "never_pick", false},
		{`"state":"refused","passed":false,"reasons":[{"code":"hard.size","effect":"fail"},{"code":"hard.blocked_group","effect":"fail"}]`,
			"blocked", "wrong_size", false},
		{`"state":"refused","passed":false,"reasons":[{"code":"hard.blocked_group","effect":"warn"}]`, "refused", "other", false},
		{`"state":"refused","passed":false,"reasons":[{"code":"hard.gate","effect":"fail"}]`, "refused", "not_released_yet", false},
		{`"state":"refused","passed":false,"reasons":[{"code":"some.new_rule","effect":"fail"}]`, "refused", "other", false},
	}
	for _, c := range cases {
		got := relOne(t, c.fields)
		if got == nil || got["status"] != c.status || got["reason"] != c.reason || got["good"] != c.good {
			t.Errorf("%s: got %v, want %s %s %v", c.fields, got, c.status, c.reason, c.good)
		}
	}
	// A state outside the contract's table is left out, never guessed.
	if got := relOne(t, `"state":"mystery"`); got != nil {
		t.Errorf("unknown state listed: %v", got)
	}
}

func TestReleaseReasonTable(t *testing.T) {
	table := map[string]string{
		"rank.first": "best", "rank.lost": "ranked_lower", "better.not_better": "not_better",
		"better.lower_step": "not_better", "better.good_enough_already": "not_better", "wait.hold": "waiting",
		"wait.language_hold": "waiting", "step.not_allowed": "quality_not_allowed", "step.none": "quality_not_allowed",
		"hard.size": "wrong_size", "hard.size_mismatch": "wrong_size", "hard.language": "wrong_language",
		"hard.french_version": "wrong_language", "better.language": "wrong_language",
		"better.french_version": "wrong_language", "hard.seeders": "few_seeders", "hard.seeders_claimed": "few_seeders",
		"hard.gate": "not_released_yet", "hard.never": "rule_never", "hard.safety": "unsafe",
		"points.below_min": "low_score", "better.under_min": "low_score", "match.none": "no_match",
		"match.title": "no_match", "match.no_wanted_slot": "no_match", "match.needs_hand_pick": "no_match",
		"match.year_near": "no_match", "hard.blocked_group": "group_blocked", "hard.turned_down": "never_pick",
		"HARD.SIZE": "other",
	}
	for code, want := range table {
		got := relOne(t, `"state":"seen","reasons":[{"code":"`+code+`","effect":"fail"}]`)
		if got["reason"] != want {
			t.Errorf("%s: %v, want %s", code, got["reason"], want)
		}
	}
}

func TestReleaseTags(t *testing.T) {
	cases := []struct{ read, want string }{
		{`{"resolution":720,"source":"HDTV","codec":"H265","hdr":["hdr","hdr10","HDR10+","hlg"],"audio":"EAC3","channels":"7.1","proper":true}`,
			`["720p","HDTV","HEVC","HDR","HDR10+","HLG"]`},
		{`{"resolution":480,"source":"dvd","codec":"av1","audio":"ac3","channels":"2.0","proper":true}`,
			`["480p","DVD","AV1","DD","2.0","PROPER"]`},
		{`{"source":"remux","audio":"truehd","atmos":true}`, `["Remux","Atmos","TrueHD"]`},
		{`{"source":"webdl","audio":"ddp"}`, `["WEB-DL","DD+"]`},
		{`{"audio":"aac"}`, `["AAC"]`},
		{`{"audio":"FLAC","codec":"avc"}`, `["AVC","FLAC"]`},
		{`{"audio":"dts"}`, `["DTS"]`},
		{`{"audio":"dtshd"}`, `["DTS-HD MA"]`},
		{`{"resolution":1440,"source":"NZBgeek","codec":"xvid","hdr":"dv","audio":"opus","channels":"5.1 ","group":""}`, `[]`},
		{`{"resolution":"1080","proper":"true","atmos":1}`, `[]`},
	}
	for _, c := range cases {
		got := relOne(t, `"read":`+c.read)
		b, _ := json.Marshal(got["tags"])
		if string(b) != c.want {
			t.Errorf("%s: %s, want %s", c.read, b, c.want)
		}
		if _, has := got["group_key"]; has {
			t.Errorf("%s: group_key without a group", c.read)
		}
	}
}

func TestReleaseFields(t *testing.T) {
	cases := []struct {
		fields string
		check  func(map[string]any) bool
	}{
		{`"step":"1080p WEB","state":"seen"`, func(m map[string]any) bool { return m["quality"] == "other" }},
		{`"step":"averyveryverylongstepname_x","state":"seen"`, func(m map[string]any) bool { return m["quality"] == "other" }},
		{`"state":"seen"`, func(m map[string]any) bool { return m["quality"] == "other" }},
		{`"state":"seen","protocol":"ftp"`, func(m map[string]any) bool { return m["protocol"] == "other" }},
		{`"state":"seen","size":9007199254740993`, func(m map[string]any) bool { _, ok := m["size"]; return !ok }},
		{`"state":"seen","published_at":"2026-12-06T00:00:00Z"`, func(m map[string]any) bool { return m["age_days"] == 0.0 }},
		{`"state":"seen","published_at":"garbage"`, func(m map[string]any) bool { _, ok := m["age_days"]; return !ok }},
		{`"state":"seen","rank":0,"points":5`, func(m map[string]any) bool {
			_, r := m["rank"]
			_, p := m["points"]
			return !r && !p
		}},
		{`"state":"seen","rank":3,"points":-100001`, func(m map[string]any) bool { _, p := m["points"]; return m["rank"] == 3.0 && !p }},
		{`"state":"seen","needs_force":true`, func(m map[string]any) bool {
			b, _ := json.Marshal(m["actions"])
			return string(b) == `["never"]`
		}},
		{`"state":"held","read":{"group":"X"}`, func(m map[string]any) bool {
			b, _ := json.Marshal(m["actions"])
			return string(b) == `["pick","never","block"]`
		}},
		{`"state":"turned_down","read":{"group":"X"}`, func(m map[string]any) bool {
			b, _ := json.Marshal(m["actions"])
			return string(b) == `[]` && m["group_key"] != nil
		}},
	}
	for _, c := range cases {
		if got := relOne(t, c.fields); got == nil || !c.check(got) {
			t.Errorf("%s: %v", c.fields, got)
		}
	}
	// A release id that is not a positive integer is left out.
	if got := relOne(t, `"state":"seen","id":"7"`); got != nil {
		t.Errorf("string id listed: %v", got)
	}
}

func TestReleaseActionsFollowProbes(t *testing.T) {
	up := `{"releases":[{"id":7,"state":"judged","passed":true,"rank":1,"read":{"group":"X"}}],"total":1,"running_job_ids":[]}`
	cases := []struct {
		allow []string
		want  string
	}{
		{nil, `[]`},
		{[]string{"releases.pick"}, `["pick"]`},
		{[]string{"releases.never"}, `["never"]`},
		{[]string{"releases.block_group"}, `["block"]`},
	}
	for _, c := range cases {
		allowed := func(e string) bool {
			for _, a := range c.allow {
				if a == e {
					return true
				}
			}
			return false
		}
		r, _, err := BuildReleases("movie:1", relPart(t, up), allowed, relIDs, relGroups)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(r.Releases[0].Actions)
		if string(b) != c.want {
			t.Errorf("%v: %s, want %s", c.allow, b, c.want)
		}
	}
}

// The first 50 in upstream order; good_count over every fetched release; trimmed to 30 KiB.
func TestReleasesCapsAndOrder(t *testing.T) {
	var rs []string
	for i := 1; i <= 100; i++ {
		passed := i%2 == 0
		rs = append(rs, fmt.Sprintf(`{"id":%d,"state":"seen","passed":%v,"rank":%d,"points":1,"step":"s%d",`+
			`"read":{"resolution":1080,"source":"webdl","codec":"hevc","hdr":["dv"],"audio":"truehd","atmos":true,"group":"G%d"}}`,
			i, passed, i, i, i))
	}
	up := `{"releases":[` + strings.Join(rs, ",") + `],"total":340,"running_job_ids":[]}`
	r, body, err := BuildReleases("movie:1", relPart(t, up), allowAll, relIDs, relGroups)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Releases) != 50 || r.GoodCount != 50 || r.AllCount != 340 || r.Releases[0].ID != relIDs(1, "") ||
		r.Releases[49].ID != relIDs(50, "") || len(body) > ReleasesBytes {
		t.Fatalf("%d releases, good %d, all %d, %d bytes", len(r.Releases), r.GoodCount, r.AllCount, len(body))
	}
	r, body, err = buildReleases("movie:1", relPart(t, up), allowAll, relIDs, relGroups, 4096)
	if err != nil || len(body) > 4096 || len(r.Releases) == 0 || len(r.Releases) >= 50 ||
		r.Releases[len(r.Releases)-1].ID != relIDs(int64(len(r.Releases)), "") {
		t.Fatalf("trim: %v, %d bytes, %d releases", err, len(body), len(r.Releases))
	}
}

func TestReleasesUnusable(t *testing.T) {
	for _, up := range []string{`[]`, `{"total":1}`, `{"releases":{}}`} {
		raw, _ := Decode([]byte(up))
		if v := ReleasesSpec("movie:1", 1, "").Parse(raw); v != nil {
			t.Errorf("%s parsed as %v", up, v)
		}
	}
}

func TestReleasesSpecPaths(t *testing.T) {
	cases := []struct{ query, path string }{
		{"", "/api/v1/titles/55/releases?limit=100"},
		{"season=0", "/api/v1/titles/55/releases?season=0&limit=100"},
		{"slot_id=900", "/api/v1/titles/55/releases?slot_id=900&limit=100"},
	}
	for _, c := range cases {
		s := ReleasesSpec("movie:438631", 55, c.query)
		if s.Path != c.path || s.Name != "releases movie:438631" {
			t.Errorf("%q: %+v", c.query, s)
		}
	}
}

func TestGroupKeys(t *testing.T) {
	k := NewGroupKeys([]byte("0123456789abcdef0123456789abcdef"))
	a, b, c := k("FLUX"), k("flux"), k("GRP")
	if a != b || a == c || len(a) != 19 || !strings.HasPrefix(a, "gk-") || strings.Contains(a, "lux") {
		t.Fatalf("%s %s %s", a, b, c)
	}
	if NewGroupKeys([]byte("another key another key another k"))("FLUX") == a {
		t.Fatal("keys do not change with the key")
	}
}
