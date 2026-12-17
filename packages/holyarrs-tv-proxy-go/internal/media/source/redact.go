package source

import (
	"fmt"
	"log/slog"
)

// marker is all that is ever printed, logged or encoded for private source state.
const marker = "[redacted]"

// redacted is embedded in every type that holds an upstream URL, path or stream token, so
// printing, logging or encoding one of them shows a fixed marker whatever the verb.
type redacted struct{}

// Format prints only a fixed marker for every verb and flag.
func (redacted) Format(f fmt.State, _ rune) { fmt.Fprint(f, "source."+marker) }

// String returns a fixed marker.
func (redacted) String() string { return "source." + marker }

// GoString returns a fixed marker.
func (redacted) GoString() string { return "source." + marker }

// LogValue keeps slog from reflecting into private state.
func (redacted) LogValue() slog.Value { return slog.StringValue(marker) }

// MarshalJSON encodes a fixed marker.
func (redacted) MarshalJSON() ([]byte, error) { return []byte(`"` + marker + `"`), nil }

// MarshalText encodes a fixed marker.
func (redacted) MarshalText() ([]byte, error) { return []byte(marker), nil }
