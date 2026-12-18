package mediagate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/upstream"
)

func TestHealthyRoundOpens(t *testing.T) {
	f := newServer(t)
	g, _ := newGate(t, f)
	if r := once(g); r != opened(testKey) {
		t.Fatalf("reading %v, user %q", r, r.UserID)
	}
	want := []string{"GET /System/Info", "GET /Users/Me", "GET /Users",
		"GET /Items?UserId=" + testUser + "&Recursive=true&IncludeItemTypes=Movie&Limit=0"}
	if got := f.requests(); !slices.Equal(got, want) {
		t.Fatalf("requests %q\nwant %q", got, want)
	}
	for i, a := range f.auth {
		if !strings.HasPrefix(a, "MediaBrowser ") || !strings.HasSuffix(a, `Token="`+testKey+`"`) {
			t.Errorf("call %d was sent without the media key", i)
		}
	}
}

// Every failure closes the gate, even one that was open, with its own State and Reason, and the
// round stops there: calls is how many requests it made.
func TestEveryFailureMode(t *testing.T) {
	type row struct {
		name   string
		path   string
		reply  reply
		state  State
		reason Reason
		calls  int
	}
	ok := func(body string) reply { return reply{status: 200, body: body} }
	count := func(n string) reply { return ok(`{"Items":[],"TotalRecordCount":` + n + `}`) }
	rows := []row{
		{"me 200 is a user token", mePath, ok(user(testUser, false)), Off, ReasonUserToken, 2},
		{"me 200 empty", mePath, ok(""), Off, ReasonUserToken, 2},

		{"no users", usersPath, ok(`[]`), Off, ReasonNoUser, 3},
		{"only a disabled user", usersPath, ok(users(user(testUser, true))), Off, ReasonNoUser, 3},
		{"two users", usersPath, ok(users(user(testUser, false), user(otherUser, false))), Off, ReasonManyUsers, 3},
		{"the same user twice", usersPath, ok(users(user(testUser, false), user(testUser, false))), Off, ReasonManyUsers, 3},
		{"users not JSON", usersPath, ok(`<html>`), Down, ReasonMalformed, 3},
		{"users truncated", usersPath, ok(`[{"Id":"`), Down, ReasonMalformed, 3},
		{"users trailing data", usersPath, ok(users(user(testUser, false)) + `[]`), Down, ReasonMalformed, 3},
		{"users null", usersPath, ok(`null`), Down, ReasonMalformed, 3},
		{"users an object", usersPath, ok(user(testUser, false)), Down, ReasonMalformed, 3},
		{"user not an object", usersPath, ok(`[1]`), Down, ReasonMalformed, 3},
		{"user without id", usersPath, ok(`[{"Policy":{"IsDisabled":false}}]`), Down, ReasonMalformed, 3},
		{"user id injects a query", usersPath, ok(users(user(testUser+"&x=1", false))), Down, ReasonMalformed, 3},
		{"user id all zeros", usersPath, ok(users(user(strings.Repeat("0", 32), false))), Down, ReasonMalformed, 3},
		{"user without policy", usersPath, ok(`[{"Id":"` + testUser + `"}]`), Down, ReasonMalformed, 3},
		{"user disabled unknown", usersPath, ok(`[{"Id":"` + testUser + `","Policy":{"IsDisabled":"no"}}]`), Down, ReasonMalformed, 3},
		{"second user unreadable", usersPath, ok(users(user(testUser, false), `{}`)), Down, ReasonMalformed, 3},

		{"movie count 0", "/Items", count("0"), Off, ReasonNoMovies, 4},
		{"movie count negative", "/Items", count("-1"), Down, ReasonMalformed, 4},
		{"movie count a string", "/Items", count(`"2082"`), Down, ReasonMalformed, 4},
		{"movie count a fraction", "/Items", count("2082.5"), Down, ReasonMalformed, 4},
		{"movie count too large", "/Items", count("99999999999999999999"), Down, ReasonMalformed, 4},
		{"no movie count", "/Items", ok(`{"Items":[]}`), Down, ReasonMalformed, 4},
		{"movies not JSON", "/Items", ok(`busy`), Down, ReasonMalformed, 4},
	}
	// The outcomes every call shares.
	for i, path := range []string{infoPath, mePath, usersPath, "/Items"} {
		for _, status := range []int{401, 403} {
			rows = append(rows, row{fmt.Sprintf("%s %d", path, status), path, reply{status: status}, Off, ReasonKeyRefused, i + 1})
		}
		for _, status := range []int{204, 302, 400, 404, 429, 500, 502, 503} {
			if path == mePath && status == 400 {
				continue // the healthy answer
			}
			rows = append(rows, row{fmt.Sprintf("%s %d", path, status), path, reply{status: status}, Down, ReasonStatus, i + 1})
		}
		rows = append(rows,
			row{path + " timeout", path, reply{hang: true}, Down, ReasonTimeout, i + 1},
			row{path + " oversized", path, ok(strings.Repeat(" ", upstream.JSONCap+1)), Down, ReasonUnavailable, i + 1})
	}
	for _, c := range rows {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newServer(t)
			timeout := 5 * time.Second
			if c.reply.hang {
				timeout = 300 * time.Millisecond
			}
			g := New(newClient(t, f, fixedKey, timeout), fixedKey, nil)
			g.now = opened(testKey)
			f.set(c.path, c.reply)
			if r := once(g); r != (Reading{State: c.state, Reason: c.reason}) {
				t.Errorf("reading %v (user %q), want %v %s", r, r.UserID, c.state, c.reason)
			}
			if n := len(f.requests()); n != c.calls {
				t.Errorf("%d calls, want %d", n, c.calls)
			}
		})
	}
}

