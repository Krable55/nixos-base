package capability

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var wantIDs = []ID{
	"downloads.pause", "downloads.resume", "downloads.search.active_or_failed", "downloads.search.review",
	"downloads.keep", "downloads.cancel", "downloads.remove",
	"request.add_movie", "request.add_show", "request.ask",
	"releases.search", "releases.pick", "releases.never", "releases.block_group",
	"title.follow", "title.unfollow", "title.hide", "title.delete",
}

func TestAllIDsIsTheFixedRolloutAllowlist(t *testing.T) {
	if got := AllIDs(); !slices.Equal(got, wantIDs) {
		t.Fatalf("AllIDs = %v, want %v", got, wantIDs)
	}
	a := AllIDs()
	a[0] = "tampered"
	if AllIDs()[0] != wantIDs[0] {
		t.Fatal("AllIDs exposes shared state")
	}
}

func TestAllowsFullRollout(t *testing.T) {
	cases := map[string]func(m map[string]any){
		"7e27952 owner, no key scope": nil,
		"owner all":                   func(m map[string]any) { m["api_key_scope"] = []string{"all"} },
		"owner read+write+admin":      func(m map[string]any) { m["api_key_scope"] = []string{"read", "write", "admin"} },
		"admin with manage_library and ask": func(m map[string]any) {
			m["role"] = "admin"
			m["perms"] = []string{"ask", "manage_library"}
			m["api_key_scope"] = []string{"admin", "write", "read"}
		},
		"admin defaults, all": func(m map[string]any) {
			m["role"] = "admin"
			m["perms"] = []string{"ask", "ask_four_k", "auto_approve", "approve", "manage_library"}
		},
		"all plus control": func(m map[string]any) { m["api_key_scope"] = []string{"all", "control"} },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			res := evaluate(t, ok200(encode(t, meBody(edit))))
			if !res.Allowed() || res.Reason() != ReasonOK {
				t.Fatalf("Allowed=%v Reason=%q, want allowed ok", res.Allowed(), res.Reason())
			}
			if !slices.Equal(res.IDs(), wantIDs) {
				t.Fatalf("IDs = %v", res.IDs())
			}
			for _, id := range wantIDs {
				if !res.Has(id) {
					t.Fatalf("Has(%q) = false", id)
				}
			}
			if res.Has("title.undo") {
				t.Fatal("Has accepts an id outside the allowlist")
			}
		})
	}
}

