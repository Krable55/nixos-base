package catalog

import (
	"fmt"
	"io"
	"log/slog"
)

// Catalog and Config print, log and encode as fixed markers, whatever the verb: nothing of the
// upstream client, the labeler keys or the clock can reach a log line through fmt or encoders.
const (
	catalogMarker = "catalog.Catalog{}"
	configMarker  = "catalog.Config{}"
)

func (c *Catalog) String() string               { return catalogMarker }
func (c *Catalog) GoString() string             { return catalogMarker }
func (c *Catalog) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, catalogMarker) }
func (c *Catalog) LogValue() slog.Value         { return slog.StringValue(catalogMarker) }
func (c *Catalog) MarshalJSON() ([]byte, error) { return []byte(`"` + catalogMarker + `"`), nil }
func (c *Catalog) MarshalText() ([]byte, error) { return []byte(catalogMarker), nil }
func (Config) String() string                   { return configMarker }
func (Config) GoString() string                 { return configMarker }
func (Config) Format(f fmt.State, _ rune)       { _, _ = io.WriteString(f, configMarker) }
func (Config) LogValue() slog.Value             { return slog.StringValue(configMarker) }
func (Config) MarshalJSON() ([]byte, error)     { return []byte(`"` + configMarker + `"`), nil }
func (Config) MarshalText() ([]byte, error)     { return []byte(configMarker), nil }
