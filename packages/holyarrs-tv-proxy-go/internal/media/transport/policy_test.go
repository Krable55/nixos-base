package transport

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func open(t *testing.T, w *world, url string) (*Response, error) {
	t.Helper()
	c := w.client(t)
	return c.Open(context.Background(), Request{URL: url})
}

func TestNewNeedsAResolverAndADialer(t *testing.T) {
	w := newWorld(t)
	for name, cfg := range map[string]Config{
		"no resolver": {Dialer: w},
		"no dialer":   {Resolver: w},
		"neither":     {},
	} {
		if c, err := New(cfg); err == nil || c != nil {
			t.Errorf("%s: New = %v, %v", name, c, err)
		}
	}
	if _, err := New(Config{Resolver: w, Dialer: w}); err != nil {
		t.Errorf("minimal config refused: %v", err)
	}
}

func TestOnlyTheExactGooglevideoFamilyOverHTTPSIsAccepted(t *testing.T) {
	bad := []string{
		"", "http://" + hostA + "/v", "ftp://" + hostA + "/v", "//" + hostA + "/v", hostA + "/v",
		"https://evil.test/v", "https://googlevideo.com/v", "https://googlevideo.com.evil.test/v",
		"https://evilgooglevideo.com/v", "https://" + hostA + ".evil.test/v", "https://" + hostA + "./v",
		"https://u@" + hostA + "/v", "https://u:p@" + hostA + "/v", "https://" + hostA + "@evil.test/v",
		"https://evil.test@" + hostA + "/v", "https://" + hostA + ":8443/v", "https://" + hostA + ":80/v",
		"https://" + hostA + ":/v", "https://" + hostA + ":443:443/v", "https://142.250.1.1/v",
		"https://[2607:f8b0::1]/v", "https://evil.test\\." + hostA + "/v", "https://" + hostA + "\\@evil.test/v",
		"https://" + hostA + "/a b", "https://" + hostA + "/\r\nX: y", "https://" + hostA + "/\x00",
		"https://" + hostA + "/é", "https://" + hostA + "/v#frag", "https://" + hostA + "/v?x=1#frag",
		"https://" + hostA + "/%zz", "https://" + hostA + "/v%", "https://" + hostA + "/v%4", "https://" + hostA + "/v?x=%g1",
		"https:" + hostA + "/v", "https:///" + hostA, "https://", "https:///v",
		"https://-a.googlevideo.com/v", "https://a-.googlevideo.com/v", "https://a..googlevideo.com/v",
		"https://" + strings.Repeat("a", 64) + ".googlevideo.com/v", "https://" + hostA + "%2f@evil.test/v",
	}
	for _, u := range bad {
		w := plain(t)
		resp, err := open(t, w, u)
		if resp != nil {
			resp.Body.Close()
			t.Errorf("%q accepted", u)
			continue
		}
		if !errors.Is(err, ErrDestination) {
			t.Errorf("%q: err = %v, want destination", u, err)
		}
		if len(w.Resolved)+len(w.Dialed) != 0 {
			t.Errorf("%q reached the network: %v %v", u, w.Resolved, w.Dialed)
		}
	}
}

func TestGoodShapesReachTheResolverWithTheLowercasedHost(t *testing.T) {
	for _, u := range []string{
		"https://" + hostA + "/videoplayback?id=1", "HTTPS://" + strings.ToUpper(hostA) + "/v", "https://" + hostA + ":443/v",
		"https://" + hostA, "https://" + hostA + "?x=1", "https://" + hostA + "/v%2Fw?x=%41", "https://" + hostA + "/a;b=c?d",
	} {
		w := newWorld(t) // no DNS entry: the lookup fails, after the URL was accepted
		_, err := open(t, w, u)
		if !errors.Is(err, ErrResolve) {
			t.Errorf("%q: err = %v, want resolve", u, err)
		}
		if len(w.Resolved) != 1 || w.Resolved[0] != hostA {
			t.Errorf("%q: resolved %v, want [%s]", u, w.Resolved, hostA)
		}
	}
}

