package contract

import (
	"reflect"
	"strings"
	"testing"
)

type page struct {
	Items []string `json:"items"`
}

func itemsOf(n int) page {
	items := make([]string, n)
	for i := range items {
		items[i] = strings.Repeat("x", 8) // each encodes as 10 bytes plus a comma
	}
	return page{items}
}

// {"items":[...]}: 12 bytes of frame, 10 per item, 1 per comma.
func sizeOf(n int) int { return 12 + 10*n + max(n-1, 0) }

func TestFitKeepsAnAnswerThatFits(t *testing.T) {
	full := itemsOf(10)
	calls := 0
	got, body, err := Fit(1000, full, 9, func(int) page { calls++; return page{} })
	if err != nil || !reflect.DeepEqual(got, full) || calls != 0 || len(body) != sizeOf(10) {
		t.Errorf("Fit = %v, %d bytes, %d trims, %v", got, len(body), calls, err)
	}
}

func TestFitFindsTheMostItemsWithinTheLimit(t *testing.T) {
	full := itemsOf(20)
	for want := 1; want <= 19; want++ {
		limit := sizeOf(want) // exactly fits `want` items, not want+1
		got, body, err := Fit(limit, full, 19, itemsOf)
		if err != nil || len(got.Items) != want || len(body) != sizeOf(want) || len(body) > limit {
			t.Errorf("limit %d: kept %d items, %d bytes, %v; want %d", limit, len(got.Items), len(body), err, want)
		}
	}
}

func TestFitNeverGoesBelowOneItem(t *testing.T) {
	got, body, err := Fit(5, itemsOf(20), 19, itemsOf)
	if err != nil || len(got.Items) != 1 || len(body) != sizeOf(1) {
		t.Errorf("Fit = %d items, %d bytes, %v; want one item even over the limit", len(got.Items), len(body), err)
	}
}

func TestFitIsLogarithmic(t *testing.T) {
	calls := 0
	trim := func(n int) page { calls++; return itemsOf(n) }
	Fit(sizeOf(500), itemsOf(1000), 999, trim)
	if calls > 11 {
		t.Errorf("%d trims for 999 candidates", calls)
	}
}

func TestOrderedKeepsFirstSeenOrderAndFirstValue(t *testing.T) {
	var o Ordered[string]
	for _, p := range [][2]string{{"b", "1"}, {"a", "2"}, {"b", "3"}, {"c", "4"}, {"a", "5"}} {
		added := o.Add(p[0], p[1])
		if added != (p[1] == "1" || p[1] == "2" || p[1] == "4") {
			t.Errorf("Add(%q) = %v", p[0], added)
		}
	}
	if got := o.Items(); !reflect.DeepEqual(got, []string{"1", "2", "4"}) {
		t.Errorf("Items = %v", got)
	}
	if o.Len() != 3 || !o.Has("c") || o.Has("d") {
		t.Errorf("Len/Has wrong")
	}
	items := o.Items()
	items[0] = "mutated"
	if o.Items()[0] != "1" {
		t.Errorf("Items must be a copy")
	}
	var empty Ordered[int]
	if body, _ := Encode(empty.Items()); string(body) != "[]" {
		t.Errorf("an empty ordered array encodes as [], got %s", body)
	}
}