func TestNetworkFailureIsDown(t *testing.T) {
	c := newClient(t, rtFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial: refused " + testKey)
	}), fixedKey, time.Second)
	if r := once(New(c, fixedKey, nil)); r != closed(ReasonUnavailable) || r.State != Down {
		t.Fatalf("reading %v", r)
	}
}

// Without a setting or a usable key nothing is sent.
func TestNoSettingOrKeyIsOff(t *testing.T) {
	f := newServer(t)
	client := func(key func() string) *upstream.Client { return newClient(t, f, key, time.Second) }
	if r := once(New(nil, fixedKey, nil)); r != (Reading{State: Off, Reason: ReasonNotConfigured}) {
		t.Errorf("no client: %v", r)
	}
	if r := once(New(client(nil), nil, nil)); r != (Reading{State: Off, Reason: ReasonNotConfigured}) {
		t.Errorf("no key function: %v", r)
	}
	for _, bad := range []string{"", "x", testKey + "\n", strings.ToUpper(otherKey), "hak_" + strings.Repeat("K", 43)} {
		key := func() string { return bad }
		if r := once(New(client(key), key, nil)); r != (Reading{State: Off, Reason: ReasonNoKey}) {
			t.Errorf("key of length %d: %v", len(bad), r)
		}
	}
	if got := f.requests(); len(got) != 0 {
		t.Fatalf("sent %q", got)
	}
}

// An unscoped query gives 1773: above 0, and wrong. So a count above 0 alone proves nothing; these
// three do.
func TestOnlyTheScopedCountIsAsked(t *testing.T) {
	t.Run("the server hands out 2082 and never 1773", func(t *testing.T) {
		f := newServer(t)
		g, _ := newGate(t, f)
		if r := once(g); r.State != Open {
			t.Fatalf("reading %v", r)
		}
		if !slices.Equal(f.counts, []string{"2082"}) {
			t.Fatalf("counts handed out %q", f.counts)
		}
	})
	t.Run("the scoped number decides: 0 scoped and 1773 unscoped is closed", func(t *testing.T) {
		f := newServer(t)
		f.scoped = "0"
		g, _ := newGate(t, f)
		if r := once(g); r != closed(ReasonNoMovies) {
			t.Fatalf("reading %v", r)
		}
	})
	t.Run("the user asked about is the enabled one", func(t *testing.T) {
		f := newServer(t)
		f.set(usersPath, reply{status: 200, body: users(user(otherUser, true), user(testUser, false))})
		g, _ := newGate(t, f)
		if r := once(g); r.State != Open || r.UserID != testUser || !slices.Equal(f.counts, []string{"2082"}) {
			t.Fatalf("reading %v, counts %q", r, f.counts)
		}
	})
}

