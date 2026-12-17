package source

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/hls"
)

// The corpus is produced by .swarm/evidence/T5c1/oracle.py (python3 -I -B) from the unchanged
// protected media.py and hls.py: media.sources, media.stream, media.offer_hls and the real
// media.HlsRelay.route driven with hostile, seeded inputs.
type offerWant struct {
	Width  int               `json:"width"`
	Height int               `json:"height"`
	Audio  bool              `json:"audio"`
	Paths  map[string]string `json:"paths"`
	Token  string            `json:"token"`
	Master string            `json:"master"`
}

type corpus struct {
	Sources []struct {
		Body    string            `json:"body"`
		Sources []json.RawMessage `json:"sources"`
		V1      []json.RawMessage `json:"v1"`
	} `json:"sources"`
	HLS []struct {
		Path   string              `json:"path"`
		Master string              `json:"master"`
		Offer  *offerWant          `json:"offer"`
		Loads  map[string]*string  `json:"loads"`
		Ops    [][]json.RawMessage `json:"ops"`
		_      map[string]json.RawMessage
	} `json:"hls"`
}

func loadCorpus(t testing.TB) corpus {
	t.Helper()
	f, err := os.Open("testdata/corpus.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	var c corpus
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func unb64(t testing.TB, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func decode(t testing.TB, raw json.RawMessage, into any) {
	t.Helper()
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}

// depthOf is the nesting depth of a JSON text, strings aside; it is how the Go side is
// deliberately stricter than Python (MaxDepth), so such documents are not compared to Python.
func depthOf(b []byte) int {
	depth, most, inString := 0, 0, false
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case inString:
			if c == '\\' {
				i++
			} else if c == '"' {
				inString = false
			}
		case c == '"':
			inString = true
		case c == '[' || c == '{':
			depth++
			most = max(most, depth)
		case c == ']' || c == '}':
			depth--
		}
	}
	return most
}

// hostTooLong is true for an https URL whose authority names more than 253 bytes.
func hostTooLong(u string) bool {
	rest := strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "HTTPS://")
	if rest == u {
		return false
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	return len(strings.TrimSuffix(rest, ":443")) > 253
}

func TestMatchesProtectedPythonSources(t *testing.T) {
	c := loadCorpus(t)
	if len(c.Sources) < 5000 {
		t.Fatalf("corpus has %d source cases", len(c.Sources))
	}
	var ok, bad, stricter, longHosts int
	for n, tc := range c.Sources {
		in := unb64(t, tc.Body)
		var kind string
		decode(t, tc.Sources[0], &kind)
		p, err := ParsePreview(in)
		v1, v1err := ParseV1(in)
		if kind == "err" {
			var want int
			decode(t, tc.Sources[1], &want)
			if err == nil || status(t, err) != want {
				t.Fatalf("case %d %q: want status %d, got %v", n, in, want, err)
			}
			bad++
		} else {
			if depthOf(in) > MaxDepth {
				if err == nil || status(t, err) != 503 {
					t.Fatalf("case %d: nesting past MaxDepth must be 503, got %v", n, err)
				}
				stricter++
				continue
			}
			if err != nil {
				t.Fatalf("case %d %q: python accepts, go refuses: %v", n, in, err)
			}
			var url, master *string
			var expires float64
			var audio, narrow bool
			decode(t, tc.Sources[1], &url)
			decode(t, tc.Sources[2], &expires)
			decode(t, tc.Sources[3], &audio)
			decode(t, tc.Sources[4], &master)
			decode(t, tc.Sources[5], &narrow)
			wantURL, wantMaster := "", ""
			if url != nil {
				wantURL = *url
			}
			longHost := hostTooLong(wantURL)
			if longHost { // internal/ssrf is deliberately stricter than Python: no DNS name exceeds 253 bytes
				wantURL = ""
				longHosts++
			}
			if master != nil {
				wantMaster = *master
			}
			gotMaster, _ := p.Master()
			if p.MP4URL() != wantURL || gotMaster != wantMaster || p.Audio() != audio || p.Narrow() != narrow ||
				float64(p.Expires().Unix()) != math.Floor(expires) {
				t.Fatalf("case %d %q:\n go     url=%q master=%q audio=%v narrow=%v exp=%d\n python url=%q master=%q audio=%v narrow=%v exp=%v",
					n, in, p.MP4URL(), gotMaster, p.Audio(), p.Narrow(), p.Expires().Unix(), wantURL, wantMaster, audio, narrow, expires)
			}
			ok++
		}
		// contract v1: stream(body)
		var v1kind string
		decode(t, tc.V1[0], &v1kind)
		if depthOf(in) > MaxDepth && kind != "err" {
			continue
		}
		if kind != "err" && p.MP4URL() == "" && v1kind == "ok" {
			if v1err == nil || status(t, v1err) != 404 {
				t.Fatalf("case %d v1: stricter host must be 404, got %v", n, v1err)
			}
			continue
		}
		if v1kind == "err" {
			var want int
			decode(t, tc.V1[1], &want)
			if v1err == nil || status(t, v1err) != want {
				t.Fatalf("case %d v1: want %d, got %v", n, want, v1err)
			}
		} else {
			var url string
			var expires float64
			var audio bool
			decode(t, tc.V1[1], &url)
			decode(t, tc.V1[2], &expires)
			decode(t, tc.V1[3], &audio)
			if v1err != nil || v1.URL != url || v1.Audio != audio || float64(v1.Expires.Unix()) != math.Floor(expires) || v1.HLS != nil {
				t.Fatalf("case %d v1: go %v %v %v / python %q %v %v", n, v1.URL, v1.Audio, v1.Expires.Unix(), url, audio, expires)
			}
		}
	}
	t.Logf("matched %d accepted and %d refused source bodies against protected Python (%d deeper than MaxDepth and %d with a host past 253 bytes refused on purpose)", ok, bad, stricter, longHosts)
	if ok < 2500 || bad < 2000 {
		t.Fatalf("corpus too one-sided: %d ok, %d refused", ok, bad)
	}
}

func TestMatchesProtectedPythonHLS(t *testing.T) {
	c := loadCorpus(t)
	if len(c.HLS) < 3000 {
		t.Fatalf("corpus has %d hls cases", len(c.HLS))
	}
	counts := map[string]int{}
	for n, tc := range c.HLS {
		master := unb64(t, tc.Master)
		s, err := OfferHLS(tc.Path, master)
		if len(master) > hls.MaxBody {
			if err == nil {
				t.Fatalf("case %d: a %d byte master was accepted", n, len(master))
			}
			counts["master over cap"]++
			continue
		}
		if tc.Offer == nil {
			if err == nil {
				t.Fatalf("case %d: python found no variant, go did: %v", n, s.Width())
			}
			counts["no offer"]++
			continue
		}
		if err != nil {
			t.Fatalf("case %d: python offers, go refuses: %v\n%s", n, err, master)
		}
		counts["offer"]++
		want := tc.Offer
		gotMaster, _ := s.Master()
		if s.Width() != want.Width || s.Height() != want.Height || s.Audio() != want.Audio || string(gotMaster) != string(unb64(t, want.Master)) {
			t.Fatalf("case %d: go %dx%d audio=%v\n%s\npython %dx%d audio=%v\n%s", n, s.Width(), s.Height(), s.Audio(), gotMaster,
				want.Width, want.Height, want.Audio, unb64(t, want.Master))
		}
		for track, name := range map[string]string{"v": "v.m3u8", "a": "a.m3u8"} {
			act, err := s.Route(name)
			path, has := want.Paths[track]
			if !has {
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("case %d: python has no %s track, go: %v", n, track, err)
				}
				continue
			}
			if err != nil || act.Kind != LoadPlaylist || act.Fetch.Path() != path {
				t.Fatalf("case %d: %s playlist path go %q python %q (%v)", n, track, act.Fetch.Path(), path, err)
			}
		}
		for _, op := range tc.Ops {
			var name string
			decode(t, op[0], &name)
			var want []json.RawMessage
			decode(t, op[1], &want)
			var kind string
			decode(t, want[0], &kind)
			got := replay(t, &s, tc.Loads, name)
			switch kind {
			case "nomatch":
				if got.kind != "404" {
					t.Fatalf("case %d %q: python's route pattern refuses, go %+v", n, name, got)
				}
			case "error":
				var status int
				decode(t, want[1], &status)
				if got.kind != itoa(status) {
					t.Fatalf("case %d %q: python error %d, go %+v", n, name, status, got)
				}
			case "reply":
				// privacy scan: local playlists never hold the stream token, an upstream path or a URL
				for _, leak := range []string{tc.Offer.Token, "seg/", "api/v1", "http", "googlevideo", "../"} {
					if strings.Contains(string(got.body), leak) {
						t.Fatalf("case %d %q: local playlist leaks %q:\n%s", n, name, leak, got.body)
					}
				}
				if got.kind != "reply" || string(got.body) != string(unb64(t, str2(t, want[3]))) {
					t.Fatalf("case %d %q: reply differs\n go     %q\n python %q", n, name, got.body, unb64(t, str2(t, want[3])))
				}
			case "segment":
				var track, path string
				decode(t, want[1], &track)
				decode(t, want[2], &path)
				if got.kind != "segment" || got.track != track || got.path != path {
					t.Fatalf("case %d %q: segment go %+v python %s %s", n, name, got, track, path)
				}
				if !strings.HasPrefix(got.path, hls.StreamRoot(tc.Offer.Token)) {
					t.Fatalf("case %d %q: %q leaves the stream", n, name, got.path)
				}
			default:
				t.Fatalf("unknown expectation %q", kind)
			}
			counts[kind]++
		}
	}
	t.Logf("matched %d python state machines: %v", len(c.HLS), counts)
	for _, k := range []string{"offer", "no offer", "nomatch", "error", "reply", "segment"} {
		if counts[k] < 100 {
			t.Fatalf("corpus has only %d %q results", counts[k], k)
		}
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func str2(t testing.TB, raw json.RawMessage) string {
	var s string
	decode(t, raw, &s)
	return s
}

type outcome struct {
	kind, track, path string
	body              []byte
}

// replay is what T5c3 does for one local name, with the loader answering from the corpus.
func replay(t testing.TB, s **State, loads map[string]*string, name string) outcome {
	t.Helper()
	act, err := (*s).Route(name)
	if errors.Is(err, ErrNotFound) {
		return outcome{kind: "404"}
	}
	if err != nil {
		t.Fatal(err)
	}
	switch act.Kind {
	case Master, Playlist:
		return outcome{kind: "reply", body: act.Body}
	case Segment:
		return outcome{kind: "segment", track: act.Track, path: act.Fetch.Path()}
	case LoadPlaylist:
		raw := loads[act.Fetch.Path()]
		if raw == nil {
			return outcome{kind: "502"}
		}
		body := unb64(t, *raw)
		next, err := (*s).WithPlaylist(act.Track, body)
		if err != nil {
			var r *Refused
			if !errors.As(err, &r) {
				t.Fatal(err)
			}
			return outcome{kind: "502"}
		}
		*s = next
		again, err := (*s).Route(name)
		if err != nil || again.Kind != Playlist || !bytes.HasPrefix(again.Body, []byte("#EXTM3U\n")) {
			t.Fatalf("after loading %s: %+v %v", name, again, err)
		}
		return outcome{kind: "reply", body: again.Body}
	}
	t.Fatalf("kind %d", act.Kind)
	return outcome{}
}