func TestResolutionUsesBothFamiliesViaTheInjectedResolverOnly(t *testing.T) {
	w := newWorld(t)
	open(t, w, "https://"+hostA+"/v")
	if len(w.Network) != 1 || w.Network[0] != "ip" {
		t.Errorf("network = %v, want [ip]", w.Network)
	}
}

func TestAnyUnsafeAnswerSpoilsTheWholeAnswerSet(t *testing.T) {
	unsafe := []string{"10.0.0.1", "172.16.0.1", "192.168.50.154", "127.0.0.1", "169.254.169.254", "100.64.0.1",
		"100.127.255.254", "0.0.0.0", "224.0.0.1", "224.0.1.1", "239.1.1.1", "240.0.0.1", "255.255.255.255",
		"192.0.2.1", "198.18.0.1", "::", "::1", "fc00::1", "fd12::1", "fe80::1", "fec0::1", "ff02::1", "ff0e::1",
		"100::1", "2001:db8::1", "::ffff:10.0.0.1", "::ffff:142.250.1.1", "64:ff9b::a00:1", "2002:a00:1::1", "2001::1"}
	for _, bad := range unsafe {
		for _, answers := range [][]string{{bad}, {okayIP, bad}, {bad, okayIP}, {okayIP, "2607:f8b0::1", bad}} {
			w := plain(t)
			w.resolve(hostA, answers...)
			if resp, err := open(t, w, "https://"+hostA+"/v"); resp != nil || !errors.Is(err, ErrAddress) {
				t.Errorf("%v: resp=%v err=%v, want address refusal", answers, resp, err)
			}
			if len(w.Dialed) != 0 {
				t.Errorf("%v: dialled %v", answers, w.Dialed)
			}
		}
	}
	// a zoned or invalid address is never usable
	w := plain(t)
	w.dns[hostA] = []netip.Addr{netip.MustParseAddr("fe80::1%en0")}
	if _, err := open(t, w, "https://"+hostA+"/v"); !errors.Is(err, ErrAddress) {
		t.Errorf("zoned: %v", err)
	}
	w.dns[hostA] = []netip.Addr{{}}
	if _, err := open(t, w, "https://"+hostA+"/v"); !errors.Is(err, ErrAddress) {
		t.Errorf("invalid: %v", err)
	}
	if len(w.Dialed) != 0 {
		t.Errorf("dialled %v", w.Dialed)
	}
}

func TestNoAnswerAndFailedLookupsAreRefusedWithFixedReasons(t *testing.T) {
	w := plain(t)
	w.dns[hostA] = nil
	if _, err := open(t, w, "https://"+hostA+"/v"); !errors.Is(err, ErrNoAddress) {
		t.Errorf("empty answer: %v", err)
	}
	w.dns[hostA] = []netip.Addr{}
	if _, err := open(t, w, "https://"+hostA+"/v"); !errors.Is(err, ErrNoAddress) {
		t.Errorf("empty answer: %v", err)
	}
	delete(w.dns, hostA)
	if _, err := open(t, w, "https://"+hostA+"/v"); !errors.Is(err, ErrResolve) {
		t.Errorf("failed lookup: %v", err)
	}
	if len(w.Dialed) != 0 {
		t.Errorf("dialled %v", w.Dialed)
	}
}

func TestRangeMustBeASingleSafeHeaderValue(t *testing.T) {
	for _, r := range []string{"bytes=0-\r\nX: y", "bytes=0-\n", "é", "bytes=0-\x00", strings.Repeat("a", 101)} {
		w := plain(t)
		c := w.client(t)
		if resp, err := c.Open(context.Background(), Request{URL: "https://" + hostA + "/v", Range: r}); resp != nil || !errors.Is(err, ErrRequest) {
			t.Errorf("%q: %v %v", r, resp, err)
		}
		if len(w.Resolved) != 0 {
			t.Errorf("%q reached the network", r)
		}
	}
}