// A key swapped during a round leaves four answers that are not about one key.
func TestKeyChangedDuringRound(t *testing.T) {
	for _, at := range []string{infoPath, mePath, usersPath, "/Items"} {
		f := newServer(t)
		key := testKey // the client and the server take turns, so this needs no lock
		read := func() string { return key }
		f.before = func(path string) {
			if path == at {
				key = otherKey
			}
		}
		if r := once(New(newClient(t, f, read, 5*time.Second), read, nil)); r != closed(ReasonKeyChanged) {
			t.Errorf("changed during %s: %v", at, r)
		}
	}
}

// A file that goes A, B, A during a round leaves nothing to see at either end of it. The round asks
// all four questions with the key it read first, so B is never sent, and what opens is open for A.
func TestRoundUsesOneKey(t *testing.T) {
	for _, at := range []string{infoPath, mePath, usersPath, "/Items"} {
		f, file := newServer(t), newKeyFile(testKey)
		f.before = func(path string) {
			file.Store(testKey)
			if path == at {
				file.Store(otherKey) // what a client that reads the file again would send next
			}
		}
		rt := rtFunc(func(r *http.Request) (*http.Response, error) {
			res, err := f.RoundTrip(r)
			if r.URL.Path == "/Items" {
				file.Store(testKey)
			}
			return res, err
		})
		g := New(newClient(t, rt, file.read, 5*time.Second), file.read, nil)
		if r := once(g); r != opened(testKey) {
			t.Errorf("swapped during %s: %v", at, r)
		}
		if len(f.auth) != 4 {
			t.Errorf("swapped during %s: %d calls", at, len(f.auth))
		}
		for i, a := range f.auth {
			if !strings.HasSuffix(a, `Token="`+testKey+`"`) {
				t.Errorf("swapped during %s: call %d was sent with another key", at, i)
			}
		}
	}
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// All four calls carry the mark, so the server does not take their refusals for the TV's.
func TestCallsAreMarkedAsProbes(t *testing.T) {
	f := newServer(t)
	marked := 0
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		if IsProbe(r.Context()) {
			marked++
		}
		return f.RoundTrip(r)
	})
	if r := once(New(newClient(t, rt, fixedKey, 5*time.Second), fixedKey, nil)); r.State != Open || marked != 4 {
		t.Fatalf("reading %v with %d marked calls", r, marked)
	}
	if IsProbe(context.Background()) || IsProbe(nil) { //nolint:staticcheck // nil is part of the contract
		t.Fatal("an unmarked context reads as a probe")
	}
}

// Neither the user's name nor the key reaches a reading, its text or an onChange call, from any
// answer that holds one; the id is in UserID only.
func TestNothingPrivateIsKept(t *testing.T) {
	named := reply{status: 200, body: user(testUser, false)}
	for name, edit := range map[string]func(*fakeServer){
		"open":       func(*fakeServer) {},
		"user token": func(f *fakeServer) { f.set(mePath, named) },
		"many users": func(f *fakeServer) {
			f.set(usersPath, reply{status: 200, body: users(user(testUser, false), user(otherUser, false))})
		},
		"malformed": func(f *fakeServer) { f.set(usersPath, named) },
		"name in an error": func(f *fakeServer) {
			f.set(usersPath, reply{status: 500, body: testName})
		},
	} {
		f := newServer(t)
		edit(f)
		g, c := newGate(t, f)
		kept := []Reading{once(g), <-c.ch}
		for _, r := range kept {
			text := fmt.Sprintf("%v %+v %#v %s", r, r, r, r)
			fields := fmt.Sprint(r.State, r.Reason, r.UserID)
			for _, secret := range []string{testName, testKey} {
				if strings.Contains(text+fields, secret) {
					t.Errorf("%s: a private value was kept", name)
				}
			}
			if strings.Contains(text, testUser) {
				t.Errorf("%s: the text shows the user id", name)
			}
			if (r.State == Open) != (r.UserID != "") {
				t.Errorf("%s: %v with user %q", name, r, r.UserID)
			}
		}
	}
}

