package mediagate_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/mediagate"
	"holyarrs-tv-proxy-go/internal/server"
	"holyarrs-tv-proxy-go/internal/upstream"
)

// With the production key reader: no file, a malformed file and a HolyArrs key are Off and send
// nothing, and each round reads the file again, so a corrected one opens without a restart.
func TestKeyFileIsReadEachRound(t *testing.T) {
	const id = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1"
	calls := make(chan string, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- r.URL.Path
		switch r.URL.Path {
		case "/Users/Me":
			w.WriteHeader(http.StatusBadRequest)
		case "/Users":
			_, _ = io.WriteString(w, `[{"Id":"`+id+`","Policy":{"IsDisabled":false}}]`)
		default:
			_, _ = io.WriteString(w, `{"TotalRecordCount":2082}`)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	key := server.MediaKeyReader(func(string) (string, bool) { return dir, true },
		func(name string) (io.ReadCloser, error) { return os.Open(name) })
	tv, err := upstream.New(upstream.Config{BaseURL: "http://holyarrs.test:8080", Key: func() string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	client, err := upstream.New(upstream.Config{BaseURL: srv.URL, Key: key, Credential: upstream.MediaServer, ShareImages: tv})
	if err != nil {
		t.Fatal(err)
	}

	gate := mediagate.New(client, key, nil)
	waits, fire := make(chan time.Duration), make(chan time.Time)
	go gate.Run(t.Context(), func(d time.Duration) <-chan time.Time {
		select {
		case waits <- d:
		case <-t.Context().Done():
		}
		return fire
	})
	closed := func(when string) {
		if d := <-waits; d != 10*time.Minute {
			t.Errorf("%s: wait %v", when, d)
		}
		if r := gate.Current(); r.State != mediagate.Off || r.Reason != mediagate.ReasonNoKey {
			t.Errorf("%s: reading %v", when, r)
		}
	}
	closed("no file")
	for _, content := range []string{"not a key", "hak_" + strings.Repeat("K", 43)} {
		write(t, dir, content)
		fire <- time.Time{}
		closed(content)
	}
	if n := len(calls); n != 0 {
		t.Fatalf("%d calls without a key", n)
	}
	write(t, dir, strings.Repeat("0123456789abcdef", 2)+"\n")
	fire <- time.Time{}
	<-waits
	if r := gate.Current(); r.State != mediagate.Open || r.UserID != id {
		t.Fatalf("with the right file: %v", r)
	}
}

func write(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "media-api-key"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
