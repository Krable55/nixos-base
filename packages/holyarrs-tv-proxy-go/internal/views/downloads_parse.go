package views

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Primitives of downloads.py. Python's regular expressions read \d as any Unicode decimal digit
// (Nd) of its own Unicode version (14.0 for Python 3.11), and int() reads those digits: the times
// and the show line accept them too, from the same table, so both sides take the same text.

// downloadDigitRanges are the characters Python 3.11's re reads as \d: complete runs of ten, each
// from 0 to 9.
var downloadDigitRanges = [][2]rune{
	{0x30, 0x39}, {0x660, 0x669}, {0x6F0, 0x6F9}, {0x7C0, 0x7C9}, {0x966, 0x96F}, {0x9E6, 0x9EF},
	{0xA66, 0xA6F}, {0xAE6, 0xAEF}, {0xB66, 0xB6F}, {0xBE6, 0xBEF}, {0xC66, 0xC6F}, {0xCE6, 0xCEF},
	{0xD66, 0xD6F}, {0xDE6, 0xDEF}, {0xE50, 0xE59}, {0xED0, 0xED9}, {0xF20, 0xF29}, {0x1040, 0x1049},
	{0x1090, 0x1099}, {0x17E0, 0x17E9}, {0x1810, 0x1819}, {0x1946, 0x194F}, {0x19D0, 0x19D9},
	{0x1A80, 0x1A89}, {0x1A90, 0x1A99}, {0x1B50, 0x1B59}, {0x1BB0, 0x1BB9}, {0x1C40, 0x1C49},
	{0x1C50, 0x1C59}, {0xA620, 0xA629}, {0xA8D0, 0xA8D9}, {0xA900, 0xA909}, {0xA9D0, 0xA9D9},
	{0xA9F0, 0xA9F9}, {0xAA50, 0xAA59}, {0xABF0, 0xABF9}, {0xFF10, 0xFF19}, {0x104A0, 0x104A9},
	{0x10D30, 0x10D39}, {0x11066, 0x1106F}, {0x110F0, 0x110F9}, {0x11136, 0x1113F}, {0x111D0, 0x111D9},
	{0x112F0, 0x112F9}, {0x11450, 0x11459}, {0x114D0, 0x114D9}, {0x11650, 0x11659}, {0x116C0, 0x116C9},
	{0x11730, 0x11739}, {0x118E0, 0x118E9}, {0x11950, 0x11959}, {0x11C50, 0x11C59}, {0x11D50, 0x11D59},
	{0x11DA0, 0x11DA9}, {0x16A60, 0x16A69}, {0x16AC0, 0x16AC9}, {0x16B50, 0x16B59}, {0x1D7CE, 0x1D7FF},
	{0x1E140, 0x1E149}, {0x1E2F0, 0x1E2F9}, {0x1E950, 0x1E959}, {0x1FBF0, 0x1FBF9},
}

// downloadDigit is a character class of downloadDigitRanges, for the patterns below.
var downloadDigit = func() string {
	var b strings.Builder
	b.WriteByte('[')
	for _, r := range downloadDigitRanges {
		b.WriteString(`\x{` + strconv.FormatInt(int64(r[0]), 16) + `}-\x{` + strconv.FormatInt(int64(r[1]), 16) + `}`)
	}
	b.WriteByte(']')
	return b.String()
}()

// downloadDigitValue is Python's int() of one \d character.
func downloadDigitValue(r rune) int {
	for _, run := range downloadDigitRanges {
		if r >= run[0] && r <= run[1] {
			return int(r-run[0]) % 10
		}
	}
	return -1
}

// downloadNumber is Python's int() of a run of \d characters.
func downloadNumber(s string) int {
	n := 0
	for _, r := range s {
		n = n*10 + downloadDigitValue(r)
	}
	return n
}

// downloadWhole is downloads.whole: the integer in v if it is one (never a bool or a float) within
// [low, high].
func downloadWhole(v any, low, high int64) (int64, bool) {
	n, ok := asInt(v)
	if !ok || n < low || n > high {
		return 0, false
	}
	return n, true
}

var downloadStampSyntax = regexp.MustCompile(strings.ReplaceAll(
	`^(D{4})-(D{2})-(D{2})T(D{2}):(D{2}):(D{2})(?:\.D{1,9})?(Z|[+-]D{2}:D{2})\z`, "D", downloadDigit))

// downloadStamp is downloads.stamp: an RFC 3339 time as UTC "YYYY-MM-DDTHH:MM:SSZ", or "". The
// date is checked only loosely and then normalized as calendar.timegm does (February 31 is March
// 3); the zone offset is not checked.
func downloadStamp(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	m := downloadStampSyntax.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	var f [6]int
	for i := range f {
		f[i] = downloadNumber(m[i+1])
	}
	year, month, day, hour, minute, second := f[0], f[1], f[2], f[3], f[4], f[5]
	if !(1970 <= year && year <= 2100 && 1 <= month && month <= 12 && 1 <= day && day <= 31 && hour < 24 &&
		minute < 60 && second < 61) {
		return ""
	}
	offset := 0
	if zone := []rune(m[7]); zone[0] != 'Z' {
		offset = downloadNumber(string(zone[1:3]))*3600 + downloadNumber(string(zone[4:]))*60
		if zone[0] == '-' {
			offset = -offset
		}
	}
	at := time.Date(year, time.Month(month), day, hour, minute, second, 0, time.UTC)
	return at.Add(-time.Duration(offset) * time.Second).Format("2006-01-02T15:04:05Z")
}