// There is no place a name, an answer or the key could be put: the fields are exact, and
// TestPackageIsPure allows no package variable but states.
func TestFieldsAreExact(t *testing.T) {
	for typ, want := range map[reflect.Type][]string{
		reflect.TypeFor[Reading](): {"State mediagate.State", "Reason mediagate.Reason", "UserID string",
			"key unique.Handle[unique.Handle[[32]uint8]]"},
		reflect.TypeFor[Gate](): {"eval func(context.Context) mediagate.Reading", "key func() string",
			"onChange func(mediagate.Reading)", "mu sync.Mutex", "now mediagate.Reading", "gen uint64", "kick chan struct {}"},
		reflect.TypeFor[prober](): {"client *upstream.Client", "key func() string"},
	} {
		var got []string
		for i := range typ.NumField() {
			got = append(got, typ.Field(i).Name+" "+typ.Field(i).Type.String())
		}
		if !slices.Equal(got, want) {
			t.Errorf("%v has fields\n%q\nwant\n%q", typ, got, want)
		}
	}
}

// The digest that tells keys apart is in no format or encoding of an open reading or its gate.
func TestKeyDigestIsNotShown(t *testing.T) {
	g, _ := newGate(t, newServer(t))
	r := once(g)
	sum := sha256.Sum256([]byte(testKey))
	if r.State != Open || r.key.Value().Value() != sum {
		t.Fatalf("%v does not hold the digest, so this proves nothing", r)
	}
	var out bytes.Buffer
	text, js := slog.New(slog.NewTextHandler(&out, nil)), slog.New(slog.NewJSONHandler(&out, nil))
	for _, v := range []any{r, &r, g, struct{ r Reading }{r}, []Reading{r}} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
			fmt.Fprintf(&out, verb+"\n", v)
		}
		text.Info("x", "v", v)
		js.Info("x", "v", v)
		b, _ := json.Marshal(v)
		out.Write(b)
	}
	list := strings.Trim(fmt.Sprint(sum[:4]), "[]") // as %d shows bytes
	for _, shown := range []string{testKey, fmt.Sprintf("%x", sum[:4]), fmt.Sprintf("%X", sum[:4]), list,
		strings.ReplaceAll(list, " ", ","), strings.Trim(fmt.Sprintf("%#v", sum[:4]), "[]byte{}"), string(sum[:4])} {
		if strings.Contains(out.String(), shown) {
			t.Errorf("the output holds %q", shown)
		}
	}
}

func TestReadingText(t *testing.T) {
	for want, r := range map[string]Reading{
		"media open":            opened(testKey),
		"media off user_token":  closed(ReasonUserToken),
		"media down not_probed": closed(ReasonNotProbed),
	} {
		if r.String() != want {
			t.Errorf("%q, want %q", r.String(), want)
		}
	}
	if r := closed("something new"); r.State != Off {
		t.Errorf("an unknown reason reads as %v", r.State)
	}
	if (Reading{}).State == Open {
		t.Error("the zero Reading is open")
	}
}

func TestPanicIsDown(t *testing.T) {
	f := newServer(t)
	key := func() string { panic(errors.New(testKey)) }
	if r := once(New(newClient(t, f, key, time.Second), key, nil)); r != closed(ReasonUnavailable) {
		t.Fatalf("reading %v", r)
	}
}
