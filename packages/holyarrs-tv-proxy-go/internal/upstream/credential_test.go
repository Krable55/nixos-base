package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const cupMediaKey = "0123456789abcdef0123456789abcdef"
const cupMediaHeader = `MediaBrowser Client="HolyArrs TV", Device="holyarrs-tv-proxy", DeviceId="holyarrs-tv-proxy", Version="1", Token="` +
	cupMediaKey + `"`

// shareFor is the ShareImages a client of cred needs: a HolyArrs client for a media one, else nil.
func shareFor(t *testing.T, cred Credential) *Client {
	t.Helper()
	if cred != MediaServer {
		return nil
	}
	c, err := New(Config{BaseURL: "http://h.test"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func credClient(t *testing.T, cred Credential, tr http.RoundTripper, key string) *Client {
	t.Helper()
	c, err := New(Config{BaseURL: "http://h.test", Credential: cred, Transport: tr, Key: func() string { return key },
		ShareImages: shareFor(t, cred)})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCredentialBindsFileAndShape(t *testing.T) {
	var zero Credential
	if zero != HolyArrs || (Config{}).Credential != HolyArrs {
		t.Fatal("the zero value must be HolyArrs")
	}
	if HolyArrs.File() != "api-key" || MediaServer.File() != "media-api-key" {
		t.Fatalf("files %q %q", HolyArrs.File(), MediaServer.File())
	}
	for _, key := range []string{"", cupKey, cupMediaKey, cupMediaKey + "\n", " " + cupMediaKey, cupMediaKey + "0", cupMediaKey[1:],
		strings.ToUpper(cupMediaKey), cupMediaKey[:31] + "g", cupMediaKey[:31] + `"`, cupMediaKey[:31] + ",", cupKey + "\n", "hak_" + cupMediaKey} {
		if got := HolyArrs.Accepts(key); got != (key == cupKey) {
			t.Errorf("HolyArrs accepts %q: %v", key, got)
		}
		if got := MediaServer.Accepts(key); got != (key == cupMediaKey) {
			t.Errorf("MediaServer accepts %q: %v", key, got)
		}
	}
	bad := Credential(9)
	if bad.Accepts(cupKey) || bad.Accepts(cupMediaKey) || bad.Accepts("") || bad.File() != "" || bad.String() != "unknown" {
		t.Fatal("an unknown credential must fail closed")
	}
	if _, err := New(Config{BaseURL: "http://h.test", Credential: bad}); err == nil {
		t.Fatal("New took an unknown credential")
	}
}

// The wrong key makes no request: the transport is never called and, over the real transport, the
// server sees no connection. The right key on the same client then arrives, so the check can fail.
func TestWrongCredentialSendsNothing(t *testing.T) {
	for _, tc := range []struct {
		cred         Credential
		wrong, right string
	}{{MediaServer, cupKey, cupMediaKey}, {HolyArrs, cupMediaKey, cupKey}} {
		t.Run(tc.cred.String(), func(t *testing.T) {
			tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
			addr, got := rawServer(t, rawReply("application/json", "{}"))
			key := tc.wrong
			fake := credClient(t, tc.cred, tr, tc.wrong)
			wire, err := New(Config{BaseURL: "http://" + addr, Credential: tc.cred, Key: func() string { return key },
				ShareImages: shareFor(t, tc.cred)})
			if err != nil {
				t.Fatal(err)
			}
			defer wire.Close()
			for _, c := range []*Client{fake, wire} {
				_, jerr := c.JSON(cupCtx(), "/p")
				_, ierr := c.Image(cupCtx(), "/a.jpg")
				_, derr := c.Do(cupCtx(), Request{Path: "/d"})
				_, serr := c.Send(cupCtx(), NewWriteKey(func() string { return tc.wrong }), SendRequest{Method: "POST", Path: "/w"})
				for _, err := range []error{jerr, ierr, derr, serr} {
					if e := cupKindOf(t, err); e.Kind != KindUnavailable || e.Status != 0 {
						t.Fatalf("%+v", e)
					}
				}
			}
			if n := len(tr.Requests()); n != 0 {
				t.Fatalf("%d requests reached the transport", n)
			}
			key = tc.right
			if _, err := wire.JSON(cupCtx(), "/right"); err != nil {
				t.Fatal(err)
			}
			// Connections are accepted in order, so a request with the wrong key would be first.
			if raw := oneRaw(t, got); !strings.HasPrefix(raw, "GET /right ") || strings.Contains(raw, tc.wrong) {
				t.Fatalf("first request on the wire %q", raw)
			}
		})
	}
}

// A media client never writes, whichever key it is offered, and does not even read that key.
func TestSendRefusesAMediaClient(t *testing.T) {
	for _, key := range []string{cupKey, cupMediaKey} {
		tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
		reads := 0
		c := credClient(t, MediaServer, tr, cupMediaKey)
		for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
			res, err := c.Send(cupCtx(), NewWriteKey(func() string { reads++; return key }), SendRequest{Method: m, Path: "/x"})
			if res != nil || cupKindOf(t, err).Kind != KindUnavailable {
				t.Fatalf("%s: %+v %v", m, res, err)
			}
		}
		if n := len(tr.Requests()); n != 0 || reads != 0 {
			t.Fatalf("%d requests, %d key reads", n, reads)
		}
	}
}

func TestMediaRequestBytes(t *testing.T) {
	addr, got := rawServer(t, rawReply("application/json", "{}"))
	c, err := New(Config{BaseURL: "http://" + addr, Credential: MediaServer, Key: func() string { return cupMediaKey },
		ShareImages: shareFor(t, MediaServer)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.JSON(cupCtx(), "/Users"); err != nil {
		t.Fatal(err)
	}
	want := "GET /Users HTTP/1.1\r\nHost: " + addr + "\r\nUser-Agent: holyarrs-tv-proxy/1\r\nAccept: application/json\r\n" +
		"Authorization: " + cupMediaHeader + "\r\nConnection: close\r\n\r\n"
	if raw := oneRaw(t, got); raw != want {
		t.Fatalf("\n got %q\nwant %q", raw, want)
	}
}

// Neither key is in any error, log line or formatted value, on success, on every failure path and
// with an upstream, a transport and a key function that all repeat the key.
func TestNoErrorLogOrStringHoldsAKey(t *testing.T) {
	for _, cred := range []Credential{HolyArrs, MediaServer} {
		for _, key := range []string{cupKey, cupMediaKey} { // the right key and the swapped one
			echo := "SENTINEL " + cupKey + " " + cupMediaKey
			for name, r := range map[string]cupReply{
				"ok":        cupJSONReply("{}"),
				"refused":   {status: 401, body: []byte(echo), header: http.Header{"Www-Authenticate": {echo}}},
				"bad":       {status: 400, body: []byte(echo)},
				"redirect":  {status: 302, header: http.Header{"Location": {"http://evil.test/?k=" + key}}},
				"transport": {err: errors.New(echo)},
				"panic":     {panicValue: echo},
				"short":     {body: []byte(echo), length: 500},
				"encoded":   {body: []byte(echo), header: http.Header{"Content-Encoding": {"gzip"}}},
				"timeout":   {block: true},
			} {
				cfg := Config{BaseURL: "http://h.test", Credential: cred, Transport: &cupTransport{reply: cupFixed(r)},
					Key: func() string { return key }, ShareImages: shareFor(t, cred)}
				if r.block {
					cfg.Timeout = 5 * time.Millisecond
				}
				c, err := New(cfg)
				if err != nil {
					t.Fatal(err)
				}
				panics := credClient(t, cred, cfg.Transport, "")
				panics.key = func() string { panic(echo) }
				write := NewWriteKey(func() string { return key })
				_, e1 := c.JSON(cupCtx(), "/p")
				_, e2 := c.Image(cupCtx(), "/p")
				_, e3 := c.Send(cupCtx(), write, SendRequest{Method: "POST", Path: "/p", Timeout: cfg.Timeout})
				if r.block && cred.Accepts(key) && (cupKindOf(t, e1).Kind != KindTimeout || cupKindOf(t, e2).Kind != KindTimeout ||
					cred == HolyArrs && cupKindOf(t, e3).Kind != KindTimeout) {
					t.Fatalf("%s: not timeouts: %v, %v, %v", cred, e1, e2, e3)
				}
				_, e4 := panics.JSON(cupCtx(), "/p")
				gone, cancel := context.WithCancel(cupCtx())
				cancel()
				_, e5 := c.JSON(gone, "/p")
				_, e6 := c.Send(gone, write, SendRequest{Method: "POST", Path: "/p"})
				// Cancelled while the request is out, which is after the key was read.
				mid, stop := context.WithCancel(cupCtx())
				leaving, err := New(Config{BaseURL: "http://h.test", Credential: cred, ShareImages: shareFor(t, cred), Key: cfg.Key,
					Transport: &cupTransport{reply: func(*http.Request) cupReply { stop(); return cupReply{err: errors.New(echo)} }}})
				if err != nil {
					t.Fatal(err)
				}
				_, e7 := leaving.Send(mid, write, SendRequest{Method: "POST", Path: "/p"})
				stop()
				if !errors.Is(e6, context.Canceled) || cred == HolyArrs && cred.Accepts(key) && !errors.Is(e7, context.Canceled) {
					t.Fatalf("%s: not cancelled: %v, %v", cred, e6, e7)
				}

				var out bytes.Buffer
				text, js := slog.New(slog.NewTextHandler(&out, nil)), slog.New(slog.NewJSONHandler(&out, nil))
				values := []any{cred, c, *c, cfg, &cfg, write, struct{ C Config }{cfg}}
				// An Error's own text is fixed, so what it wraps shows only link by link.
				for _, err := range []error{e1, e2, e3, e4, e5, e6, e7} {
					values = append(values, err)
					for link := errors.Unwrap(err); link != nil; link = errors.Unwrap(link) {
						values = append(values, link)
					}
				}
				for _, v := range values {
					for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
						fmt.Fprintf(&out, verb+"\n", v)
					}
					text.Info("x", "v", v)
					js.Info("x", "v", v)
					b, _ := json.Marshal(v)
					out.Write(b)
				}
				for _, k := range []string{cupKey, cupMediaKey} {
					for _, leak := range []string{k, k[4:20], fmt.Sprintf("%x", k), "SENTINEL"} {
						if strings.Contains(out.String(), leak) {
							t.Fatalf("%s/%s: output holds %q", cred, name, leak)
						}
					}
				}
			}
		}
	}
}

// WithKey changes the key and nothing else, and leaves the client it was called on alone.
func TestWithKey(t *testing.T) {
	const second = "fedcba9876543210fedcba9876543210"
	tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
	c := credClient(t, MediaServer, tr, cupMediaKey)
	w := c.WithKey(func() string { return second })
	if w.imageBudget != c.imageBudget || w.credential != c.credential || w.timeout != c.timeout || w.String() != c.String() {
		t.Fatal("WithKey changed more than the key")
	}
	for _, x := range []*Client{w, c} {
		if _, err := x.JSON(cupCtx(), "/p"); err != nil {
			t.Fatal(err)
		}
	}
	for i, key := range []string{second, cupMediaKey} {
		if a := tr.Requests()[i].Header.Get("Authorization"); !strings.Contains(a, `Token="`+key+`"`) {
			t.Errorf("request %d went out with another key", i)
		}
	}
	if _, err := c.WithKey(func() string { return cupKey }).JSON(cupCtx(), "/p"); err == nil || len(tr.Requests()) != 2 {
		t.Error("WithKey lifted the check of the key's shape")
	}
}

// sharedPair is a HolyArrs client and a media client drawing on the default budget of the first.
func sharedPair(t *testing.T) (a, b *Client) {
	t.Helper()
	tr := &cupTransport{reply: cupFixed(cupImage(ImageCap, ImageCap))}
	a = credClient(t, HolyArrs, tr, cupKey)
	b, err := New(Config{BaseURL: "http://m.test", Credential: MediaServer, Transport: tr,
		Key: func() string { return cupMediaKey }, ShareImages: a})
	if err != nil {
		t.Fatal(err)
	}
	return a, b
}

// Filled to the brim from both sides, neither client can take one more capped image, and room
// given back by one is room for the other.
func TestSharedImageBudgetIsOneBudget(t *testing.T) {
	a, b := sharedPair(t)
	full := DefaultImageBudget / ImageCap
	var held []*Response
	for i := range full {
		r, err := []*Client{a, b}[i%2].Image(cupCtx(), "/a.jpg")
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, r)
	}
	for _, c := range []*Client{a, b} {
		ctx, cancel := context.WithTimeout(cupCtx(), 30*time.Millisecond)
		_, err := c.Image(ctx, "/a.jpg")
		cancel()
		if cupKindOf(t, err).Kind != KindTimeout {
			t.Fatalf("%v admitted image %d: %v", c, full+1, err)
		}
	}
	held[0].Release() // a's
	r, err := b.Image(cupCtx(), "/a.jpg")
	if err != nil {
		t.Fatalf("room a gave back is not b's: %v", err)
	}
	r.Release()
	for _, h := range held {
		h.Release()
	}
	if a.imageBudget.inUse() != 0 || b.imageBudget.inUse() != 0 {
		t.Fatal("budget not returned")
	}
}

// Both clients at once, counting the body bytes really held: at most 32 MiB together.
func TestSharedImageBudgetUnderLoad(t *testing.T) {
	a, b := sharedPair(t)
	var held, peak atomic.Int64
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := []*Client{a, b}[i%2].Image(cupCtx(), "/a.jpg")
			if err != nil {
				t.Error(err)
				return
			}
			n := int64(len(r.Body))
			for h := held.Add(n); ; {
				if p := peak.Load(); h <= p || peak.CompareAndSwap(p, h) {
					break
				}
			}
			time.Sleep(2 * time.Millisecond) // the TV reading it
			held.Add(-n)
			r.Release()
		}()
	}
	wg.Wait()
	if p := peak.Load(); p > 32<<20 || p < 2*ImageCap {
		t.Fatalf("peak %d bytes held by the pair", p)
	}
}

// A media client without a budget to share is refused when made; a HolyArrs one has its own.
func TestMediaClientNeedsASharedBudget(t *testing.T) {
	var none *Client
	for name, cfg := range map[string]Config{
		"omitted":                 {BaseURL: "http://m.test", Credential: MediaServer},
		"nil client":              {BaseURL: "http://m.test", Credential: MediaServer, ShareImages: none},
		"omitted, its own budget": {BaseURL: "http://m.test", Credential: MediaServer, ImageBudget: DefaultImageBudget},
	} {
		if c, err := New(cfg); err == nil || c != nil {
			t.Errorf("%s: got %v, %v", name, c, err)
		}
	}
	c, err := New(Config{BaseURL: "http://h.test"})
	if err != nil || c.imageBudget == nil || c.imageBudget.max != DefaultImageBudget {
		t.Fatalf("the zero value must still have its own default budget: %v %v", c, err)
	}
}

func TestShareImagesRefusesAnAmbiguousBudget(t *testing.T) {
	a, _ := sharedPair(t)
	for name, cfg := range map[string]Config{
		"two budgets": {BaseURL: "http://m.test", ShareImages: a, ImageBudget: DefaultImageBudget},
		"no budget":   {BaseURL: "http://m.test", ShareImages: &Client{}},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
