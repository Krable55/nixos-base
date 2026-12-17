package views

import (
	"encoding/json"
	"strings"
	"testing"
)

// dlRaw decodes a JSON object as the views decode upstream bodies (json.Number for numbers).
func dlRaw(t testing.TB, body string) map[string]any {
	t.Helper()
	v, err := Decode([]byte(body))
	if err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return v.(map[string]any)
}

func TestDownloadWhole(t *testing.T) {
	cases := []struct {
		v      any
		n      int64
		ok     bool
		lo, hi int64
	}{
		{json.Number("5"), 5, true, 1, 9},
		{json.Number("1"), 1, true, 1, 9},
		{json.Number("9"), 9, true, 1, 9},
		{json.Number("0"), 0, false, 1, 9},
		{json.Number("10"), 0, false, 1, 9},
		{json.Number("-0"), 0, true, 0, 9},
		{json.Number("5.0"), 0, false, 1, 9},
		{json.Number("5e0"), 0, false, 1, 9},
		{json.Number("99999999999999999999999"), 0, false, 1, 1 << 53},
		{json.Number("9007199254740992"), 1 << 53, true, 1, 1 << 53},
		{json.Number("9007199254740993"), 0, false, 1, 1 << 53},
		{true, 0, false, 0, 9},
		{"5", 0, false, 1, 9},
		{nil, 0, false, 1, 9},
		{5.0, 0, false, 1, 9},
	}
	for _, c := range cases {
		n, ok := downloadWhole(c.v, c.lo, c.hi)
		if n != c.n || ok != c.ok {
			t.Errorf("downloadWhole(%#v, %d, %d) = %d, %v; want %d, %v", c.v, c.lo, c.hi, n, ok, c.n, c.ok)
		}
	}
}

func TestDownloadStampIsUTC(t *testing.T) {
	for in, want := range map[string]string{
		"2026-12-03T21:30:00+01:30":       "2026-12-03T20:00:00Z",
		"2026-12-03T20:00:00.5Z":          "2026-12-03T20:00:00Z",
		"2026-12-03T20:00:00.123456789Z":  "2026-12-03T20:00:00Z",
		"2026-12-03T18:00:00-02:00":       "2026-12-03T20:00:00Z",
		"1970-01-01T00:30:00+01:00":       "1969-12-31T23:30:00Z",
		"2026-02-31T00:00:00Z":            "2026-03-03T00:00:00Z", // timegm normalizes
		"2026-12-31T23:59:60Z":            "2027-01-01T00:00:00Z",
		"2100-12-31T23:00:00-99:99":       "2101-01-05T03:39:00Z", // the zone is not checked
		"٢٠٢٦-١٢-٠٣T٢٠:٠٠:٠٠Z":            "2026-12-03T20:00:00Z", // Python's \d is any Nd digit
		"2026-12-03T20:00:00.１２Z":         "2026-12-03T20:00:00Z",
		"2026-12-03T20:00:00+０１:００":       "2026-12-03T19:00:00Z",
		"yesterday":                       "",
		"2026-13-03T20:00:00Z":            "",
		"2026-00-03T20:00:00Z":            "",
		"2026-12-00T20:00:00Z":            "",
		"2026-12-32T20:00:00Z":            "",
		"2026-12-03T24:00:00Z":            "",
		"2026-12-03T20:60:00Z":            "",
		"2026-12-03T20:00:61Z":            "",
		"1969-12-31T23:59:59Z":            "",
		"2101-01-01T00:00:00Z":            "",
		"2026-12-03T20:00:00":             "",
		"2026-12-03T20:00:00.Z":           "",
		"2026-12-03T20:00:00.1234567890Z": "",
		"2026-12-03T20:00:00z":            "",
		"2026-12-03 20:00:00Z":            "",
		"2026-12-03T20:00:00Z\n":          "",
		" 2026-12-03T20:00:00Z":           "",
		"2026-12-03T20:00:00+0100":        "",
	} {
		if got := downloadStamp(in); got != want {
			t.Errorf("downloadStamp(%q) = %q; want %q", in, got, want)
		}
	}
	for _, v := range []any{nil, json.Number("1"), true, []any{}} {
		if got := downloadStamp(v); got != "" {
			t.Errorf("downloadStamp(%#v) = %q", v, got)
		}
	}
}

