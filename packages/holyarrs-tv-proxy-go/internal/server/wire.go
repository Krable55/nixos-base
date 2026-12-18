package server

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"holyarrs-tv-proxy-go/internal/media/transport"
	"holyarrs-tv-proxy-go/internal/upstream"
)

// deps are the network pieces every production client shares: the pure-Go resolver (no cgo,
// no libc NSS under the unit's sandbox), a dialer that uses it, and the upstream transport.
type deps struct {
	resolver *net.Resolver
	dialer   *net.Dialer
	upstream *http.Transport
}

func productionDeps() deps {
	r := &net.Resolver{PreferGo: true}
	d := &net.Dialer{Resolver: r}
	return deps{resolver: r, dialer: d, upstream: &http.Transport{
		Proxy:               nil, // never an environment proxy
		DialContext:         d.DialContext,
		DisableCompression:  true,
		DisableKeepAlives:   true, // Python opened one connection per call
		ForceAttemptHTTP2:   false,
		TLSHandshakeTimeout: upstream.DefaultTimeout,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
	}}
}

// Wire builds the production Config (minus Log, AllowHosts and Timeouts): the upstream
// client, the confined Googlevideo transport, the HolyArrs segment origin and the process
// clock, all on the pure-Go resolver. Its error is ErrConfig and never echoes baseURL.
func Wire(baseURL string, key func() string) (Config, error) {
	if key == nil {
		return Config{}, ErrConfig
	}
	d := productionDeps()
	up, err := upstream.New(upstream.Config{BaseURL: baseURL, Key: key, Transport: d.upstream})
	if err != nil {
		return Config{}, ErrConfig
	}
	mp4, err := transport.New(transport.Config{Resolver: d.resolver, Dialer: d.dialer, TLS: &tls.Config{}})
	if err != nil {
		return Config{}, ErrConfig
	}
	origin, err := transport.NewHLSOrigin(transport.HLSOriginConfig{BaseURL: baseURL, Key: onlyHolyArrs(key),
		Dial: d.dialer.DialContext, TLS: &tls.Config{}})
	if err != nil {
		return Config{}, ErrConfig
	}
	start := time.Now()
	return Config{
		Upstream: up,
		Media:    mp4,
		Segments: origin.Open,
		Key:      key,
		Clock: Clock{
			Wall: time.Now,
			Mono: func() time.Duration { return time.Since(start) },
			AfterFunc: func(d time.Duration, f func()) func() bool {
				return time.AfterFunc(d, f).Stop
			},
		},
	}, nil
}

// onlyHolyArrs is key with anything but a HolyArrs key read as "". The segment origin writes
// X-Api-Key itself and checks no shape; with "" it opens no connection.
func onlyHolyArrs(key func() string) func() string {
	return func() string {
		if k := key(); upstream.HolyArrs.Accepts(k) {
			return k
		}
		return ""
	}
}

// pythonSpace is what str.strip() removes from an ASCII string.
const pythonSpace = " \t\n\v\f\r\x1c\x1d\x1e\x1f"

// KeyReader is Python read_key: re-read $CREDENTIALS_DIRECTORY/api-key on every call, at most
// 256 bytes, ASCII only, Python's whitespace stripped, then the key pattern; anything else is
// "". A rotated credential is picked up on the next call.
func KeyReader(lookup func(string) (string, bool), open func(name string) (io.ReadCloser, error)) func() string {
	return credentialReader(upstream.HolyArrs, lookup, open)
}

// MediaKeyReader is KeyReader for the media server's key: $CREDENTIALS_DIRECTORY/media-api-key,
// by the same rules but the media key's shape, so a HolyArrs key in that file reads as "".
func MediaKeyReader(lookup func(string) (string, bool), open func(name string) (io.ReadCloser, error)) func() string {
	return credentialReader(upstream.MediaServer, lookup, open)
}

// credentialReader reads cred's own file and returns only a key of cred's shape.
func credentialReader(cred upstream.Credential, lookup func(string) (string, bool), open func(name string) (io.ReadCloser, error)) func() string {
	return func() string {
		dir, ok := lookup("CREDENTIALS_DIRECTORY")
		if !ok || dir == "" {
			return ""
		}
		name := dir + "/" + cred.File()
		if strings.HasSuffix(dir, "/") {
			name = dir + cred.File()
		}
		f, err := open(name)
		if err != nil {
			return ""
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, 256))
		if err != nil {
			return ""
		}
		for _, c := range b {
			if c >= 0x80 {
				return ""
			}
		}
		key := strings.Trim(string(b), pythonSpace)
		if !cred.Accepts(key) {
			return ""
		}
		return key
	}
}