func TestDeniesFailClosed(t *testing.T) {
	type tc struct {
		edit func(m map[string]any)
		raw  string // used instead of meBody when set
		want Reason
	}
	del := func(k string) func(m map[string]any) { return func(m map[string]any) { delete(m, k) } }
	set := func(k string, v any) func(m map[string]any) { return func(m map[string]any) { m[k] = v } }
	cases := map[string]tc{
		// Role and permissions (webserver.Caller.Has at 7e27952).
		"admin without ask":            {edit: func(m map[string]any) { m["role"] = "admin"; m["perms"] = []string{"manage_library"} }, want: ReasonRoleInsufficient},
		"admin without manage_library": {edit: func(m map[string]any) { m["role"] = "admin"; m["perms"] = []string{"ask"} }, want: ReasonRoleInsufficient},
		"admin no perms":               {edit: func(m map[string]any) { m["role"] = "admin"; m["perms"] = []string{} }, want: ReasonRoleInsufficient},
		"member never users":           {edit: func(m map[string]any) { m["role"] = "member"; m["perms"] = []string{"ask", "manage_library"} }, want: ReasonRoleInsufficient},
		"owner partial perms":          {edit: set("perms", []string{"ask", "manage_library"}), want: ReasonMalformed},
		"owner duplicate perms":        {edit: set("perms", []string{"ask", "ask", "ask_four_k", "auto_approve", "auto_approve_four_k", "approve", "manage_library", "settings", "save_files"}), want: ReasonMalformed},
		"unknown role":                 {edit: set("role", "root"), want: ReasonUnknownValue},
		"empty role":                   {edit: set("role", ""), want: ReasonUnknownValue},
		"role case":                    {edit: set("role", "Owner"), want: ReasonUnknownValue},
		"unknown perm":                 {edit: func(m map[string]any) { m["role"] = "admin"; m["perms"] = []string{"ask", "manage_library", "users"} }, want: ReasonUnknownValue},
		"role not string":              {edit: set("role", 1), want: ReasonMalformed},
		"perms null":                   {edit: set("perms", nil), want: ReasonMalformed},
		"perms not strings":            {edit: set("perms", []any{"ask", 1}), want: ReasonMalformed},
		"perms object":                 {edit: set("perms", map[string]any{"ask": true}), want: ReasonMalformed},

		// Key scope (webserver.ScopesCover at 7e27952): no hierarchy except all and read>health_read.
		"read write only":      {edit: set("api_key_scope", []string{"read", "write"}), want: ReasonScopeInsufficient},
		"write admin no read":  {edit: set("api_key_scope", []string{"write", "admin"}), want: ReasonScopeInsufficient},
		"read admin no write":  {edit: set("api_key_scope", []string{"read", "admin"}), want: ReasonScopeInsufficient},
		"admin only":           {edit: set("api_key_scope", []string{"admin"}), want: ReasonScopeInsufficient},
		"health_read not read": {edit: set("api_key_scope", []string{"health_read", "write", "admin"}), want: ReasonScopeInsufficient},
		"control only":         {edit: set("api_key_scope", []string{"control"}), want: ReasonScopeInsufficient},
		"mcp only":             {edit: set("api_key_scope", []string{"mcp"}), want: ReasonScopeInsufficient},
		"compat only":          {edit: set("api_key_scope", []string{"compat"}), want: ReasonScopeInsufficient},
		"empty scope":          {edit: set("api_key_scope", []string{}), want: ReasonScopeInsufficient},
		"unknown scope":        {edit: set("api_key_scope", []string{"all", "superuser"}), want: ReasonUnknownValue},
		"scope case":           {edit: set("api_key_scope", []string{"ALL"}), want: ReasonUnknownValue},
		"scope string":         {edit: set("api_key_scope", "all"), want: ReasonMalformed},
		"scope null":           {edit: set("api_key_scope", nil), want: ReasonMalformed},
		"scope duplicate":      {edit: set("api_key_scope", []string{"all", "all"}), want: ReasonMalformed},
		"scope not strings":    {edit: set("api_key_scope", []any{true}), want: ReasonMalformed},

		// Who is calling.
		"session via":       {edit: set("via", "session"), want: ReasonNotAPIKey},
		"local network via": {edit: set("via", "local_network"), want: ReasonNotAPIKey},
		"via not string":    {edit: set("via", true), want: ReasonMalformed},
		"must two factor":   {edit: set("must_two_factor", true), want: ReasonTwoFactorRequired},
		"two factor string": {edit: set("must_two_factor", "false"), want: ReasonMalformed},
		"two factor null":   {edit: set("must_two_factor", nil), want: ReasonMalformed},

		// Version and shape.
		"missing role":               {edit: del("role"), want: ReasonMissingField},
		"missing perms":              {edit: del("perms"), want: ReasonMissingField},
		"missing via":                {edit: del("via"), want: ReasonMissingField},
		"missing must_two_factor":    {edit: del("must_two_factor"), want: ReasonMissingField},
		"missing ignored field":      {edit: del("avatar"), want: ReasonMissingField},
		"missing role and scope":     {edit: func(m map[string]any) { delete(m, "role"); delete(m, "api_key_scope") }, want: ReasonMissingField},
		"unknown field":              {edit: set("scopes", []string{"all"}), want: ReasonUnknownField},
		"unknown field and no scope": {edit: func(m map[string]any) { m["key_scopes"] = []string{"all"}; delete(m, "api_key_scope") }, want: ReasonUnknownField},
		"source_off true":            {edit: set("source_off", true), want: ReasonSourceOff},
		"source_off any value":       {edit: set("source_off", "Indexer off"), want: ReasonSourceOff},
		"duplicate role key":         {raw: `{"role":"member",` + strings.TrimPrefix(string(encode(t, meBody(nil))), "{"), want: ReasonMalformed},
		"trailing data":              {raw: string(encode(t, meBody(nil))) + `{}`, want: ReasonMalformed},
		"not an object":              {raw: `[]`, want: ReasonMalformed},
		"null":                       {raw: `null`, want: ReasonMalformed},
		"empty":                      {raw: ``, want: ReasonMalformed},
		"broken json":                {raw: `{"role":`, want: ReasonMalformed},
		"invalid utf8":               {raw: "{\"role\":\"own\xffer\"}", want: ReasonMalformed},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			body := []byte(c.raw)
			if c.raw == "" && c.edit != nil {
				body = encode(t, meBody(c.edit))
			}
			res := evaluate(t, ok200(body))
			if res.Allowed() || res.Reason() != c.want {
				t.Fatalf("Allowed=%v Reason=%q, want denied %q", res.Allowed(), res.Reason(), c.want)
			}
			if len(res.IDs()) != 0 {
				t.Fatalf("denied result lists ids %v", res.IDs())
			}
			for _, id := range wantIDs {
				if res.Has(id) {
					t.Fatalf("denied result Has(%q)", id)
				}
			}
		})
	}
}