func TestDownloadStageMatchesTheWeb(t *testing.T) {
	for body, want := range map[string]string{
		`{"phase":"downloading","progress":1.0}`:                    "importing",
		`{"phase":"downloading","progress":1}`:                      "importing",
		`{"phase":"downloading","progress":0.99}`:                   "downloading",
		`{"phase":"downloading","progress":true}`:                   "downloading",
		`{"phase":"downloading","progress":"1"}`:                    "downloading",
		`{"phase":"downloading","progress":1e400}`:                  "importing",
		`{"phase":"downloading","progress":0.99999999999999999999}`: "importing",
		`{"phase":"downloading","client_hint":"moving"}`:            "checking",
		`{"phase":"done","client_hint":"checking"}`:                 "checking",
		`{"phase":"waiting"}`:                                       "queued",
		`{"phase":"paused"}`:                                        "paused",
		`{"phase":"stalled"}`:                                       "stalled",
		`{"phase":"waiting_to_import"}`:                             "importing",
		`{"phase":"importing"}`:                                     "importing",
		`{"phase":"needs_a_decision"}`:                              "decide",
		`{"phase":"failed"}`:                                        "failed",
		`{"phase":"vanished"}`:                                      "failed",
		`{"phase":"vanished","replaced":true}`:                      "done",
		`{"phase":"failed","replaced":1}`:                           "failed",
		`{"phase":"import_refused","replaced":true}`:                "failed",
		`{"phase":"done","state":"seeding"}`:                        "seeding",
		`{"phase":"done","state":"finished"}`:                       "done",
		`{"phase":"unknown","state":"seeding"}`:                     "done",
		`{"phase":["downloading"]}`:                                 "done",
		`{}`:                                                        "done",
	} {
		if got := downloadStage(dlRaw(t, body)); got != want {
			t.Errorf("downloadStage(%s) = %q; want %q", body, got, want)
		}
	}
}

func TestDownloadWordMatchesTheWeb(t *testing.T) {
	cases := []struct{ body, stage, want string }{
		{`{"phase":"done","seeding":true}`, "done", "Done · seeding"},
		{`{"phase":"done","seeding":1}`, "done", "Done"},
		{`{"phase":"done","pack":{"taken":2,"total":8}}`, "done", "Waiting for next episodes"},
		{`{"phase":"done","pack":{"taken":2,"total":8}}`, "seeding", "Waiting for next episodes"},
		{`{"phase":"done","pack":{"taken":8,"total":8}}`, "seeding", "Seeding"},
		{`{"phase":"done","pack":{"taken":2,"total":100001}}`, "done", "Done"},
		{`{"phase":"done","pack":{"taken":-1,"total":8}}`, "done", "Done"},
		{`{"phase":"done","pack":{"taken":2.0,"total":8}}`, "done", "Done"},
		{`{"phase":"done","pack":[2,8]}`, "done", "Done"},
		{`{"phase":"downloading","pack":{"taken":2,"total":8}}`, "downloading", "Downloading"},
		{`{"phase":"failed","replaced":true}`, "done", "Failed"},
		{`{"phase":"vanished"}`, "failed", "Failed"},
		{`{"phase":"import_refused"}`, "failed", "Failed"},
		{`{"client_hint":"moving"}`, "checking", "Moving"},
		{`{"client_hint":"checking"}`, "checking", "Checking"},
		{`{}`, "queued", "Queued"},
		{`{}`, "paused", "Paused"},
		{`{}`, "stalled", "Stalled"},
		{`{}`, "importing", "Importing"},
		{`{}`, "decide", "Review"},
		{`{}`, "seeding", "Seeding"},
		{`{}`, "done", "Done"},
	}
	for _, c := range cases {
		if got := downloadWord(dlRaw(t, c.body), c.stage); got != c.want {
			t.Errorf("downloadWord(%s, %s) = %q; want %q", c.body, c.stage, got, c.want)
		}
	}
}

