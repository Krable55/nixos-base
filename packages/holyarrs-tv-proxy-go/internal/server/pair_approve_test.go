package server

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// pageNonce loads the approval page for user and returns its nonce.
func (r *rig) pageNonce(user string) string {
	r.t.Helper()
	got := r.get("/pair?code=" + user)
	m := nonceRe.FindStringSubmatch(string(got.body))
	if got.status != 200 || m == nil {
		r.t.Fatalf("page: %d %q", got.status, got.body)
	}
	return m[1]
}

// approve posts the approval form.
func (r *rig) approve(form string, extra ...string) *resp {
	r.t.Helper()
	return r.post("/pair/approve", formType, form, append([]string{"Origin: http://" + r.host}, extra...)...)
}

// pairing.v2 slice: the phone's decision reaches the TV's poll; the nonce is single-use.
func TestPairApproveFlow(t *testing.T) {
	for _, c := range []struct {
		decision, text, poll string
	}{{"approve", "TV paired", "approved"}, {"deny", "Pairing denied", "denied"}} {
		clk := &stepClock{}
		r := newRig(t, clk.edit)
		s := r.start()
		n := r.pageNonce(s.UserCode)
		form := "code=" + s.UserCode + "&nonce=" + n + "&decision=" + c.decision
		got := r.approve(form)
		wantPhone(t, c.decision, got, 200, c.text)
		if r.log.has("INFO pair: "+c.poll) == false {
			t.Errorf("%s: no decision log line in %q", c.decision, r.log.all())
		}
		wantPhone(t, c.decision+" replay", r.approve(form), 403, "not allowed")
		clk.advance(5 * time.Second)
		p := r.poll(s.DeviceCode)
		if p.Status != c.poll {
			t.Fatalf("%s: poll %+v", c.decision, p)
		}
		if strings.Contains(string(got.body), p.Token) && p.Token != "" {
			t.Fatal("approval page holds the token")
		}
		checkLogs(t, r.log.all(), s.UserCode, s.DeviceCode, n, p.Token)
	}
}

// Any refusal changes nothing: the right nonce still works afterwards.
func TestPairApproveRefusals(t *testing.T) {
	clk := &stepClock{}
	r := newRigOn(t, spreadSources(t), clk.edit)
	s := r.start()
	n := r.pageNonce(s.UserCode)
	good := "code=" + s.UserCode + "&nonce=" + n + "&decision=approve"
	other := "Zm9vYmFyLWRldmljZS1jb2RlLWV4YW1wbGUtMDEyMzQ"
	h := "Host: " + r.host
	o := "Origin: http://" + r.host
	type row struct {
		name, raw, method string
		status            int
	}
	form := func(target, ctype, body string, extra ...string) string {
		s := "POST " + target + " HTTP/1.1\r\n" + h + "\r\nContent-Length: " + strconv.Itoa(len(body)) + "\r\n"
		if ctype != "" {
			s += "Content-Type: " + ctype + "\r\n"
		}
		for _, e := range extra {
			s += e + "\r\n"
		}
		return s + "\r\n" + body
	}
	rows := []row{
		{"GET", "GET /pair/approve HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 405},
		{"evil origin", form("/pair/approve", formType, good, "Origin: http://evil"), "POST", 403},
		{"null origin", form("/pair/approve", formType, good, "Origin: null"), "POST", 403},
		{"https origin", form("/pair/approve", formType, good, "Origin: https://"+r.host), "POST", 403},
		{"two origins", form("/pair/approve", formType, good, o, o), "POST", 403},
		{"bad host", strings.Replace(form("/pair/approve", formType, good, o), h, "Host: evil:1", 1), "POST", 403},
		{"query", form("/pair/approve?x", formType, good, o), "POST", 400},
		{"no type", form("/pair/approve", "", good, o), "POST", 415},
		{"text type", form("/pair/approve", textPlain, good, o), "POST", 415},
		{"no length", "POST /pair/approve HTTP/1.1\r\n" + h + "\r\nContent-Type: " + formType + "\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n", "POST", 411},
		{"too long", "POST /pair/approve HTTP/1.1\r\n" + h + "\r\nContent-Type: " + formType + "\r\nContent-Length: 257\r\n\r\n", "POST", 413},
		{"wrong nonce", form("/pair/approve", formType, "code="+s.UserCode+"&nonce="+other+"&decision=approve", o), "POST", 403},
		{"unknown code", form("/pair/approve", formType, "code=BBBBBBBB&nonce="+n+"&decision=approve", o), "POST", 403},
	}
	for _, b := range []string{
		"", "code=" + s.UserCode + "&nonce=" + n, good + "&x=1", good + "&decision=deny",
		"code=" + s.UserCode + "&nonce=" + n + "&decision=maybe", "code=bktrmwqz&nonce=" + n + "&decision=approve",
		"code=" + s.UserCode + ";nonce=" + n + "&decision=approve", "code=%" + strconv.FormatInt(int64(s.UserCode[0]), 16) + s.UserCode[1:] + "&nonce=" + n + "&decision=approve",
		"code=" + s.UserCode + "&nonce=" + n + "x&decision=approve",
	} {
		rows = append(rows, row{"form " + b, form("/pair/approve", formType, b, o), "POST", 400})
	}
	for _, x := range rows {
		clk.advance(6 * time.Second) // one approve attempt refilled per row: this test is not about the limit
		got := r.send(x.raw, x.method)
		wantPhone(t, x.name, got, x.status, "")
		if x.status == 405 && got.header.Get("Allow") != "POST" {
			t.Errorf("%s: Allow %q", x.name, got.header.Get("Allow"))
		}
		if p := r.srv.pairs; p.Len() != 0 {
			t.Fatalf("%s minted a token", x.name)
		}
	}
	clk.advance(time.Minute) // refill the approve limit the rows spent
	wantPhone(t, "good after refusals", r.approve(good), 200, "TV paired")
}

// At most 10 approve attempts a minute across all codes, counted before the form is read.
func TestPairApproveRateLimit(t *testing.T) {
	clk := &stepClock{}
	r := newRig(t, clk.edit)
	s := r.start()
	n := r.pageNonce(s.UserCode)
	bad := "code=" + s.UserCode + "&nonce=Zm9vYmFyLWRldmljZS1jb2RlLWV4YW1wbGUtMDEyMzQ&decision=approve"
	for i := 0; i < 10; i++ {
		wantPhone(t, "bad nonce", r.approve(bad), 403, "")
	}
	good := "code=" + s.UserCode + "&nonce=" + n + "&decision=approve"
	wantPhone(t, "11th", r.approve(good), 429, "Too many tries")
	clk.advance(6 * time.Second)
	wantPhone(t, "after 6 s", r.approve(good), 200, "TV paired")
}
