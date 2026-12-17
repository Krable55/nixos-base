package views

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/contract"
)

// dlLong is Python's Size case: 99 rows with titles far past the 200-unit cut, in all four groups.
func dlLong(t testing.TB) map[string]Part {
	ids := NewDownloadIDs([]byte(dlKey))
	phases := []string{"downloading", "waiting", "failed", "done"}
	var rows []string
	for n := 1; n < 100; n++ {
		rows = append(rows, fmt.Sprintf(`{"id":%d,"kind":"movie","phase":%q,"title":"Long title %d %s","title_id":%d,`+
			`"progress":0.91,"speed":5100000,"eta":110,"size":5500000000,"version":"2160p","year":2017,"text":"91%% done."}`,
			n, phases[n%4], n, strings.Repeat("語", 250), 5000+n))
	}
	parts := dlParts(t, "mixed")
	parts[downloadsViewName] = Part{Fetched: dlNow, Value: parseDownloadView(ids, dlRaw(t, `{"downloads":[`+strings.Join(rows, ",")+`]}`))}
	return parts
}

func dlItems(r *DownloadsResponse) []int {
	var out []int
	for _, g := range r.Groups {
		out = append(out, len(g.Items))
	}
	return out
}

func TestBuildDownloadsFitsTheTVReadCap(t *testing.T) {
	r, body, err := BuildDownloads("all", dlLong(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(body) > DownloadsBytes || r.Source != "partial" {
		t.Errorf("%d bytes, source %s", len(body), r.Source)
	}
	if !reflect.DeepEqual(dlCounts(r), []int{24, 25, 25, 25}) {
		t.Errorf("counts = %v (counts stay)", dlCounts(r))
	}
	items := dlItems(r)
	if items[0] != 20 || items[3] != 0 {
		t.Errorf("items = %v; want trimmed from the end, finished first", items)
	}
	if n, _ := contract.Size(r); n != len(body) {
		t.Errorf("body is not the encoding of the answer: %d vs %d", len(body), n)
	}
	for _, g := range r.Groups {
		for _, it := range g.Items {
			if len([]rune(it.Title)) > 200 {
				t.Errorf("title of %d characters", len([]rune(it.Title)))
			}
		}
	}
}

func TestDownloadsFitBoundary(t *testing.T) {
	full, fullBody, err := buildDownloads("all", dlLong(t), 1<<30)
	if err != nil || full.Source != "live" {
		t.Fatalf("%v %s", err, full.Source)
	}
	at, atBody, _ := buildDownloads("all", dlLong(t), len(fullBody))
	if at.Source != "live" || string(atBody) != string(fullBody) {
		t.Errorf("an answer exactly at the limit was trimmed: %s", at.Source)
	}
	under, underBody, _ := buildDownloads("all", dlLong(t), len(fullBody)-1)
	want := dlItems(full)
	want[3]--
	if under.Source != "partial" || !reflect.DeepEqual(dlItems(under), want) || len(underBody) > len(fullBody)-1 {
		t.Errorf("one byte under: %s %v (want %v)", under.Source, dlItems(under), want)
	}
	if !reflect.DeepEqual(dlCounts(under), dlCounts(full)) {
		t.Errorf("counts changed: %v", dlCounts(under))
	}
	// Removing the last finished item frees just enough: the one before it stays.
	last := full.Groups[3].Items[len(full.Groups[3].Items)-1]
	if got := under.Groups[3].Items[len(under.Groups[3].Items)-1]; got.ID == last.ID {
		t.Error("the last finished item stayed")
	}
	// Nothing left to drop: every group empty, counts kept, the answer returned as it is.
	none, noneBody, err := buildDownloads("all", dlLong(t), 10)
	if err != nil || !reflect.DeepEqual(dlItems(none), []int{0, 0, 0, 0}) || none.Source != "partial" || len(noneBody) <= 10 {
		t.Errorf("limit 10: %v %v %s", err, dlItems(none), none.Source)
	}
	// A stale answer stays stale when trimmed.
	parts := dlLong(t)
	p := parts[downloadsViewName]
	p.Stale = true
	parts[downloadsViewName] = p
	if r, _, _ := buildDownloads("all", parts, len(fullBody)-1); r.Source != "stale" {
		t.Errorf("trimmed stale answer: %s", r.Source)
	}
	// A partial answer that fits is not changed; one that is trimmed stays partial.
	small, _, _ := buildDownloads("all", dlParts(t, "mixed", downloadsClientsName), DownloadsBytes)
	if small.Source != "partial" || !reflect.DeepEqual(dlItems(small), []int{4, 2, 3, 3}) {
		t.Errorf("small partial: %s %v", small.Source, dlItems(small))
	}
}

// Python checks the size while the source still reads "live" and writes "partial" after: a trimmed
// answer may end up to three bytes over the limit. Kept for parity (see report, gaps).
func TestDownloadsFitSourceFlipParity(t *testing.T) {
	full, fullBody, _ := buildDownloads("all", dlLong(t), 1<<30)
	g := &full.Groups[3]
	g.Items = g.Items[:len(g.Items)-1]
	popped, _ := contract.Size(full) // one item fewer, source still live
	_ = fullBody
	r, body, _ := buildDownloads("all", dlLong(t), popped+1)
	if r.Source != "partial" || len(body) != popped+3 || !reflect.DeepEqual(dlItems(r), dlItems(full)) {
		t.Errorf("source %s, %d bytes (limit %d), items %v", r.Source, len(body), popped+1, dlItems(r))
	}
}
