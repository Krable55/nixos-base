package server

import (
	"fmt"
	"io"
	"log/slog"
)

const (
	serverMarker = "server.Server{[redacted]}"
	configMarker = "server.Config{[redacted]}"
)

// Fixed markers: neither value ever formats its key function, base URL, tokens or hosts.

func (*Server) String() string               { return serverMarker }
func (*Server) GoString() string             { return serverMarker }
func (*Server) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, serverMarker) }
func (*Server) LogValue() slog.Value         { return slog.StringValue(serverMarker) }
func (*Server) MarshalText() ([]byte, error) { return []byte(serverMarker), nil }
func (*Server) MarshalJSON() ([]byte, error) { return []byte(`"` + serverMarker + `"`), nil }

func (Config) String() string               { return configMarker }
func (Config) GoString() string             { return configMarker }
func (Config) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, configMarker) }
func (Config) LogValue() slog.Value         { return slog.StringValue(configMarker) }
func (Config) MarshalText() ([]byte, error) { return []byte(configMarker), nil }
func (Config) MarshalJSON() ([]byte, error) { return []byte(`"` + configMarker + `"`), nil }
