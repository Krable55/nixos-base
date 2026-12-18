package views

import "testing"

func libFuzzSeeds(f *testing.F) {
	movie := libItem("Movie", libA, "Film", "5", `,"RunTimeTicks":10,"ProviderIds":{"Tmdb":"1"},"Overview":"o","Genres":["g"]`)
	for _, s := range []string{libResumable(), libList(1, movie), libList(0), movie, libItem("Series", libA, "S", "0", ""),
		`null`, `[]`, `{"Items":[null,1,{}],"TotalRecordCount":1e400}`, `{"Items":[{"Type":"Movie","UserData":[]}],"TotalRecordCount":3}`,
		`{"Type":"Movie","Id":"` + libA + `","Name":"\u0000\ud800x","UserData":{"PlaybackPositionTicks":-0}}`} {
		f.Add([]byte(s))
	}
}

// FuzzLibrary: whatever the two list bodies are, the answer is ErrUnavailable or keeps the contract.
func FuzzLibrary(f *testing.F) {
	schema := libNewSchema(f)
	libFuzzSeeds(f)
	good := libList(3, libItem("Movie", libB, "B", "5", ""))
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, fake := range []*libFake{{recent: string(data), resumable: string(data)}, {recent: good, resumable: string(data)}} {
			_, body, err := Library(libUser(t), fake.load)
			if err == nil {
				libCheck(t, schema, body, "libraryResponse")
			} else if err != ErrUnavailable || fake.recent == good {
				t.Fatalf("%v", err)
			}
		}
	})
}

// FuzzLibraryItem: the same for the detail, which may also be gone.
func FuzzLibraryItem(f *testing.F) {
	schema := libNewSchema(f)
	libFuzzSeeds(f)
	f.Fuzz(func(t *testing.T, data []byte) {
		_, body, err := LibraryItem(libUser(t), libA, (&libFake{item: string(data)}).load)
		if err == nil {
			libCheck(t, schema, body, "libraryItemResponse")
		} else if err != ErrUnavailable && err != ErrGone {
			t.Fatalf("%v", err)
		}
	})
}
