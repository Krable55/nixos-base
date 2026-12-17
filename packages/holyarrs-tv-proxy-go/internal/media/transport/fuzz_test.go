package transport

import (
	"context"
	"errors"
	"net/netip"
	"regexp"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/ssrf"
)

var sniShape = regexp.MustCompile(`\A(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+googlevideo\.com\z`)

var fixedReasons = map[string]bool{"destination": true, "redirects": true, "address": true, "no address": true, "resolve": true,
	"dial": true, "tls": true, "request": true, "response": true, "read": true, "timeout": true, "canceled": true}

// invariants holds for any input whatsoever.
func invariants(t *testing.T, w *world, resp *Response, err error) {
	t.Helper()
	if (resp == nil) == (err == nil) {
		t.Fatalf("resp=%v err=%v", resp, err)
	}
	if err != nil && !fixedReasons[err.Error()] {
		t.Fatalf("error text %q is not a fixed reason", err.Error())
	}
	if resp != nil {
		if redirect(resp.Status) {
			t.Fatalf("a redirect status %d was returned as final", resp.Status)
		}
		resp.Body.Close()
	}
	dialed := w.dialedList()
	if len(dialed) > ssrf.MostRedirects+1 {
		t.Fatalf("%d connections", len(dialed))
	}
	for _, d := range dialed {
		ap, perr := netip.ParseAddrPort(strings.TrimPrefix(d, "tcp "))
		if perr != nil || ap.Port() != 443 || !strings.HasPrefix(d, "tcp ") || !ssrf.Public(ap.Addr()) {
			t.Fatalf("dialled %q", d)
		}
	}
	for _, h := range w.resolvedList() {
		if !sniShape.MatchString(h) || h != strings.ToLower(h) {
			t.Fatalf("resolved %q", h)
		}
	}
	for _, s := range w.sessions() {
		if s.SNI != "" && !sniShape.MatchString(s.SNI) {
			t.Fatalf("SNI %q", s.SNI)
		}
	}
}

func fuzzWorld(t *testing.T, mode uint8, origin Origin) *world {
	w := newWorld(t)
	pubs := []string{"142.250.1.1", "2607:f8b0::1", "8.8.8.8"}
	bads := []string{"10.0.0.1", "127.0.0.1", "::1", "192.168.0.1", "169.254.169.254", "fe80::1", "100.64.0.1"}
	w.dnsFunc = func(ctx context.Context, host string) ([]netip.Addr, error) {
		sum := 0
		for _, c := range []byte(host) {
			sum += int(c)
		}
		var out []netip.Addr
		switch (int(mode) + sum) % 5 {
		case 0:
			out = []netip.Addr{ip(pubs[sum%3])}
		case 1:
			out = []netip.Addr{ip(pubs[0]), ip(pubs[1])}
		case 2:
			out = []netip.Addr{ip(pubs[0]), ip(bads[sum%len(bads)])}
		case 3:
			out = []netip.Addr{ip(bads[sum%len(bads)])}
		default:
			return nil, errors.New("SENTINEL no such host")
		}
		return out, nil
	}
	for _, a := range append(append([]string{}, pubs...), bads...) {
		w.origins[ip(a)] = origin
	}
	return w
}

func FuzzOpenURL(f *testing.F) {
	for _, s := range []string{"https://" + hostA + "/v?ip=1.2.3.4", "https://" + hostA + ":443/v#f", "http://" + hostA, "https://u@" + hostA,
		"https://" + hostA + "/%zz", "https://evil.test/", "", "https://" + hostA + "\\@evil", "HTTPS://" + strings.ToUpper(hostA) + "/a b"} {
		f.Add(s, "bytes=0-", uint8(0))
		f.Add(s, "", uint8(7))
	}
	f.Fuzz(func(t *testing.T, url, rng string, mode uint8) {
		w := fuzzWorld(t, mode, Reply(head(200, "Content-Length: 0")))
		resp, err := w.client(t).Open(context.Background(), Request{URL: url, Range: rng})
		invariants(t, w, resp, err)
		if resp != nil {
			if v, ok := ssrf.ParseVideoURL(url); !ok || w.resolvedList()[0] != v.Host || !wellFormed(url) {
				t.Fatalf("accepted a URL the policy refuses: %q", url)
			}
			req := w.sessions()[0].Request
			lines := strings.Split(strings.TrimSuffix(req, "\r\n\r\n"), "\r\n")
			var names []string
			for _, l := range lines[1:] {
				names = append(names, strings.SplitN(l, ":", 2)[0])
			}
			got := strings.Join(names, ",")
			if got != "Host,Range,Accept-Encoding,User-Agent" && got != "Host,Accept-Encoding,User-Agent" || strings.Contains(strings.TrimSuffix(req, "\r\n\r\n"), "\n\n") {
				t.Fatalf("request headers %q in %q", got, req)
			}
		}
	})
}

func FuzzRedirectChain(f *testing.F) {
	f.Add("/a", "https://"+hostB+"/b", "//"+hostC+"/c", "../d", uint8(0))
	f.Add("https://evil.test/", "", "", "", uint8(1))
	f.Add("/a#f", "/b%", "https:path", "///x", uint8(2))
	f.Add("https://"+hostB+"/p?ip=1.2.3.4", "/q", "/r", "/s", uint8(3))
	f.Fuzz(func(t *testing.T, l1, l2, l3, l4 string, mode uint8) {
		locs := []string{l1, l2, l3, l4}
		n := 0
		var w *world
		origin := func(s *Session) {
			i := n
			n++
			loc := locs[i%len(locs)]
			if strings.ContainsAny(loc, "\r\n\x00") { // a real server cannot put these in one header line
				loc = "/ok"
			}
			Reply(head(302, "Location: "+loc, "Content-Length: 0"))(s)
		}
		w = fuzzWorld(t, mode, origin)
		resp, err := w.client(t).Open(context.Background(), Request{URL: "https://" + hostA + "/start"})
		invariants(t, w, resp, err)
		if resp != nil {
			t.Fatalf("an endless redirect chain produced a response %d", resp.Status)
		}
	})
}
