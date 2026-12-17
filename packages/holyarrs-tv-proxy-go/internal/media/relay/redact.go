package relay

import (
	"fmt"
	"io"
	"log/slog"
)

// Relay and Config print, log and encode as fixed markers: they reach the token table and the
// injected openers, which hold private upstream URLs and stream paths.
const (
	relayMarker  = "relay.Relay"
	configMarker = "relay.Config"
)

func (Relay) String() string               { return relayMarker }
func (Relay) GoString() string             { return relayMarker }
func (Relay) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, relayMarker) }
func (Relay) LogValue() slog.Value         { return slog.StringValue(relayMarker) }
func (Relay) MarshalText() ([]byte, error) { return []byte(relayMarker), nil }
func (Relay) MarshalJSON() ([]byte, error) { return []byte(`"` + relayMarker + `"`), nil }

func (Config) String() string               { return configMarker }
func (Config) GoString() string             { return configMarker }
func (Config) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, configMarker) }
func (Config) LogValue() slog.Value         { return slog.StringValue(configMarker) }
func (Config) MarshalText() ([]byte, error) { return []byte(configMarker), nil }
func (Config) MarshalJSON() ([]byte, error) { return []byte(`"` + configMarker + `"`), nil }
