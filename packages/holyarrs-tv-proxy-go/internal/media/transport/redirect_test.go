package transport

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"
)

const (
	ipB = "142.250.1.2"
	ipC = "142.250.1.3"
)

func chainWorld(t *testing.T) *world {
	w := newWorld(t)
	w.resolve(hostA, okayIP).resolve(hostB, ipB).resolve(hostC, ipC)
	return w
}

func TestThreeRedirectsAreFollowedEachRevalidatedWithTheRange(t *testing.T) {
	w := chainWorld(t)
	w.serve(okayIP, Hold(redirectTo("https://"+hostB+"/two?x=1", 301)))
	w.serve(ipB, func(s *Session) {
		// the same origin serves hops 2 and 3: the target tells them apart
		if strings.HasPrefix(s.Request, "GET /two?") {
			Hold(redirectTo("/three", 303))(s)
		} else {
			Hold(redirectTo("https://"+hostC+":443/four", 307))(s)
		}
	})
	w.serve(ipC, Hold(head(206, "Content-Type: video/mp4", "Content-Length: 0")))
	c := w.client(t)
	resp, err := c.Open(context.Background(), Request{URL: "https://" + hostA + "/one", Range: "bytes=0-"})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Status != 206 || resp.Redirects != 3 {
		t.Fatalf("status %d after %d redirects", resp.Status, resp.Redirects)
	}
	wantResolved := []string{hostA, hostB, hostB, hostC}
	if strings.Join(w.Resolved, ",") != strings.Join(wantResolved, ",") {
		t.Errorf("resolved %v, want %v", w.Resolved, wantResolved)
	}
	wantDialed := []string{"tcp " + okayIP + ":443", "tcp " + ipB + ":443", "tcp " + ipB + ":443", "tcp " + ipC + ":443"}
	if strings.Join(w.Dialed, ",") != strings.Join(wantDialed, ",") {
		t.Errorf("dialled %v, want %v", w.Dialed, wantDialed)
	}
	ss := w.sessions()
	if len(ss) != 4 {
		t.Fatalf("%d sessions", len(ss))
	}
	for i, want := range []struct{ sni, target string }{{hostA, "/one"}, {hostB, "/two?x=1"}, {hostB, "/three"}, {hostC, "/four"}} {
		s := ss[i]
		if s.SNI != want.sni || !strings.HasPrefix(s.Request, "GET "+want.target+" HTTP/1.1\r\nHost: "+want.sni+"\r\nRange: bytes=0-\r\n") {
			t.Errorf("hop %d: sni=%q request=%q", i, s.SNI, s.Request)
		}
	}
	for i, s := range ss[:3] { // every redirected connection is closed by the client
		select {
		case <-s.Done:
		case <-time.After(2 * time.Second):
			t.Errorf("connection %d left open", i)
		}
	}
}

func TestEveryRedirectStatusIsFollowedAndNoOtherIs(t *testing.T) {
	for _, st := range []int{301, 302, 303, 307, 308} {
		w := chainWorld(t)
		w.serve(okayIP, Reply(redirectTo("/next", st)))
		w.serve(okayIP, func(s *Session) {
			if strings.HasPrefix(s.Request, "GET /next ") {
				Reply(head(200, "Content-Length: 0"))(s)
			} else {
				Reply(redirectTo("/next", st))(s)
			}
		})
		resp, err := open(t, w, "https://"+hostA+"/v")
		if err != nil || resp.Status != 200 || resp.Redirects != 1 {
			t.Errorf("%d: %v %v", st, resp, err)
		}
	}
}

func TestAFourthRedirectIsRefusedAfterFourConnections(t *testing.T) {
	w := chainWorld(t)
	w.serve(okayIP, func(s *Session) { Reply(redirectTo("/again"))(s) })
	resp, err := open(t, w, "https://"+hostA+"/v")
	if resp != nil || !errors.Is(err, ErrRedirects) {
		t.Fatalf("resp=%v err=%v, want redirects", resp, err)
	}
	if len(w.Dialed) != 4 {
		t.Errorf("%d connections, want 4", len(w.Dialed))
	}
}