func TestDownloadNoteOnlyPassesHolyArrsSentences(t *testing.T) {
	for text, passes := range map[string]bool{
		"In the library.": true,
		"62% done.":       true,
		"0% done.":        true,
		"100% done.":      true,
		"101% done.":      false,
		"05% done.":       false,
		"٦٢% done.":       false, // the percent pattern is ASCII
		"2 of 3 episodes in the library; S01E03 looks for another copy.":                         true,
		"1 of 3 episodes in the library; S01E02, S01E03 need a decision.":                        true,
		"1 of 3 episodes in the library; S01E02 needs a decision; S01E03 look for another copy.": true,
		"١ of ٣ episodes in the library.":                                                        true,
		"12345 of 3 episodes in the library.":                                                    false,
		"1 of 3 episodes in the library":                                                         false,
		"1 of 3 episodes in the library.\n":                                                      false,
		"No peers since 14:02.":                                                                  false,
		"In the library. See http://x":                                                           false,
		"Torrent error at /data/x.":                                                              false,
		"Cleaned up by SENTINEL.":                                                                false,
		"Sent to the Downloader; waiting for it to start.":                                       true,
		"Waiting for the files to arrive; HolyArrs will check again automatically.":              true,
	} {
		got := downloadNote(map[string]any{"phase": "done", "text": text})
		if (got == text) != passes || (!passes && got != "") {
			t.Errorf("downloadNote(%q) = %q; passes %v", text, got, passes)
		}
	}
	long := "1 of 3 episodes in the library; " + strings.Repeat("S01E01, ", 9) + "S01E01 need a decision."
	if downloadNote(map[string]any{"text": long}) != long {
		t.Errorf("a ten-label line under the cap is refused (%d)", len(long))
	}
	eleven := "1 of 3 episodes in the library; " + strings.Repeat("S01E01, ", 10) + "S01E01 need a decision."
	if downloadNote(map[string]any{"text": eleven}) != "" {
		t.Error("an eleven-label line passes")
	}
	over := strings.Repeat("S01E0001, ", 9)
	line := "1 of 3 episodes in the library; " + over + "S01E0001 need a decision; " + over + "S01E0001 look for another copy."
	if len([]rune(line)) <= 200 || downloadNote(map[string]any{"text": line}) != "" {
		t.Errorf("a line over 200 characters passes (%d)", len([]rune(line)))
	}
	for body, want := range map[string]string{
		`{"client_hint":"idle_seed","phase":"stalled","text":"In the library."}`: "Nobody is asking for it right now",
		`{"client_hint":"moving","text":"In the library."}`:                      "To a new folder",
		`{"client_hint":"checking","phase":"stalled"}`:                           "No data coming in; still trying",
		`{"client_hint":["moving"],"phase":"stalled"}`:                           "No data coming in; still trying",
		`{"phase":"stalled","text":"In the library."}`:                           "No data coming in; still trying",
		`{"text":["In the library."]}`:                                           "",
		`{}`:                                                                     "",
	} {
		if got := downloadNote(dlRaw(t, body)); got != want {
			t.Errorf("downloadNote(%s) = %q; want %q", body, got, want)
		}
	}
}

func TestDownloadProgressIsAWholePercent(t *testing.T) {
	for body, want := range map[string]int{
		`{"progress":0.62}`:                           62,
		`{"progress":0.29}`:                           28, // int(0.29 * 100) = int(28.999999999999996)
		`{"progress":1}`:                              100,
		`{"progress":5}`:                              100,
		`{"progress":-3.5}`:                           0,
		`{"progress":0}`:                              0,
		`{"progress":-0.0}`:                           0,
		`{"progress":1e400}`:                          100,
		`{"progress":-1e400}`:                         0,
		`{"progress":123456789012345678901234567890}`: 100,
		`{"progress":true}`:                           0,
		`{"progress":"0.5"}`:                          0,
		`{"progress":null}`:                           0,
		`{}`:                                          0,
	} {
		if got := downloadProgress(dlRaw(t, body)); got != want {
			t.Errorf("downloadProgress(%s) = %d; want %d", body, got, want)
		}
	}
}
