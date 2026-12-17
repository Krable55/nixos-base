package main

import (
	"crypto/tls"
	"net"
	"net/http"

	"holyarrs-tv-proxy-go/internal/capability"
	"holyarrs-tv-proxy-go/internal/upstream"
)

// writesSetting is writes.enable (pairing.v2): exactly "1" turns writes on. Unset or any other
// value leaves them off: no probe, no live gate, and every write route looks absent. It is an
// environment value, not an argument, so serve.py's argv (and its parser parity) is unchanged.
// It holds no secret; the module sets it only for the Go implementation.
const writesSetting = "HOLYARRS_TV_WRITES"

func writesEnabled(env func(string) (string, bool)) bool {
	v, ok := env(writesSetting)
	return ok && v == "1"
}

// upstreamTransport is server.Wire's upstream transport (internal/server/wire.go
// productionDeps), rebuilt here so refusalWatch can wrap it: pure-Go resolver, no environment
// proxy, no compression, no connection reuse, HTTP/1.1, TLS 1.2 or later.
// TestUpstreamTransportSettings pins each setting.
func upstreamTransport() *http.Transport {
	d := &net.Dialer{Resolver: &net.Resolver{PreferGo: true}}
	return &http.Transport{
		Proxy:               nil,
		DialContext:         d.DialContext,
		DisableCompression:  true,
		DisableKeepAlives:   true,
		ForceAttemptHTTP2:   false,
		TLSHandshakeTimeout: upstream.DefaultTimeout,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
	}
}

// refusalWatch reports every upstream 401 or 403 that is not an evaluation round's own probe
// answer (pairing.v2: re-probe after any upstream 401 or 403). The answer passes unchanged.
type refusalWatch struct {
	inner   http.RoundTripper
	refused func()
}

func (w refusalWatch) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := w.inner.RoundTrip(req)
	if err == nil && resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) &&
		!capability.IsProbe(req.Context()) {
		w.refused()
	}
	return resp, err
}