func TestUpstreamFailuresFailClosed(t *testing.T) {
	big := make([]byte, ProbeBodyCap+1)
	for i := range big {
		big[i] = ' '
	}
	cases := map[string]struct {
		r    reply
		want Reason
	}{
		"401":                      {reply{status: 401, body: []byte(`{"error":"bad key"}`)}, ReasonUpstreamStatus},
		"403 scope":                {reply{status: 403, body: []byte(`{"error":"make a key with the read scope"}`)}, ReasonUpstreamStatus},
		"404":                      {reply{status: 404}, ReasonUpstreamStatus},
		"429":                      {reply{status: 429}, ReasonUpstreamStatus},
		"500":                      {reply{status: 500}, ReasonUpstreamStatus},
		"201":                      {reply{status: 201, body: []byte(`{}`)}, ReasonUpstreamStatus},
		"204":                      {reply{status: 204}, ReasonUpstreamStatus},
		"302":                      {reply{status: 302, header: http.Header{"Location": {"http://evil.test/"}}}, ReasonUpstreamStatus},
		"oversized":                {ok200(big), ReasonUpstreamUnavailable},
		"length lie":               {reply{status: 200, body: []byte(`{}`), length: 100}, ReasonUpstreamUnavailable},
		"unknown length oversized": {reply{status: 200, body: big, length: -1}, ReasonUpstreamUnavailable},
		"html":                     {reply{status: 200, header: http.Header{"Content-Type": {"text/html"}}, body: encode(t, meBody(nil))}, ReasonUpstreamUnavailable},
		"no content type":          {reply{status: 200, header: http.Header{}, body: encode(t, meBody(nil))}, ReasonUpstreamUnavailable},
		"gzip":                     {reply{status: 200, header: http.Header{"Content-Type": {"application/json"}, "Content-Encoding": {"gzip"}}, body: encode(t, meBody(nil))}, ReasonUpstreamUnavailable},
		"transport error":          {reply{err: errTransport}, ReasonUpstreamUnavailable},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			res := evaluate(t, c.r)
			if res.Allowed() || res.Reason() != c.want {
				t.Fatalf("Allowed=%v Reason=%q, want denied %q", res.Allowed(), res.Reason(), c.want)
			}
		})
	}
}

