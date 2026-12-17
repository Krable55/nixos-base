package server

import (
	"bytes"
	"io"
	"sync"
	"time"

	"holyarrs-tv-proxy-go/internal/catalog"
)

// drainMargin is how much longer than an accepted write's whole deadline the default drain waits,
// so the write answers before any connection is force-closed.
const drainMargin = time.Second

// sanitiser is the http.Server ErrorLog sink: every line becomes one fixed word, so nothing
// net/http writes (addresses, request bytes, panic values) reaches the log.
type sanitiser struct{ log Logger }

func (s sanitiser) Write(p []byte) (int, error) {
	if len(bytes.TrimSpace(p)) == 0 {
		return len(p), nil
	}
	if bytes.HasPrefix(p, []byte("http: Accept error")) {
		s.log(Warning, "accept error")
	} else {
		s.log(Warning, "connection error")
	}
	return len(p), nil
}

// WriterLogger formats "LEVEL msg" lines to w, one per call (Python's
// "%(levelname)s %(message)s").
func WriterLogger(w io.Writer) Logger {
	var mu sync.Mutex
	return func(level Level, msg string) {
		name := "INFO"
		switch level {
		case Warning:
			name = "WARNING"
		case Error:
			name = "ERROR"
		}
		mu.Lock()
		defer mu.Unlock()
		_, _ = io.WriteString(w, name+" "+msg+"\n")
	}
}

func orDefault(d, def time.Duration) time.Duration {
	if d == 0 {
		return def
	}
	return d
}

func (t Timeouts) withDefaults() Timeouts {
	return Timeouts{
		ReadHeader: orDefault(t.ReadHeader, 10*time.Second),
		Idle:       orDefault(t.Idle, 10*time.Second),
		ReplyWrite: orDefault(t.ReplyWrite, 10*time.Second),
		MediaWrite: orDefault(t.MediaWrite, 20*time.Second),
		Drain:      orDefault(t.Drain, catalog.WriteDeadline+drainMargin),
		ResolveV2:  orDefault(t.ResolveV2, 3500*time.Millisecond),
		Manifest:   orDefault(t.Manifest, 2*time.Second),
	}
}

func (t Timeouts) valid() bool {
	for _, d := range []time.Duration{t.ReadHeader, t.Idle, t.ReplyWrite, t.MediaWrite, t.Drain, t.ResolveV2, t.Manifest} {
		if d < 0 {
			return false
		}
	}
	return true
}
