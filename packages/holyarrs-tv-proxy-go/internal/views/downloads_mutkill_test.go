package views

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// Boundary tests added after the mutation run (they kill P30, P38, P39, P48, P52, B08 and B25 of
// .swarm/evidence/T3e/mutation-matrix.txt). Python results for each were checked with downloads.py.

// dlShowLine is a show line with ten decision labels and six look-again labels.
func dlShowLine(have, total, ep string) string {
	labels := func(n int) string { return strings.TrimSuffix(strings.Repeat("S01E"+ep+", ", n), ", ") }
	return have + " of " + total + " episodes in the library; " + labels(10) + " need a decision; " + labels(6) +
		" look for another copy."
}

func TestDownloadNoteCapIsExactlyTwoHundredCharacters(t *testing.T) {
	at := dlShowLine("1234", "3", "01")
	over := dlShowLine("1234", "34", "01")
	if utf8.RuneCountInString(at) != 200 || utf8.RuneCountInString(over) != 201 {
		t.Fatalf("lengths %d %d", utf8.RuneCountInString(at), utf8.RuneCountInString(over))
	}
	if downloadNote(map[string]any{"text": at}) != at {
		t.Error("a 200-character line is refused")
	}
	if downloadNote(map[string]any{"text": over}) != "" {
		t.Error("a 201-character line passes")
	}
	// The cap counts characters, not bytes: 200 characters with Arabic-Indic digits are over 200 bytes.
	wide := dlShowLine("١٢٣٤", "٣", "٠١")
	if utf8.RuneCountInString(wide) != 200 || len(wide) <= 200 || downloadNote(map[string]any{"text": wide}) != wide {
		t.Errorf("a 200-character line of %d bytes is refused", len(wide))
	}
	if got := downloadNote(map[string]any{"text": "1 of 1234 episodes in the library."}); got == "" {
		t.Error("a four-digit episode total is refused")
	}
}

func TestDownloadPartialPackTotalBound(t *testing.T) {
	if got := downloadWord(dlRaw(t, `{"phase":"done","pack":{"taken":99999,"total":100000}}`), "done"); got != "Waiting for next episodes" {
		t.Errorf("total 100000: %q", got)
	}
}

// More than twelve finished rows with no time keep their upstream order (Python's sort is stable).
func TestBuildDownloadsFinishedTiesKeepUpstreamOrder(t *testing.T) {
	ids := NewDownloadIDs([]byte(dlKey))
	var rows []string
	for n := 1; n <= 40; n++ {
		stamp := ""
		if n%5 == 0 {
			stamp = `,"finished_at":"2026-12-01T10:00:00Z"`
		}
		rows = append(rows, fmt.Sprintf(`{"id":%d,"kind":"movie","phase":"done","title":"Done %d"%s}`, n, n, stamp))
	}
	view := parseDownloadView(ids, dlRaw(t, `{"downloads":[`+strings.Join(rows, ",")+`]}`))
	r, _, _ := BuildDownloads("all", map[string]Part{downloadsViewName: {Fetched: dlNow, Value: view}})
	var got []string
	for _, it := range r.Groups[3].Items {
		got = append(got, it.Title)
	}
	want := "Done 5,Done 10,Done 15,Done 20,Done 25,Done 30,Done 35,Done 40,Done 1,Done 2"
	if strings.Join(got, ",") != want {
		t.Errorf("finished = %v", got)
	}
}

func TestBuildDownloadsWrongTypeClientsPart(t *testing.T) {
	parts := dlParts(t, "mixed")
	parts[downloadsClientsName] = Part{Fetched: dlNow, Value: &DownloadPosters{}}
	r, _, err := BuildDownloads("all", parts)
	if err != nil || r.Source != "partial" || r.FreeBytes != 0 {
		t.Errorf("wrong-type clients: %v %+v", err, r)
	}
}
