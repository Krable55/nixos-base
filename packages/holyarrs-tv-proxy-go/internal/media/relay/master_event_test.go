package relay

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
)

// masterEvents records Config.Master calls.
type masterEvents struct {
	mu  sync.Mutex
	got []MasterEvent
}

func (m *masterEvents) record(e MasterEvent) { m.mu.Lock(); m.got = append(m.got, e); m.mu.Unlock() }

func (m *masterEvents) all() []MasterEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]MasterEvent(nil), m.got...)
}

// Python's media.offer_hls logs one line per master it reads: the choice, "no usable variant",
// or "master refused: <fixed reason>". The relay reports the same outcome through Config.Master,
// carrying only an outcome, the audio flag and a fixed, allowlisted reason word.
func TestOfferV2ReportsMasterOutcome(t *testing.T) {
	master := fixtureFile(t, "master")
	cases := []struct {
		name   string
		change func(*fixture)
		fields map[string]any
		want   []MasterEvent
	}{
		{"selected with audio", nil, hlsFields(nil), []MasterEvent{{Outcome: MasterSelected, Audio: true}}},
		{"no usable variant", func(f *fixture) { f.lists.files[masterPath] = []byte("#EXTM3U\n") }, hlsFields(nil),
			[]MasterEvent{{Outcome: MasterUnusable}}},
		{"refused reference", func(f *fixture) {
			f.lists.files[masterPath] = bytes.ReplaceAll(master, []byte("seg/"), []byte("../x/"))
		}, hlsFields(nil), []MasterEvent{{Outcome: MasterRefused, Reason: "reference"}}},
		// A read that fails is the server's "upstream hls master" line, not an offer outcome.
		{"read fails", func(f *fixture) { delete(f.lists.files, masterPath) }, hlsFields(nil), nil},
		{"no master named", nil, mp4Fields(nil), nil},
	}
	for _, c := range cases {
		f := newFixture(t)
		if c.change != nil {
			c.change(f)
		}
		ev := &masterEvents{}
		cfg := f.config()
		cfg.Master = ev.record
		r, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.OfferV2(context.Background(), "movie:1", loader(previewBody(t, c.fields), nil)); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if got := ev.all(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: events %+v, want %+v", c.name, got, c.want)
		}
	}
	// Held HLS is not read again, so nothing is reported the second time.
	f := newFixture(t)
	ev := &masterEvents{}
	cfg := f.config()
	cfg.Master = ev.record
	r, _ := New(cfg)
	for range 2 {
		if _, err := offerV2(t, r, "movie:1", hlsFields(nil)); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(ev.all()); n != 1 {
		t.Fatalf("held master reported %d times", n)
	}
	// A caller that leaves during the read reports nothing.
	f2 := newFixture(t)
	ev2 := &masterEvents{}
	cfg2 := f2.config()
	cfg2.Master = ev2.record
	r2, _ := New(cfg2)
	ctx, cancel := context.WithCancel(context.Background())
	f2.lists.hook = func(context.Context, string) error { cancel(); return errors.New("gone") }
	_, _ = r2.OfferV2(ctx, "movie:1", loader(previewBody(t, hlsFields(nil)), nil))
	if got := ev2.all(); len(got) != 0 {
		t.Fatalf("left caller reported %+v", got)
	}
	// Config.Master is optional.
	if _, err := offerV2(t, newFixture(t).relay(), "movie:1", hlsFields(nil)); err != nil {
		t.Fatal(err)
	}
}

// Only fixed words leave the relay: an unexpected reason from a lower layer becomes "playlist".
func TestMasterReasonAllowlist(t *testing.T) {
	for in, want := range map[string]string{
		"reference": "reference", "choice": "choice", "master": "master", "playlist": "playlist",
		"size": "playlist", "https://x/?key=k": "playlist", "": "playlist", "1280x720": "playlist",
	} {
		if got := masterReason(in); got != want {
			t.Errorf("masterReason(%q) = %q, want %q", in, got, want)
		}
	}
}