func TestOtherDestinationsAreRefusedBeforeAnyLookupOrConnection(t *testing.T) {
	for _, loc := range []string{
		"http://" + hostB + "/v", "https://evil.test/v", "https://googlevideo.com.evil/v", "https://evilgooglevideo.com/v",
		"https://u@" + hostB + "/v", "https://u:p@" + hostB + "/v", "https://" + hostB + ":8443/v", "https://142.250.1.1/v",
		"//evil.test/v", "https://evil.test\\." + hostB + "/v", "https://" + hostB + "/a b", "/a b", "\x00", "",
		"https://" + hostB + "/v#frag", "/v#frag", "https://" + hostB + "/%zz", "/p%", "/p?q=%1", "https:path",
		"ftp://" + hostB + "/v", "javascript:alert(1)", "data:text/plain,x", "https://" + hostB + "\\@evil.test/",
		"//" + hostB + "@evil.test/", "https://" + hostB + ":443@evil.test/", "https://[::1]/v",
		"https://" + strings.Repeat("a", 64) + ".googlevideo.com/", "HTTP://" + hostB + "/", "https://" + hostB + ":/v",
		"https://" + hostB + ".evil.test/v", "https://" + hostB + "./v", "https://-a.googlevideo.com/v", "/é",
	} {
		w := chainWorld(t)
		w.serve(okayIP, Reply(redirectTo(loc)))
		resp, err := open(t, w, "https://"+hostA+"/v")
		if resp != nil || !errors.Is(err, ErrDestination) {
			t.Errorf("%q: resp=%v err=%v", loc, resp, err)
		}
		if len(w.Resolved) != 1 || len(w.Dialed) != 1 {
			t.Errorf("%q: resolved %v dialled %v", loc, w.Resolved, w.Dialed)
		}
		if err != nil && strings.Contains(err.Error(), "evil") {
			t.Errorf("%q: error leaks: %v", loc, err)
		}
	}
}

func TestARedirectWithoutLocationIsRefused(t *testing.T) {
	w := chainWorld(t)
	w.serve(okayIP, Reply(redirectTo("\x00")))
	if resp, err := open(t, w, "https://"+hostA+"/v"); resp != nil || !errors.Is(err, ErrDestination) {
		t.Fatalf("resp=%v err=%v", resp, err)
	}
	w.serve(okayIP, Reply(head(302, "Location: ", "Content-Length: 0")))
	if resp, err := open(t, w, "https://"+hostA+"/v"); resp != nil || !errors.Is(err, ErrDestination) {
		t.Fatalf("empty: resp=%v err=%v", resp, err)
	}
}

func TestOnlyTheFirstLocationCounts(t *testing.T) {
	w := chainWorld(t)
	w.serve(okayIP, Reply(head(302, "Location: https://"+hostB+"/ok", "Location: https://evil.test/x", "Content-Length: 0")))
	w.serve(ipB, Reply(head(200, "Content-Length: 0")))
	resp, err := open(t, w, "https://"+hostA+"/v")
	if err != nil || resp.Redirects != 1 {
		t.Fatalf("%v %v", resp, err)
	}
	w.serve(okayIP, Reply(head(302, "Location: https://evil.test/x", "Location: https://"+hostB+"/ok", "Content-Length: 0")))
	if resp, err := open(t, w, "https://"+hostA+"/v"); resp != nil || !errors.Is(err, ErrDestination) {
		t.Fatalf("resp=%v err=%v", resp, err)
	}
}

func TestARedirectToAPrivateAnswerIsRefusedAfterTheFirstConnection(t *testing.T) {
	w := chainWorld(t)
	w.serve(okayIP, Reply(redirectTo("https://"+hostB+"/v")))
	w.resolve(hostB, "192.168.50.1")
	resp, err := open(t, w, "https://"+hostA+"/v")
	if resp != nil || !errors.Is(err, ErrAddress) || len(w.Dialed) != 1 {
		t.Fatalf("resp=%v err=%v dialled %v", resp, err, w.Dialed)
	}
}

func TestDNSIsCheckedAgainOnEveryHopSoARebindingIsCaught(t *testing.T) {
	w := chainWorld(t)
	w.serve(okayIP, Reply(redirectTo("/again")))
	calls := 0
	w.dnsFunc = func(ctx context.Context, host string) ([]netip.Addr, error) {
		calls++
		if calls == 1 {
			return []netip.Addr{ip(okayIP)}, nil
		}
		return []netip.Addr{ip("127.0.0.1")}, nil // same name, new answer
	}
	resp, err := open(t, w, "https://"+hostA+"/v")
	if resp != nil || !errors.Is(err, ErrAddress) || len(w.Dialed) != 1 || calls != 2 {
		t.Fatalf("resp=%v err=%v dialled %v lookups %d", resp, err, w.Dialed, calls)
	}
	// a late-appearing bad answer in an otherwise good set is also caught, in any order
	for _, second := range [][]string{{ipB, "10.0.0.1"}, {"10.0.0.1", ipB}, {ipB, "::1"}} {
		w := chainWorld(t)
		w.serve(okayIP, Reply(redirectTo("/again")))
		w.dnsFunc = func(ctx context.Context, host string) ([]netip.Addr, error) {
			if len(w.Resolved) == 1 {
				return []netip.Addr{ip(okayIP)}, nil
			}
			var out []netip.Addr
			for _, a := range second {
				out = append(out, ip(a))
			}
			return out, nil
		}
		if resp, err := open(t, w, "https://"+hostA+"/v"); resp != nil || !errors.Is(err, ErrAddress) || len(w.Dialed) != 1 {
			t.Errorf("%v: resp=%v err=%v dialled %v", second, resp, err, w.Dialed)
		}
	}
}

