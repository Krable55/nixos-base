package views

import "testing"

// FuzzPeopleParse must never panic and keeps the parser's bounds and allowlist, whatever the body.
func FuzzPeopleParse(f *testing.F) {
	for _, s := range []string{srchPeopleBody(3), `{"people":null}`, `{"people":[{"id":"1","name":"a@b.c"}]}`, `{"people":[{"id":"7","name":"Pat","note":"3 titles","profile":"/api/v1/artwork/c1.jpg"}]}`, `{"people":[1,null]}`, `[]`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, body string) {
		upstream, err := Decode([]byte(body))
		if err != nil {
			return
		}
		got, _ := PeopleLibrarySpec().Parse(upstream).(*PeopleResult)
		if got == nil {
			return
		}
		seen := map[string]bool{}
		if len(got.Entries) > PeopleCap {
			t.Fatalf("%d people", len(got.Entries))
		}
		for _, e := range got.Entries {
			if seen[e.ID] || !srchPersonID.MatchString(e.ID) || e.Person.Name == "" || e.Note != "" && !countNote.MatchString(e.Note) {
				t.Fatalf("bad entry %+v", e)
			}
			seen[e.ID] = true
			if e.Person.Portrait != "" && !srchLocalArt.MatchString(e.Person.Portrait) {
				t.Fatalf("portrait %q", e.Person.Portrait)
			}
		}
	})
}
