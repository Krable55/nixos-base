package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

const oMarker = "transport.HLSOrigin{[redacted]}"

func TestHLSOriginPrintsLogsAndEncodesAsAFixedMarker(t *testing.T) {
	o, _ := mustOrigin(t, "https://sentinelhost.test:8443/SENTINELBASE", nil)
	secrets := []string{"sentinel", "SENTINEL", "8443", hex.EncodeToString([]byte("sentinel")), hex.EncodeToString([]byte("SENTINEL")),
		strings.ToUpper(hex.EncodeToString([]byte("sentinel"))), oKey}
	for _, v := range []any{o, *o} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%T", "%t", "%c", "%f", "%e", "%U", "%o", "%b", "%p", "%10.3s", "%-8v"} {
			got := fmt.Sprintf(verb, v)
			if (verb == "%v" || verb == "%+v" || verb == "%#v" || verb == "%s") && got != oMarker {
				t.Errorf("%s of %T = %q, want %q", verb, v, got, oMarker)
			}
			for _, s := range secrets {
				if strings.Contains(got, s) {
					t.Errorf("%s of %T leaks %q: %q", verb, v, s, got)
				}
			}
		}
		js, err := json.Marshal(map[string]any{"o": v})
		if err != nil || string(js) != `{"o":"[redacted]"}` {
			t.Errorf("json %T: %s %v", v, js, err)
		}
		var buf bytes.Buffer
		slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "o", v)
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "o", v)
		for _, s := range secrets {
			if strings.Contains(buf.String(), s) {
				t.Errorf("slog %T leaks %q: %s", v, s, buf.String())
			}
		}
		if !strings.Contains(buf.String(), "[redacted]") {
			t.Errorf("slog %T: no marker in %s", v, buf.String())
		}
	}
}

// originScenarios runs every failure path with private-looking material wherever it could echo.
func originScenarios(t *testing.T) map[string]func() error {
	t.Helper()
	ca := newPKI(t)
	base := "http://sentinelhost.test:8096/SENTINELBASE"
	open := func(srv *oServer, base string, edit func(*HLSOriginConfig), hook func(context.Context) (net.Conn, error), path, rng string) func() error {
		return func() error {
			var edits []func(*HLSOriginConfig)
			if edit != nil {
				edits = append(edits, edit)
			}
			o, d := mustOrigin(t, base, srv, edits...)
			d.hook = hook
			resp, err := o.Open(context.Background(), path, rng)
			if resp != nil {
				resp.Body.Close()
			}
			return err
		}
	}
	srvWith := func(raw string) *oServer { return newOServer(t, nil, reply(raw)) }
	return map[string]func() error{
		"bad path":  open(nil, base, nil, nil, "/SENTINEL/../x?key="+oKey, ""),
		"bad range": open(nil, base, nil, nil, oPath, "bytes=0-\r\nX-SENTINEL: "+oKey),
		"bad key":   open(nil, base, func(c *HLSOriginConfig) { c.Key = fixedKey(oKey + "\r\nX-SENTINEL: 1") }, nil, oPath, ""),
		"no key":    open(nil, base, func(c *HLSOriginConfig) { c.Key = fixedKey("") }, nil, oPath, ""),
		"dial": open(nil, base, nil, func(context.Context) (net.Conn, error) {
			return nil, errors.New("dial tcp sentinelhost.test:8096 192.168.50.36: connection refused " + oKey)
		}, oPath, ""),
		"tls": open(func() *oServer { c := ca.leaf(t, "sentinel.evil.test"); return newOServer(t, &c, reply("")) }(),
			"https://sentinelhost.test/SENTINELBASE", func(c *HLSOriginConfig) { c.TLS = &tls.Config{RootCAs: ca.pool} }, nil, oPath, ""),
		"garbage": open(srvWith("SENTINEL "+oKey+" garbage\r\n\r\n"), base, nil, nil, oPath, ""),
		"timeout": open(newOServer(t, nil, func(c net.Conn, _ string) { waitHangup(c) }), base,
			func(c *HLSOriginConfig) { c.Setup = 60 * time.Millisecond }, nil, oPath, ""),
		"canceled": func() error {
			srv := newOServer(t, nil, func(c net.Conn, _ string) { waitHangup(c) })
			o, _ := mustOrigin(t, base, srv)
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(30*time.Millisecond, cancel)
			_, err := o.Open(ctx, oPath, "")
			return err
		},
		"body read": func() error {
			srv := newOServer(t, nil, func(c net.Conn, _ string) {
				io.WriteString(c, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\nSENTINEL-not-hex\r\n")
			})
			o, _ := mustOrigin(t, base, srv)
			resp, err := o.Open(context.Background(), oPath, "")
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			_, err = io.ReadAll(resp.Body)
			return err
		},
	}
}

func TestHLSOriginNoErrorHoldsTheKeyPathHostPortOrDependencyText(t *testing.T) {
	fixed := map[string]bool{"no key": true, "request": true, "dial": true, "tls": true, "response": true, "read": true,
		"timeout": true, "canceled": true}
	banned := []string{"sentinel", "SENTINEL", oKey, "8096", "192.168", "127.0.0.1", "tcp", "refused", "x509", "certificate",
		"chunk", "malformed", "/api", "hak_"}
	for name, run := range originScenarios(t) {
		err := run()
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		var e *Error
		if !errors.As(err, &e) || !fixed[err.Error()] {
			t.Errorf("%s: %T %q is not a fixed reason", name, err, err.Error())
		}
		for _, text := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
			for _, b := range banned {
				if strings.Contains(text, b) {
					t.Errorf("%s: error %q holds %q", name, text, b)
				}
			}
		}
		if u := errors.Unwrap(err); u != nil && u != context.Canceled && u != context.DeadlineExceeded && u != os.ErrDeadlineExceeded {
			t.Errorf("%s: unwraps to %T %v", name, u, u)
		}
	}
}
