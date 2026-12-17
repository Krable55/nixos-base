package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"
)

var hidden = []string{"SENTINEL", "googlevideo", "evil", "token", "sig=", okayIP, ipB, ipC, "127.0.0.1", "10.0.0.", "192.168",
	"142.250", "[::", "tcp", "dial tcp", "lookup", "connect", "x509", "certificate", "no such host", "refused"}

const secretPath = "/videoplayback/SENTINELPATH?token=SENTINELTOKEN&sig=SENTINELSIG&id=1"

// scenarios drives every failure path with private-looking material everywhere it could be echoed.
func scenarios(t *testing.T) map[string]func() (*Response, error) {
	mk := func(setup func(w *world), url string, c func(w *world) *Client) func() (*Response, error) {
		return func() (*Response, error) {
			w := chainWorld(t)
			setup(w)
			client := w.client(t)
			if c != nil {
				client = c(w)
			}
			return client.Open(context.Background(), Request{URL: url})
		}
	}
	u := "https://" + hostA + secretPath
	return map[string]func() (*Response, error){
		"bad url":    mk(func(w *world) {}, "https://evil.test"+secretPath, nil),
		"userinfo":   mk(func(w *world) {}, "https://SENTINELUSER:SENTINELPASS@"+hostA+secretPath, nil),
		"fragment":   mk(func(w *world) {}, u+"#SENTINELFRAG", nil),
		"escape":     mk(func(w *world) {}, u+"%zzSENTINEL", nil),
		"dns fails":  mk(func(w *world) { delete(w.dns, hostA) }, u, nil),
		"dns empty":  mk(func(w *world) { w.dns[hostA] = nil }, u, nil),
		"dns bad":    mk(func(w *world) { w.dns[hostA] = []netip.Addr{ip("10.0.0.7")} }, u, nil),
		"no family":  mk(func(w *world) {}, u+"&ip=2600::9", nil),
		"dial fails": mk(func(w *world) { w.dialErr = errors.New("SENTINELDIAL dial tcp 142.250.1.1:443 refused") }, u, nil),
		"tls fails":  mk(func(w *world) { w.certFor[ip(okayIP)] = "SENTINEL.evil.test" }, u, nil),
		"garbage":    mk(func(w *world) { w.serve(okayIP, Reply("SENTINEL garbage "+secretPath+"\r\n\r\n")) }, u, nil),
		"bad location": mk(func(w *world) {
			w.serve(okayIP, Reply(redirectTo("https://evil.test"+secretPath)))
		}, u, nil),
		"private hop": mk(func(w *world) {
			w.serve(okayIP, Reply(redirectTo("https://"+hostB+secretPath)))
			w.dns[hostB] = []netip.Addr{ip("192.168.1.1")}
		}, u, nil),
		"loop": mk(func(w *world) { w.serve(okayIP, Reply(redirectTo(secretPath))) }, u, nil),
		"timeout": mk(func(w *world) { w.serve(okayIP, func(s *Session) { io.Copy(io.Discard, s.W) }) }, u,
			func(w *world) *Client { return fast(w, 80*time.Millisecond) }),
	}
}

func TestNoErrorFromAnyPathHoldsAURLHostAddressTokenOrDependencyText(t *testing.T) {
	for name, run := range scenarios(t) {
		resp, err := run()
		if resp != nil {
			resp.Body.Close()
			t.Errorf("%s: unexpectedly succeeded", name)
			continue
		}
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		for _, form := range []string{err.Error(), fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err), fmt.Sprintf("%q", err), fmt.Sprintf("%s", err)} {
			for _, h := range hidden {
				if strings.Contains(strings.ToLower(form), strings.ToLower(h)) {
					t.Errorf("%s: %q reveals %q", name, form, h)
				}
			}
		}
		var te *Error
		if !errors.As(err, &te) {
			t.Errorf("%s: %T is not *Error", name, err)
		}
		// the unwrap chain holds only this package's errors and context errors
		for e := err; e != nil; e = errors.Unwrap(e) {
			switch e.(type) {
			case *Error:
			default:
				if e != context.Canceled && e != context.DeadlineExceeded {
					t.Errorf("%s: chain holds %T %v", name, e, e)
				}
			}
		}
	}
}

func TestErrorTextIsOneOfAFixedSet(t *testing.T) {
	fixed := map[string]bool{"destination": true, "redirects": true, "address": true, "no address": true, "resolve": true,
		"dial": true, "tls": true, "request": true, "response": true, "read": true, "timeout": true, "canceled": true, "config": true}
	for name, run := range scenarios(t) {
		_, err := run()
		if err == nil || !fixed[err.Error()] {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := reflect.TypeOf(Error{}).NumField(); n != 2 {
		t.Errorf("Error has %d fields: add none that could carry a request", n)
	}
}

func TestAResponseAndItsBodyNameNoURL(t *testing.T) {
	w := chainWorld(t)
	w.serve(okayIP, Reply(redirectTo("https://"+hostB+secretPath)))
	w.serve(ipB, Reply(head(200, "Content-Length: 3")+"abc"))
	resp, err := w.client(t).Open(context.Background(), Request{URL: "https://" + hostA + secretPath, Range: "bytes=0-"})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	for _, form := range []string{fmt.Sprintf("%v", resp), fmt.Sprintf("%+v", resp), fmt.Sprintf("%#v", resp.Body)} {
		for _, h := range []string{"SENTINEL", "googlevideo", okayIP, ipB, "token"} {
			if strings.Contains(form, h) {
				t.Errorf("%q reveals %q", form, h)
			}
		}
	}
}

func TestBodyReadErrorsDoNotRevealAddresses(t *testing.T) {
	w := plain(t)
	w.serve(okayIP, Hold(head(200, "Content-Length: 100")+"x"))
	resp, err := open(t, w, video(hostA))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	w.shutdown() // the origin vanishes mid-body
	_, err = io.ReadAll(resp.Body)
	if err == nil {
		t.Fatal("no error")
	}
	for _, h := range []string{"127.0.0.1", "tcp", "read", "reset", "broken"} {
		if h != "read" && strings.Contains(err.Error(), h) {
			t.Errorf("%q reveals %q", err, h)
		}
	}
	var ne net.Error
	if errors.As(err, &ne) {
		t.Errorf("a net.Error leaked through: %T", err)
	}
}