// downloadFloat is the number in v as Python reads an int or float (not a bool): ok is false for
// anything else. An integer too large for a float, or a float past its range, is an infinity of
// its sign, which compares as Python's int or float would here.
func downloadFloat(v any) (float64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil && !math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// downloadStage is stageOf() of the web's status-tabs.ts, as downloads.stage_of.
func downloadStage(raw map[string]any) string {
	if hint := raw["client_hint"]; hint == "checking" || hint == "moving" {
		return "checking"
	}
	phase, _ := raw["phase"].(string)
	switch phase {
	case "waiting":
		return "queued"
	case "paused", "stalled":
		return phase
	case "downloading":
		if p, ok := downloadFloat(raw["progress"]); ok && p >= 1 {
			return "importing"
		}
		return "downloading"
	case "waiting_to_import", "importing":
		return "importing"
	case "needs_a_decision":
		return "decide"
	case "failed", "vanished":
		if raw["replaced"] == true {
			return "done"
		}
		return "failed"
	case "import_refused":
		return "failed"
	}
	if phase == "done" && raw["state"] == "seeding" {
		return "seeding"
	}
	return "done"
}

// downloadPartialPack: a season pack of which fewer episodes are taken than it holds.
func downloadPartialPack(raw map[string]any) bool {
	pack, ok := raw["pack"].(map[string]any)
	if !ok {
		return false
	}
	taken, ok1 := downloadWhole(pack["taken"], 0, 100000)
	total, ok2 := downloadWhole(pack["total"], 0, 100000)
	return ok1 && ok2 && taken < total
}

// downloadWords is statusWord()'s word for a stage (en).
var downloadWords = map[string]string{"checking": "Checking", "queued": "Queued", "paused": "Paused",
	"downloading": "Downloading", "stalled": "Stalled", "importing": "Importing", "seeding": "Seeding",
	"decide": "Review", "failed": "Failed"}

// downloadWord is statusWord() of status-tabs.ts, as downloads.status_word.
func downloadWord(raw map[string]any, stage string) string {
	if phase := raw["phase"]; phase == "failed" || phase == "vanished" {
		return "Failed"
	}
	if (stage == "done" || stage == "seeding") && downloadPartialPack(raw) {
		return "Waiting for next episodes"
	}
	if stage == "checking" {
		if raw["client_hint"] == "moving" {
			return "Moving"
		}
		return "Checking"
	}
	if word, ok := downloadWords[stage]; ok {
		return word
	}
	if raw["seeding"] == true {
		return "Done · seeding"
	}
	return "Done"
}

// downloadHints are statusHint()'s quiet sentences; downloadStalledHint is the stalled one.
var downloadHints = map[string]string{"idle_seed": "Nobody is asking for it right now", "moving": "To a new folder"}

const downloadStalledHint = "No data coming in; still trying"

// downloadSentences are HolyArrs' own fixed row sentences (routes_downloads.go, DownloadViewOf).
// Only these, the show line and the percent line pass: any other text may come from a Downloader.
var downloadSentences = map[string]bool{
	"Sent to the Downloader; waiting for it to start.":                              true,
	"The Downloader has it and will start it when there is room.":                   true,
	"Someone paused it in the Downloader. HolyArrs waits.":                          true,
	"Done; HolyArrs puts it in the library.":                                        true,
	"The Downloader is done; HolyArrs will import it next.":                         true,
	"HolyArrs is putting the files in the library.":                                 true,
	"The import could not finish on its own; see Needs a decision.":                 true,
	"The files were not what the name said; HolyArrs looks for another copy.":       true,
	"The files were not what the name said; the copy already in the library stays.": true,
	"In the library.": true,
	"Another app took the files before HolyArrs could import them.":             true,
	"Waiting for the files to arrive; HolyArrs will check again automatically.": true,
}

const downloadLabels = `SD{2}ED{2,4}(?:, SD{2}ED{2,4}){0,9}`

var (
	downloadShowLine = regexp.MustCompile(strings.ReplaceAll(`^D{1,4} of D{1,4} episodes in the library(?:; `+
		downloadLabels+` needs? a decision)?(?:; `+downloadLabels+` looks? for another copy)?\.\z`, "D", downloadDigit))
	downloadPercentLine = regexp.MustCompile(`^(?:100|[1-9]?[0-9])% done\.\z`)
)

// downloadNoteCap is the longest row sentence passed on, in characters.
const downloadNoteCap = 200

// downloadNote is downloads.note_of: statusHint() if it has one, else HolyArrs' own sentence for the
// row, else "".
func downloadNote(raw map[string]any) string {
	if hint, ok := raw["client_hint"].(string); ok && downloadHints[hint] != "" {
		return downloadHints[hint]
	}
	if raw["phase"] == "stalled" {
		return downloadStalledHint
	}
	text, ok := raw["text"].(string)
	if !ok || utf8.RuneCountInString(text) > downloadNoteCap {
		return ""
	}
	if downloadSentences[text] || downloadShowLine.MatchString(text) || downloadPercentLine.MatchString(text) {
		return text
	}
	return ""
}

// downloadProgress is downloads.progress_of: the progress as a whole percent, 0 to 100, truncated.
func downloadProgress(raw map[string]any) int {
	p, ok := downloadFloat(raw["progress"])
	if !ok {
		return 0
	}
	return int(math.Min(math.Max(p, 0), 1) * 100)
}
