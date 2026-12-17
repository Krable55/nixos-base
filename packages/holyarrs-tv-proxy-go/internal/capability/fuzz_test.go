package capability

import (
	"encoding/json"
	"slices"
	"testing"
)

// FuzzMeGate: any /auth/me body yields a listed reason, and the cheap gate passes only a body
// that independently satisfies the 7e27952 role rules (and the scope rules when a scope is sent).
func FuzzMeGate(f *testing.F) {
	f.Add(encode(f, meBody(nil)))
	f.Add(encode(f, meBody(func(m map[string]any) { m["api_key_scope"] = []string{"all"} })))
	f.Add(encode(f, meBody(func(m map[string]any) { m["role"] = "admin"; m["perms"] = []string{"ask", "manage_library"} })))
	f.Add([]byte(`{"role":"owner"}`))
	f.Add([]byte(`[]`))
	reasons := map[Reason]bool{}
	for _, r := range AllReasons() {
		reasons[r] = true
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		got := meGate(body)
		if !reasons[got] {
			t.Fatalf("unlisted reason %q", got)
		}
		if got != ReasonOK {
			return
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(body, &m) != nil {
			t.Fatal("passed a non-object")
		}
		var via, role string
		var perms []string
		var mtf bool
		if json.Unmarshal(m["via"], &via) != nil || via != "api_key" ||
			json.Unmarshal(m["role"], &role) != nil ||
			json.Unmarshal(m["perms"], &perms) != nil ||
			json.Unmarshal(m["must_two_factor"], &mtf) != nil || mtf {
			t.Fatal("passed without valid via/role/perms/two-factor")
		}
		if !(role == "owner" || (role == "admin" && slices.Contains(perms, "ask") && slices.Contains(perms, "manage_library"))) {
			t.Fatalf("passed role=%q perms=%v", role, perms)
		}
		if raw, sent := m["api_key_scope"]; sent {
			var scopes []string
			if json.Unmarshal(raw, &scopes) != nil {
				t.Fatal("passed a malformed scope")
			}
			if !slices.Contains(scopes, "all") && !(slices.Contains(scopes, "read") && slices.Contains(scopes, "write") && slices.Contains(scopes, "admin")) {
				t.Fatalf("passed scopes %v", scopes)
			}
		}
		if _, off := m["source_off"]; off {
			t.Fatal("passed source_off")
		}
	})
}