func TestJSONContentTypeWithCharsetAccepted(t *testing.T) {
	res := evaluate(t, reply{status: 200, header: http.Header{"Content-Type": {"application/json; charset=utf-8"}}, body: encode(t, meBody(nil))})
	if !res.Allowed() {
		t.Fatalf("Reason=%q", res.Reason())
	}
}

func TestTimeoutAndCancel(t *testing.T) {
	rt := &fakeRT{next: routed(reply{block: true}, nil)}
	start := time.Now()
	res := newEval(t, rt, 50*time.Millisecond).Evaluate(context.Background())
	if res.Allowed() || res.Reason() != ReasonUpstreamTimeout {
		t.Fatalf("Reason=%q, want timeout", res.Reason())
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("probe not bounded by the client timeout")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rt2 := &fakeRT{next: routed(ok200(encode(t, meBody(nil))), nil)}
	res = newEval(t, rt2, time.Second).Evaluate(ctx)
	if res.Allowed() || res.Reason() != ReasonCanceled {
		t.Fatalf("Reason=%q, want canceled", res.Reason())
	}
}

func TestNilClientMisconfigured(t *testing.T) {
	var e *Evaluator
	if r := e.Evaluate(context.Background()); r.Allowed() || r.Reason() != ReasonMisconfigured {
		t.Fatalf("nil evaluator: %q", r.Reason())
	}
	if r := New(nil, writeKey()).Evaluate(context.Background()); r.Allowed() || r.Reason() != ReasonMisconfigured {
		t.Fatalf("nil client: %q", r.Reason())
	}
	var zero Result
	if zero.Allowed() || zero.Has(wantIDs[0]) || len(zero.IDs()) != 0 {
		t.Fatal("zero Result allows")
	}
}

func TestProbeRequestShape(t *testing.T) {
	rt := &fakeRT{next: routed(ok200(encode(t, meBody(nil))), nil)}
	if r := newEval(t, rt, time.Second).Evaluate(context.Background()); !r.Allowed() {
		t.Fatalf("Reason=%q", r.Reason())
	}
	want := []seenReq{
		{method: "GET", path: "/api/v1/auth/me", key: testKey},
		{method: "POST", path: "/api/v1/hidden", key: testWriteKey, body: "{}", contentType: "application/json"},
		{method: "POST", path: "/api/v1/titles", key: testWriteKey, body: "{}", contentType: "application/json"},
		{method: "POST", path: "/api/v1/asks", key: testWriteKey, body: "{}", contentType: "application/json"},
		{method: "PUT", path: "/api/v1/metadata/movie/0/follow", key: testWriteKey},
	}
	got := rt.requests()
	if len(got) != len(want) {
		t.Fatalf("requests = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("request %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestCachedForProcessLifetimeNoRetry(t *testing.T) {
	// First answer fails; a retry would see a good answer.
	good := encode(t, meBody(nil))
	rt := &fakeRT{next: func(_, _ string, n int) reply {
		if n == 1 {
			return reply{status: 503}
		}
		return routed(ok200(good), nil)("GET", ProbePath, n)
	}}
	e := newEval(t, rt, time.Second)
	first := e.Evaluate(context.Background())
	for i := 0; i < 5; i++ {
		if r := e.Evaluate(context.Background()); r.Reason() != first.Reason() || r.Allowed() {
			t.Fatalf("call %d: Reason=%q, want cached %q", i, r.Reason(), first.Reason())
		}
	}
	if first.Reason() != ReasonUpstreamStatus || rt.count() != 1 {
		t.Fatalf("Reason=%q requests=%d, want upstream_status and 1", first.Reason(), rt.count())
	}
}

func TestConcurrentEvaluateProbesOnce(t *testing.T) {
	rt := &fakeRT{next: routed(ok200(encode(t, meBody(nil))), nil), delay: 5 * time.Millisecond}
	e := newEval(t, rt, time.Second)
	var wg sync.WaitGroup
	results := make([]Result, 64)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = e.Evaluate(context.Background())
		}(i)
	}
	wg.Wait()
	if rt.count() != 1+len(gateProbes) {
		t.Fatalf("requests = %d, want one probe round", rt.count())
	}
	for i, r := range results {
		if !r.Allowed() || !slices.Equal(r.IDs(), wantIDs) {
			t.Fatalf("result %d: %q %v", i, r.Reason(), r.IDs())
		}
	}
}

func TestResultImmutable(t *testing.T) {
	rt := &fakeRT{next: routed(ok200(encode(t, meBody(nil))), nil)}
	e := newEval(t, rt, time.Second)
	r := e.Evaluate(context.Background())
	ids := r.IDs()
	ids[0] = "tampered"
	if r.IDs()[0] != wantIDs[0] || e.Evaluate(context.Background()).IDs()[0] != wantIDs[0] {
		t.Fatal("IDs exposes cached state")
	}
}

func TestReasonsStableAndTextFree(t *testing.T) {
	all := AllReasons()
	if len(all) == 0 {
		t.Fatal("AllReasons empty")
	}
	re := regexp.MustCompile(`\A[a-z][a-z_]{1,31}\z`)
	seen := map[Reason]bool{}
	for _, r := range all {
		if !re.MatchString(string(r)) || seen[r] {
			t.Fatalf("bad or duplicate reason %q", r)
		}
		seen[r] = true
	}
	// Every result the evaluator can give names a listed reason and carries no upstream
	// text or secret in any printed form.
	bodies := []reply{
		ok200(encode(t, meBody(nil))),
		ok200(encode(t, meBody(func(m map[string]any) { m["role"] = testName }))),
		ok200(encode(t, meBody(func(m map[string]any) { m["api_key_scope"] = []string{testCSRF} }))),
		ok200(encode(t, meBody(func(m map[string]any) { m[testCSRF] = 1 }))),
		{status: 403, body: []byte(`{"error":"` + testName + `"}`)},
		{err: errTransport},
	}
	for i, b := range bodies {
		res := evaluate(t, b)
		if !seen[res.Reason()] {
			t.Fatalf("body %d: reason %q not in AllReasons", i, res.Reason())
		}
		for _, s := range []string{fmt.Sprint(res), fmt.Sprintf("%#v", res), fmt.Sprintf("%+v", res)} {
			for _, secret := range []string{testKey, testCSRF, testName, "10.0.0.1", "refused"} {
				if strings.Contains(s, secret) {
					t.Fatalf("body %d: result prints %q", i, secret)
				}
			}
		}
	}
}

func TestNoGuessedHierarchy(t *testing.T) {
	// Every single scope and every proper subset of {read, write, admin} without all is denied.
	for _, scopes := range [][]string{
		{"read"}, {"write"}, {"admin"}, {"health_read"}, {"read", "write"}, {"read", "admin"}, {"write", "admin"},
		{"control", "mcp", "compat", "health_read"},
	} {
		res := evaluate(t, ok200(encode(t, meBody(func(m map[string]any) { m["api_key_scope"] = scopes }))))
		if res.Allowed() || res.Reason() != ReasonScopeInsufficient {
			t.Fatalf("scopes %v: %q", scopes, res.Reason())
		}
	}
	// An admin needs every permission explicitly; the admin role grants only "users".
	for i, perms := range [][]string{{}, {"ask"}, {"manage_library"}, {"approve", "settings", "save_files", "auto_approve"}} {
		res := evaluate(t, ok200(encode(t, meBody(func(m map[string]any) { m["role"] = "admin"; m["perms"] = perms }))))
		if res.Allowed() || res.Reason() != ReasonRoleInsufficient {
			t.Fatalf("admin perms case %s: %q", itoa(i), res.Reason())
		}
	}
}
