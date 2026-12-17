package views

import (
	"encoding/json"
	"testing"
)

func encoded(t testing.TB, v any) string {
	t.Helper()
	body, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestTitleEncodesOnlyPresentFieldsAndKeepsRequiredZeroValues(t *testing.T) {
	bare := Title{Title: "A", Kind: "movie"}
	if got := encoded(t, bare); got != `{"title":"A","kind":"movie","summary":""}` {
		t.Errorf("bare = %s", got)
	}
	no := false
	full := Title{Title: "A", Kind: "show", Summary: "S", Year: 2020, Genres: []string{"Drama"}, Poster: "/img/t/w342/p.jpg",
		Backdrop: "/img/t/w1280/b.jpg", CardArt: "/img/t/w780/c.jpg", CardLogo: "/img/t/w500/l.png", ArtHasTitle: &no,
		Mark: "available", Trailer: true}
	want := `{"title":"A","kind":"show","summary":"S","year":2020,"genres":["Drama"],"poster":"/img/t/w342/p.jpg",` +
		`"backdrop":"/img/t/w1280/b.jpg","card_art":"/img/t/w780/c.jpg","card_logo":"/img/t/w500/l.png",` +
		`"art_has_title":false,"mark":"available","trailer":true}`
	if got := encoded(t, full); got != want {
		t.Errorf("full = %s", got)
	}
}

func TestRefFlattensExtraAndKeepsTheFreshStrip(t *testing.T) {
	cases := []struct {
		ref  Ref
		want string
	}{
		{Ref{ID: "movie:1"}, `{"id":"movie:1"}`},
		{Ref{ID: "show:2", Extra: Extra{Fresh: &Fresh{Kind: "new_season", Text: "S2"}}}, `{"id":"show:2","fresh":{"kind":"new_season","text":"S2"}}`},
		{Ref{ID: "show:2", Extra: Extra{Badge: "New season", Rank: 3}}, `{"id":"show:2","badge":"New season","rank":3}`},
	}
	for _, c := range cases {
		if got := encoded(t, c.ref); got != c.want {
			t.Errorf("ref = %s, want %s", got, c.want)
		}
	}
}

func TestReferenceRecordsOnceAndLaterCopiesFillOnlyWhatTheFirstLacked(t *testing.T) {
	titles := Titles{}
	no, yes := false, true
	first := Title{Title: "First", Kind: "movie", Poster: "/img/t/w342/a.jpg"}
	later := Title{Title: "Later", Kind: "movie", Summary: "Plot", Year: 2001, Genres: []string{"Drama"},
		Poster: "/img/t/w342/other.jpg", Backdrop: "/img/t/w1280/b.jpg", CardArt: "/img/t/w780/c.jpg", ArtHasTitle: &yes,
		Mark: "available", Trailer: true}
	ref := titles.Reference("movie:1", first, Extra{Rank: 2})
	if ref.ID != "movie:1" || ref.Rank != 2 {
		t.Errorf("ref = %#v", ref)
	}
	titles.Reference("movie:1", later, Extra{})
	got := titles["movie:1"]
	want := Title{Title: "First", Kind: "movie", Summary: "Plot", Year: 2001, Genres: []string{"Drama"},
		Poster: "/img/t/w342/a.jpg", Backdrop: "/img/t/w1280/b.jpg", CardArt: "/img/t/w780/c.jpg", ArtHasTitle: &yes,
		Mark: "available", Trailer: true}
	if encoded(t, got) != encoded(t, want) {
		t.Errorf("merged = %s\nwant    = %s", encoded(t, got), encoded(t, want))
	}
	// A third copy changes nothing, including an existing false that a true could replace.
	held := Title{Title: "H", Kind: "show", CardArt: "/img/t/w780/h.jpg", ArtHasTitle: &no, Summary: "kept"}
	titles.Reference("show:2", held, Extra{})
	titles.Reference("show:2", Title{Title: "X", Kind: "show", Summary: "new", CardArt: "/img/t/w780/x.jpg", ArtHasTitle: &yes}, Extra{})
	if h := titles["show:2"]; h.Summary != "kept" || h.CardArt != "/img/t/w780/h.jpg" || *h.ArtHasTitle {
		t.Errorf("held changed: %s", encoded(t, h))
	}
}

func TestReferenceDoesNotShareGenreSlicesWithTheCaller(t *testing.T) {
	titles := Titles{}
	genres := []string{"A"}
	titles.Reference("movie:1", Title{Title: "T", Kind: "movie", Genres: genres}, Extra{})
	genres[0] = "mutated"
	if titles["movie:1"].Genres[0] != "A" {
		t.Error("stored title aliases the caller's genres")
	}
}

func TestRowAndServiceEncoding(t *testing.T) {
	row := Row{ID: "trending", RowMeta: RowMeta{Type: "trending", Layout: "wide", Heading: "Trending"}, Items: []Ref{}}
	if got := encoded(t, row); got != `{"id":"trending","type":"trending","layout":"wide","heading":"Trending","items":[]}` {
		t.Errorf("row = %s", got)
	}
	ranked := RowMeta{Layout: "ranked", Subtitle: "Trending now on Netflix", Service: &Service{ID: "8", Name: "Netflix"}, Attribution: "Credit"}
	row = Row{ID: "svc", RowMeta: RowMeta{Type: "top_services", Layout: "wide", Heading: "Top"}, Items: []Ref{{ID: "a"}}}
	row.RowMeta = row.RowMeta.With(ranked)
	want := `{"id":"svc","type":"top_services","layout":"ranked","heading":"Top","subtitle":"Trending now on Netflix",` +
		`"service":{"id":8,"name":"Netflix"},"attribution":"Credit","items":[{"id":"a"}]}`
	if got := encoded(t, row); got != want {
		t.Errorf("row = %s", got)
	}
}

func TestStripTileEncoding(t *testing.T) {
	tile := StripTile{ID: "genre:drama", Kicker: "Genre", Label: "Drama"}
	if got := encoded(t, tile); got != `{"id":"genre:drama","kicker":"Genre","label":"Drama"}` {
		t.Errorf("tile = %s", got)
	}
	tile.Art, tile.To = "/img/t/w780/a.jpg", &Target{Type: "all", Genre: 5}
	if got := encoded(t, tile); got != `{"id":"genre:drama","kicker":"Genre","label":"Drama","art":"/img/t/w780/a.jpg","to":{"type":"all","genre":5}}` {
		t.Errorf("tile = %s", got)
	}
}
