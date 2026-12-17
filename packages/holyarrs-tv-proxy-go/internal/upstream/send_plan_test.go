package upstream

import (
	"fmt"
	"strings"
	"testing"
)

// planBody is an upstream RemovePlan (library/delete.go) listing n held show episodes with their
// full paths and free text, the shape that outgrew SendReplyCap (review H1).
func planBody(n int, extra string) string {
	files := make([]string, n)
	for i := range files {
		files[i] = fmt.Sprintf(`{"file_id":%d,"library_folder_id":2,"origin":"imported","protected":false,`+
			`"path":"/data/media/tv/Some Long Show Name (2019)/Season %02d/Some Long Show Name - S%02dE%03d - Episode Title [WEBDL-1080p].mkv",`+
			`"to":"/data/media/.holding/2026-12-06/Some Long Show Name - S%02dE%03d.mkv","why":"imported by HolyArrs","episodes":["S%02dE%03d"]}`,
			i, i/100, i/100, i%100, i/100, i%100, i/100, i%100)
	}
	return `{"title_id":9,"name":"Some Long Show Name","scope":"title","applied":true,"held":[` +
		strings.Join(files, ",") + `],"kept":[],"protected":[],"active_downloads":0` + extra + `}`
}

func noPlanText(t *testing.T, res *SendResult) {
	t.Helper()
	if s := fmt.Sprintf("%+v %#v", *res, *res); strings.Contains(s, "/data") || strings.Contains(s, "Some Long") ||
		strings.Contains(s, "imported by") {
		t.Fatalf("plan text kept: %s", s)
	}
}

// A delete plan of 1000 episodes (far over SendReplyCap) is read whole, as a stream, and classified
// by its status with only the stable keys kept, whether its length is declared or not.
func TestSendPlanLargeSuccessAndConflict(t *testing.T) {
	body := planBody(1000, "")
	if len(body) <= 16*SendReplyCap {
		t.Fatalf("fixture only %d bytes", len(body))
	}
	for _, length := range []int64{0, -1} {
		for _, status := range []int{200, 409} {
			c, tr, _ := sendSetup(t, cupFixed(cupReply{status: status, body: []byte(body), length: length}))
			res, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/api/v1/titles/9/delete", Plan: true})
			if err != nil || res.Status != status || !res.HeldAny || res.KeptAny || !res.HasTitleID || res.TitleID != 9 {
				t.Fatalf("length %d status %d: %+v %v", length, status, res, err)
			}
			if want := map[int]SendClass{200: SendOK, 409: SendConflict}[status]; res.Class != want {
				t.Fatalf("class %s, want %s", res.Class, want)
			}
			noPlanText(t, res)
			if !tr.allClosed() {
				t.Fatal("body left open")
			}
		}
	}
	// Kept only (hands-off mode), and a 409 plan that names the off part.
	kept := strings.Replace(strings.Replace(planBody(1000, ""), `"held":[`, `"held":[],"kept":[`, 1), `],"kept":[]`, `]`, 1)
	c, _, _ := sendSetup(t, cupFixed(cupReply{status: 200, body: []byte(kept)}))
	if res, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x", Plan: true}); err != nil ||
		res.HeldAny || !res.KeptAny {
		t.Fatalf("kept: %+v %v", res, err)
	}
	c, _, _ = sendSetup(t, cupFixed(cupReply{status: 409, body: []byte(planBody(1000, `,"part":"library"`))}))
	if res, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x", Plan: true}); err != nil ||
		res.Class != SendConflict || !res.HasPart {
		t.Fatalf("409 part: %+v %v", res, err)
	}
}

// Every other write keeps the 16 KiB reply cap.
func TestSendPlanOnlyWhenAsked(t *testing.T) {
	c, _, _ := sendSetup(t, cupFixed(cupReply{status: 200, body: []byte(planBody(1000, ""))}))
	if _, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x"}); cupKindOf(t, err).Kind != KindUnavailable {
		t.Fatalf("large reply accepted without Plan: %v", err)
	}
}

// A plan reply over SendPlanReplyCap is an outage, declared, unknown or lying; at the cap it is
// read. Short, encoded and over-cap bodies are closed.
func TestSendPlanReplyCap(t *testing.T) {
	pad := func(n int) string {
		head, tail := `{"held":[1],"pad":"`, `"}`
		return head + strings.Repeat("a", n-len(head)-len(tail)) + tail
	}
	over, at := pad(SendPlanReplyCap+1), pad(SendPlanReplyCap)
	for name, reply := range map[string]cupReply{
		"declared": {status: 200, body: []byte(over)},
		"unknown":  {status: 200, body: []byte(over), length: -1},
		"lying":    {status: 200, body: []byte(over), length: 10},
		"short":    {status: 200, body: []byte(`{"held":[1]}`), length: 100},
		"encoded":  {status: 200, body: []byte(`{"held":[1]}`), header: map[string][]string{"Content-Encoding": {"gzip"}}},
		// Garbage past the cap after a complete object is still over the cap.
		"trailing": {status: 200, body: []byte(`{"held":[1]}` + strings.Repeat(" ", SendPlanReplyCap)), length: -1},
	} {
		c, tr, _ := sendSetup(t, cupFixed(reply))
		_, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x", Plan: true})
		if e := cupKindOf(t, err); e.Kind != KindUnavailable {
			t.Fatalf("%s: %v", name, err)
		}
		if !tr.allClosed() {
			t.Fatalf("%s: body left open", name)
		}
	}
	for name, length := range map[string]int64{"declared": 0, "unknown": -1} {
		c, _, _ := sendSetup(t, cupFixed(cupReply{status: 200, body: []byte(at), length: length}))
		res, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x", Plan: true})
		if err != nil || !res.HeldAny {
			t.Fatalf("at cap %s: %+v %v", name, res, err)
		}
	}
}

// The plan reader keeps exactly what the buffered reader keeps for any body within SendReplyCap:
// last duplicate wins, a body that is not one JSON object yields no extras, null is absent.
func TestSendPlanParityWithBufferedExtras(t *testing.T) {
	for _, body := range []string{
		`{}`, `[]`, `null`, `"x"`, `{"held":[]}`, `{"held":{}}`, `{"held":[1],"held":[]}`, `{"held":[],"held":[{}]}`,
		`{"kept":[null]}`, `{"held":[1]} {}`, `{"held":[1]}x`, `{"held":[1]`, `{"held":[1],}`, `{"title_id":12,"title_id":"x"}`,
		`{"title_id":9007199254740991}`, `{"title_id":9007199254740992}`, `{"needs_force":true,"health":null,"part":"p"}`,
		`{"reason":{"a":[1,2,{"b":null}]},"files":[],"not_sent":"x","following":false,"state":"cleaned","action":"stop"}`,
		`{"joined":true,"already":true,"ok":true,"sending":true,"source_off":true,"ready":true}`,
		`{"a":{"held":[1]},"b":[{"kept":[1]}]}`, ` {"held" : [ 1 ] } `, `{"held":[1],"x":"\u00e9\"\\"}`,
		`{"held":[1],"x":"` + "\xff" + `"}`, `{"held":[1],"x":1e999}`,
	} {
		c, _, _ := sendSetup(t, sendJSON(200, body))
		want, err1 := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x"})
		got, err2 := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x", Plan: true})
		if err1 != nil || err2 != nil || *want != *got {
			t.Fatalf("%s:\nbuffered %+v %v\n  plan   %+v %v", body, want, err1, got, err2)
		}
	}
}
