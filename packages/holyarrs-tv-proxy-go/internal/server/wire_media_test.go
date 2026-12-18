package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"holyarrs-tv-proxy-go/internal/media/transport"
)

const testMediaKey = "0123456789abcdef0123456789abcdef"

func TestMediaKeyReader(t *testing.T) {
	k := testMediaKey
	for _, c := range []struct{ name, content, want string }{
		{"plain", k, k},
		{"whitespace", " \t" + k + "\r\n", k},
		{"a HolyArrs key", testKey, ""},
		{"both keys", testKey + "\n" + k, ""},
		{"upper case", strings.ToUpper(k), ""},
		{"short", k[1:], ""},
		{"long", k + "0", ""},
		{"quote", k[:31] + `"`, ""},
		{"high byte", k + "\n\x80", ""},
		{"past 256", strings.Repeat(" ", 250) + k, ""},
		{"empty", "", ""},
	} {
		// The other file always holds a good key of this kind: it must not be what is read.
		fs := &keyFS{files: map[string]string{"/d/media-api-key": c.content, "/d/api-key": k}}
		for _, dir := range []string{"/d", "/d/"} {
			if got := MediaKeyReader(env(map[string]string{"CREDENTIALS_DIRECTORY": dir}), fs.open)(); got != c.want {
				t.Errorf("%s: %q, want %q", c.name, got, c.want)
			}
		}
		if strings.Join(fs.opens, ",") != "/d/media-api-key,/d/media-api-key" || fs.closes != 2 {
			t.Errorf("%s: opened %q, closed %d", c.name, fs.opens, fs.closes)
		}
	}
	// No directory, no file, and a swapped pair of files all read as no key.
	fs := &keyFS{files: map[string]string{"/d/api-key": k}}
	dir := env(map[string]string{"CREDENTIALS_DIRECTORY": "/d"})
	if MediaKeyReader(env(nil), fs.open)() != "" || MediaKeyReader(dir, fs.open)() != "" || KeyReader(dir, fs.open)() != "" {
		t.Fatal("a missing or swapped key was returned")
	}
	// Re-read on every call.
	read := MediaKeyReader(dir, fs.open)
	fs.files["/d/media-api-key"] = k
	if read() != k {
		t.Fatal("a key put in place later was not picked up")
	}
	delete(fs.files, "/d/media-api-key")
	if read() != "" {
		t.Fatal("a removed key was still returned")
	}
}

// Wire's two HolyArrs paths, the client and the segment origin, refuse a media key unsent.
func TestWireNeverSendsAMediaKey(t *testing.T) {
	var conns atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { conns.Add(1) }))
	defer hs.Close()
	cfg, err := Wire(hs.URL, func() string { return testMediaKey })
	if err != nil {
		t.Fatal(err)
	}
	_, uerr := cfg.Upstream.JSON(context.Background(), "/x")
	_, serr := cfg.Segments(context.Background(), "/api/v1/trailer/stream/t/seg", "")
	if uerr == nil || !errors.Is(serr, transport.ErrNoKey) || conns.Load() != 0 {
		t.Fatalf("client %v, segments %v, %d requests", uerr, serr, conns.Load())
	}
	for _, err := range []error{uerr, serr} {
		if strings.Contains(err.Error(), testMediaKey) {
			t.Fatal("the error holds the key")
		}
	}
}
