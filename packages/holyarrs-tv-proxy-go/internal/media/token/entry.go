package token

import (
	"fmt"
	"log/slog"
	"time"
)

// redacted is all that is ever printed, logged or encoded for a token record or source.
const redacted = "[redacted]"

// record is one token's private data. Records are never mutated once published: a change makes
// a new record, so snapshots handed out earlier keep their old values.
type record struct {
	token    string
	title    string
	url      string
	audio    bool
	deadline time.Duration
	ticket   uint64
	allow    *Allowance
	hls      any
	gone     chan struct{}
}

// Entry is an immutable snapshot of one token's record. A snapshot taken before the record was
// later extended keeps its old values; Allowance is shared by every snapshot of the same token.
// It is an opaque handle: printing it, even through an unexported field, reveals no token, URL
// or HLS material, whatever the verb: the record sits behind a func, which fmt prints as an
// address only. The zero Entry is empty.
type Entry struct{ open func() *record }

var empty = &record{}

func newEntry(r *record) Entry { return Entry{open: func() *record { return r }} }

// p is the entry's record, never nil.
func (e Entry) p() *record {
	if e.open == nil {
		return empty
	}
	return e.open()
}

func (e Entry) rec() record { return *e.p() }

// Token is the public opaque token.
func (e Entry) Token() string { return e.rec().token }

// Title is the caller's title key.
func (e Entry) Title() string { return e.rec().title }

// URL is the private upstream MP4 URL, empty for an HLS-only title.
func (e Entry) URL() string { return e.rec().url }

// Audio reports whether the MP4 has sound.
func (e Entry) Audio() bool { return e.rec().audio }

// Deadline is the monotonic-clock instant at which the token dies.
func (e Entry) Deadline() time.Duration { return e.rec().deadline }

// Ticket is the newest request order the record has served.
func (e Entry) Ticket() uint64 { return e.rec().ticket }

// Allowance is the byte budget shared by this token's responses.
func (e Entry) Allowance() *Allowance { return e.rec().allow }

// HLS is the caller's private HLS state, nil when none has been found.
func (e Entry) HLS() any { return e.rec().hls }

// Revoked returns a channel closed when this token is revoked, replaced or the table is closed.
// Expiry alone does not close it (the table runs no timers); check Table.Live for that. T5c
// selects on it to cancel in-flight upstream work. The zero Entry returns nil, which never fires.
func (e Entry) Revoked() <-chan struct{} { return e.rec().gone }

// Format prints only a fixed marker for every verb and flag.
func (Entry) Format(f fmt.State, _ rune) { fmt.Fprint(f, "token.Entry{"+redacted+"}") }

// String returns a fixed marker.
func (Entry) String() string { return "token.Entry{" + redacted + "}" }

// GoString returns a fixed marker.
func (Entry) GoString() string { return "token.Entry{" + redacted + "}" }

// LogValue keeps slog from reflecting into the record.
func (Entry) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON encodes a fixed marker.
func (Entry) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// MarshalText encodes a fixed marker.
func (Entry) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// Format prints only a fixed marker for every verb and flag.
func (Source) Format(f fmt.State, _ rune) { fmt.Fprint(f, "token.Source{"+redacted+"}") }

// String returns a fixed marker.
func (Source) String() string { return "token.Source{" + redacted + "}" }

// GoString returns a fixed marker.
func (Source) GoString() string { return "token.Source{" + redacted + "}" }

// LogValue keeps slog from reflecting into the source.
func (Source) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON encodes a fixed marker.
func (Source) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// MarshalText encodes a fixed marker.
func (Source) MarshalText() ([]byte, error) { return []byte(redacted), nil }
