package stream

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/media/transport"
)

// secrets are planted in every private input; none may come back out.
var secrets = []string{"SENTINEL", "SECRETURL", "googlevideo", "10.0.0.1", "X-Api-Key", "PRIVATEBODY"}

func leaks(t *testing.T, what, s string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(s, secret) {
			t.Fatalf("%s leaks %q: %s", what, secret, s)
		}
	}
}

var fixedText = regexp.MustCompile(`^stream: [a-z]+$`)

func dumpAll(v any) string {
	var b bytes.Buffer
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%10.3v", "%T"} {
		fmt.Fprintf(&b, verb+"\n", v)
	}
	fmt.Fprint(&b, v, "\n")
	fmt.Fprintln(&b, v)
	j, _ := json.Marshal(v)
	b.Write(j)
	h := slog.NewTextHandler(&b, nil)
	slog.New(h).Info("x", "v", v)
	slog.New(slog.NewJSONHandler(&b, nil)).Info("x", "v", v)
	return b.String()
}

func TestAStreamPrintsNothingPrivate(t *testing.T) {
	r := newRig(t, segment(untyped, -1), data("GPRIVATEBODY SENTINEL"))
	r.resp.Header["X-Api-Key"] = []string{"SENTINEL"}
	s, err := r.prepare(Video)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	out := dumpAll(s)
	leaks(t, "stream", out)
	if !strings.Contains(out, "stream.Stream{[redacted]}") {
		t.Fatalf("no marker: %s", out)
	}
	leaks(t, "plan", dumpAll(s.Plan()))
	leaks(t, "slice", dumpAll([]*Stream{s}))
	leaks(t, "map", dumpAll(map[string]any{"s": s}))
}

func TestEveryErrorIsFixedTextWithNothingToUnwrap(t *testing.T) {
	hostile := errors.New("SENTINEL read from 10.0.0.1:443 X-Api-Key SECRETURL")
	var got []error
	collect := func(err error) {
		if err != nil {
			got = append(got, err)
		}
	}
	for _, p := range [][]part{{fail(hostile)}, {data("G"), fail(hostile)}, {zeros(chunk), fail(hostile)},
		{fail(transport.ErrTimeout)}, {zeros(chunk), fail(transport.ErrCanceled)}} {
		for _, kind := range []Kind{MP4, Video} {
			r := newRig(t, segment(map[Kind]string{MP4: "video/mp4", Video: "video/mp2t"}[kind], 2*chunk), p...)
			r.tv.failAt = 3
			_, _, err := r.run(kind)
			collect(err)
		}
	}
	r := newRig(t, mp4(2*chunk), zeros(2*chunk))
	r.tv.failAt = 1
	_, _, err := r.run(MP4)
	collect(err)
	for _, status := range []int{0, 100, 302, 999} {
		_, err := check(MP4, answer(status, "Content-Type", "SENTINEL/x"))
		collect(err)
	}
	_, err = check(MP4, answer(200, "Content-Type", "SENTINEL/x"))
	collect(err)
	_, err = CheckRange([]string{"bytes=SENTINEL"})
	collect(err)
	_, err = Admit(nil, NewSlots(1))
	collect(err)
	if len(got) < 10 {
		t.Fatalf("only %d errors", len(got))
	}
	for _, err := range got {
		if !fixedText.MatchString(err.Error()) {
			t.Fatalf("text %q", err)
		}
		if errors.Unwrap(err) != nil {
			t.Fatalf("%q unwraps", err)
		}
		if errors.Is(err, hostile) || errors.Is(err, transport.ErrTimeout) || errors.Is(err, transport.ErrCanceled) {
			t.Fatalf("%q matches a private cause", err)
		}
		leaks(t, "error", dumpAll(err))
	}
}

func TestPlanHoldsOnlyChosenOrCheckedValues(t *testing.T) {
	r := newRig(t, answer(206, "Content-Type", "video/SENTINEL", "Content-Range", "bytes 0-1/2",
		"X-Api-Key", "SENTINEL", "Location", "https://SECRETURL.googlevideo.com/", "Content-Length", "2"), data("ab"))
	plan, _, err := r.run(MP4)
	if err != nil {
		t.Fatal(err)
	}
	leaks(t, "plan", dumpAll(plan))
	for _, kv := range plan.Header() {
		leaks(t, "header", kv[0]+": "+kv[1])
	}
}
