package stream

import (
	"fmt"
	"log/slog"
)

// redacted is all that is ever printed, logged or encoded for a Stream: it holds the token
// entry, the upstream body and media bytes, none of which may reach a log.
const redacted = "stream.Stream{[redacted]}"

// Format prints only a fixed marker for every verb and flag.
func (*Stream) Format(f fmt.State, _ rune) { fmt.Fprint(f, redacted) }

// String returns a fixed marker.
func (*Stream) String() string { return redacted }

// GoString returns a fixed marker.
func (*Stream) GoString() string { return redacted }

// LogValue keeps slog from reflecting into the stream.
func (*Stream) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON encodes a fixed marker.
func (*Stream) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// MarshalText encodes a fixed marker.
func (*Stream) MarshalText() ([]byte, error) { return []byte(redacted), nil }