func TestMultipleAnswersAreUsedInDeterministicOrder(t *testing.T) {
	for i := 0; i < 20; i++ {
		w := chainWorld(t)
		w.resolve(hostA, "142.250.9.9", okayIP, "2607:f8b0::1")
		w.serve("142.250.9.9", Reply(head(200, "Content-Length: 0")))
		resp, err := open(t, w, "https://"+hostA+"/v")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if len(w.Dialed) != 1 || w.Dialed[0] != "tcp 142.250.9.9:443" {
			t.Fatalf("dialled %v: the first answer of the family must be used, never a later one", w.Dialed)
		}
	}
}

func TestTheFamilyOfIPCarriesAcrossRedirectsUntilAnotherIPReplacesIt(t *testing.T) {
	both := []string{okayIP, "2607:f8b0::1"}
	w := newWorld(t)
	w.resolve(hostA, both...).resolve(hostB, both...).resolve(hostC, both...)
	w.serve("2607:f8b0::1", func(s *Session) {
		switch {
		case strings.HasPrefix(s.Request, "GET /one?"):
			Reply(redirectTo("https://" + hostB + "/two"))(s) // no ip=: the family is kept
		case strings.HasPrefix(s.Request, "GET /two "):
			Reply(redirectTo("https://" + hostC + "/three?ip=1.2.3.4"))(s) // ip= replaces it
		default:
			Reply(head(500, "Content-Length: 0"))(s)
		}
	})
	w.serve(okayIP, Reply(head(200, "Content-Length: 0")))
	resp, err := open(t, w, "https://"+hostA+"/one?ip=2600::9")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	want := "tcp [2607:f8b0::1]:443,tcp [2607:f8b0::1]:443,tcp " + okayIP + ":443"
	if got := strings.Join(w.Dialed, ","); got != want {
		t.Fatalf("dialled %s\nwant %s", got, want)
	}
}

func TestNothingCallerSuppliedOrSensitiveCrossesAHop(t *testing.T) {
	w := chainWorld(t)
	w.serve(okayIP, Reply(head(302, "Location: https://"+hostB+"/v", "Set-Cookie: sid=SENTINELCOOKIE", "WWW-Authenticate: Basic",
		"Authorization: SENTINELAUTH", "Proxy-Authorization: x", "Content-Length: 0")))
	w.serve(ipB, Reply(head(200, "Content-Length: 0")))
	c := w.client(t)
	resp, err := c.Open(context.Background(), Request{URL: "https://" + hostA + "/v", Range: "bytes=1-2"})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	for i, s := range w.sessions() {
		var names []string
		for _, line := range strings.Split(strings.TrimSuffix(s.Request, "\r\n\r\n"), "\r\n")[1:] {
			names = append(names, strings.SplitN(line, ":", 2)[0])
		}
		if got := strings.Join(names, ","); got != "Host,Range,Accept-Encoding,User-Agent" {
			t.Errorf("hop %d sent headers %s", i, got)
		}
		if strings.Contains(s.Request, "SENTINEL") {
			t.Errorf("hop %d carried a response header: %q", i, s.Request)
		}
	}
}

func TestRedirectBodiesAreNeverRead(t *testing.T) {
	w := chainWorld(t)
	w.serve(okayIP, Hold(head(302, "Location: https://"+hostB+"/v", "Content-Length: 1000000")))
	w.serve(ipB, Reply(head(200, "Content-Length: 0")))
	done := make(chan error, 1)
	go func() { _, err := open(t, w, "https://"+hostA+"/v"); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("waited on a redirect body")
	}
}

func TestTheLastAllowedAnswerOnlyNeedsAPrintableLocationBeforeTheLimitIsReported(t *testing.T) {
	// Python never parses the joined URL of the answer past the limit: an empty or unprintable
	// Location is "destination", anything else is "redirects". Nothing is ever connected to.
	for loc, want := range map[string]*Error{
		"/more": ErrRedirects, "/!": ErrRedirects, "/~": ErrRedirects, "https://evil.test/v": ErrRedirects, "http://" + hostB + "/": ErrRedirects, "//evil.test/": ErrRedirects,
		"": ErrDestination, "/a b": ErrDestination, "/a\\b": ErrDestination, "/\xc3\xa9": ErrDestination,
	} {
		w := chainWorld(t)
		w.serve(okayIP, func(s *Session) {
			if len(w.sessions()) >= 4 {
				Reply(head(302, "Location: "+loc, "Content-Length: 0"))(s)
			} else {
				Reply(redirectTo("/again"))(s)
			}
		})
		resp, err := open(t, w, video(hostA))
		if resp != nil || !errors.Is(err, want) || len(w.Dialed) != 4 || len(w.Resolved) != 4 {
			t.Errorf("%q: resp=%v err=%v (want %v) after %d connections, %d lookups", loc, resp, err, want, len(w.Dialed), len(w.Resolved))
		}
	}
}
