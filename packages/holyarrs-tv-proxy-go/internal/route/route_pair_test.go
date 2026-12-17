package route

import (
	"reflect"
	"testing"
)

// pairing.v2: the two TV pairing routes are POST JSON routes under the write rules, and the two
// phone routes are the local approval page and its form target. Every pairing answer is
// no-store; only the TV routes may carry the read CORS answer for Origin null.
func TestClassifyPairRoutes(t *testing.T) {
	cases := []struct {
		uri         string
		kind        Kind
		args        []string
		post, phone bool
		cors        bool
	}{
		{"/tv/v2/pair/start", KindPairStart, nil, true, false, true},
		{"/tv/v2/pair/poll", KindPairPoll, nil, true, false, true},
		{"/pair?code=BKTRMWQZ", KindPairPage, []string{"BKTRMWQZ"}, false, true, false},
		{"/pair/approve", KindPairApprove, nil, true, true, false},
	}
	for _, c := range cases {
		got := Classify(c.uri)
		if got.Kind != c.kind || !reflect.DeepEqual(got.Args, c.args) || got.Status != 200 ||
			got.Post != c.post || got.Phone != c.phone || got.CORSPath != c.cors || !got.NoStore {
			t.Errorf("Classify(%q) = %+v", c.uri, got)
		}
	}
}

// Near misses of a pairing route keep the route's family (Post, Phone) so the server applies
// that family's method and guard order, and are refused 400 (write rule 3; the page's "anything
// else is a 400 page").
func TestClassifyPairNearMisses(t *testing.T) {
	cases := []struct {
		uri         string
		post, phone bool
	}{
		{"/tv/v2/pair/start?", true, false},
		{"/tv/v2/pair/start?x=1", true, false},
		{"/tv/v2/pair/start/", true, false},
		{"/tv/v2/pair/start#f", true, false},
		{"/tv/v2/pair/poll?device_code=x", true, false},
		{"/tv/v2/pair/poll/", true, false},
		{"/pair/approve?code=BKTRMWQZ", true, true},
		{"/pair/approve/", true, true},
		{"/pair", false, true},
		{"/pair/", false, true},
		{"/pair?", false, true},
		{"/pair?code=", false, true},
		{"/pair?code=bktrmwqz", false, true},
		{"/pair?code=BKTRMWQA", false, true}, // A is not in the alphabet
		{"/pair?code=BKTRMWQ", false, true},
		{"/pair?code=BKTRMWQZZ", false, true},
		{"/pair?code=BKTRMWQZ&x=1", false, true},
		{"/pair?x=1&code=BKTRMWQZ", false, true},
		{"/pair?code=BKTRMWQZ#f", false, true},
		{"/pair?code=%42KTRMWQZ", false, true},
	}
	for _, c := range cases {
		got := Classify(c.uri)
		if got.Kind != KindRefused || got.Status != 400 || got.Post != c.post || got.Phone != c.phone ||
			!got.NoStore || got.CORSPath != (c.post && !c.phone) {
			t.Errorf("Classify(%q) = %+v, want 400 post=%v phone=%v", c.uri, got, c.post, c.phone)
		}
	}
}

// Paths that only look like pairing routes are unrouted as before.
func TestClassifyPairOthersUnrouted(t *testing.T) {
	for _, uri := range []string{"/tv/v2/pair", "/tv/v2/pair/", "/tv/v2/pair/revoke", "/tv/v2/pair/start/x",
		"/pairx", "/pair/approvex", "/pair/x", "//pair", "/PAIR", "/tv/v1/pair/start"} {
		got := Classify(uri)
		if got.Kind != KindRefused || got.Post || got.Phone {
			t.Errorf("Classify(%q) = %+v, want an unrouted refusal", uri, got)
		}
	}
}

// Read routes stay GET routes: nothing outside pairing is Post or Phone.
func TestReadRoutesAreNotPostOrPhone(t *testing.T) {
	for _, uri := range []string{"/healthz", "/tv/v2/home?type=all", "/tv/v2/title/movie:1", "/tv/v1/home",
		"/tv/v2/downloads?type=all", "/nope"} {
		if got := Classify(uri); got.Post || got.Phone {
			t.Errorf("Classify(%q) = %+v", uri, got)
		}
	}
}
