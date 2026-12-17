package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// Slice 12: Server and Config format as fixed markers, so no log or error ever prints the
// key function, the upstream base, tokens or allowed hosts.
func TestFixedMarkers(t *testing.T) {
	r := newRig(t, func(c *Config) { c.AllowHosts = []string{secret + ".lan:1"} })
	for name, v := range map[string]any{"server": r.srv, "config": r.cfg} {
		var outs []string
		outs = append(outs, fmt.Sprint(v), fmt.Sprintf("%v %+v %#v %s %q %x", v, v, v, v, v, v))
		if j, err := json.Marshal(v); err == nil {
			outs = append(outs, string(j))
		} else {
			t.Errorf("%s: MarshalJSON: %v", name, err)
		}
		var sb strings.Builder
		slog.New(slog.NewTextHandler(&sb, nil)).Info("x", "v", v)
		slog.New(slog.NewJSONHandler(&sb, nil)).Info("x", "v", v)
		outs = append(outs, sb.String())
		for _, o := range outs {
			if strings.Contains(o, secret) || strings.Contains(o, "holyarrs.test") || strings.Contains(o, "0x") {
				t.Errorf("%s formats as %q", name, o)
			}
			if !strings.Contains(o, "server.") && !strings.Contains(o, "redacted") {
				t.Errorf("%s: no marker in %q", name, o)
			}
		}
	}
}
