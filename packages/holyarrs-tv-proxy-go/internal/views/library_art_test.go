package views

import (
	"strings"
	"testing"
)

const libC = "c0ffee00c0ffee00c0ffee00c0ffee00"

// Art paths name the movie's own id and a tag /img/l/ serves: the poster from the primary image tag at
// w342, the backdrop from the first backdrop tag at w1280. A tag the route could not carry is left out
// alone, as every invalid optional field is.
func TestLibraryArt(t *testing.T) {
	good := `,"ImageTags":{"Primary":"a1B2_c-3","Logo":"zz"},"BackdropImageTags":["bk_1","bk_2"]`
	bad := `,"ImageTags":{"Primary":"has space"},"BackdropImageTags":[""]`
	odd := `,"ImageTags":{"Primary":7,"Backdrop":"b1"},"BackdropImageTags":"bk"`
	long := `,"ImageTags":{"Primary":"` + strings.Repeat("a", 65) + `"},"BackdropImageTags":["` + strings.Repeat("b", 64) + `"]`
	f := &libFake{
		resumable: libList(1, libItem("Movie", libA, "A", "5", good)),
		recent: libList(3, libItem("Movie", libB, "B", "0", bad), libItem("Movie", libC, "C", "0", long),
			libItem("Movie", libA, "A", "5", good)),
	}
	_, body := libAnswer(t, f)
	posterA := `"poster":"/img/l/w342/` + libA + `/a1B2_c-3","backdrop":"/img/l/w1280/` + libA + `/bk_1"`
	if strings.Count(body, posterA) != 2 {
		t.Errorf("movie A's art is not in both rows: %s", body)
	}
	if !strings.Contains(body, `"title":"B","resume_ticks":0,"played":false}`) {
		t.Errorf("movie B has art from bad tags: %s", body)
	}
	if !strings.Contains(body, `"title":"C","resume_ticks":0,"played":false,"backdrop":"/img/l/w1280/`+libC+`/`+strings.Repeat("b", 64)+`"}`) {
		t.Errorf("movie C: want only the 64-character backdrop tag: %s", body)
	}

	for extra, want := range map[string]string{
		good: posterA + `}`,
		bad:  `"played":false}`,
		odd:  `"played":false}`,
	} {
		_, out, err := LibraryItem(libUser(t), libA, (&libFake{item: libItem("Movie", libA, "A", "5", extra)}).load)
		if err != nil {
			t.Fatal(err)
		}
		libCheck(t, libNewSchema(t), out, "libraryItemResponse")
		if !strings.Contains(string(out), want) {
			t.Errorf("detail with %s: want %s in %s", extra, want, out)
		}
	}
}
