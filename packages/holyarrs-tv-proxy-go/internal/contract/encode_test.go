package contract

import (
	"strings"
	"testing"
)

func TestEncodeIsCompactSemanticJSON(t *testing.T) {
	v := map[string]any{
		"b": []int{3, 1, 2},
		"a": "<&>é☃\U0001F600",
		"c": map[string]any{"z": nil, "y": true},
	}
	want := `{"a":"<&>` + "é☃\U0001F600" + `","b":[3,1,2],"c":{"y":true,"z":null}}`
	for i := 0; i < 20; i++ { // map order must never leak
		got, err := Encode(v)
		if err != nil || string(got) != want {
			t.Fatalf("Encode = %s, %v; want %s", got, err, want)
		}
	}
}

func TestEncodeReportsUnencodableValues(t *testing.T) {
	if _, err := Encode(map[string]any{"f": func() {}}); err == nil {
		t.Errorf("a function must not encode")
	}
}

func TestSizeIsTheActualEncodedByteLength(t *testing.T) {
	cases := []any{
		map[string]any{},
		map[string]any{"title": "café"},       // 2-byte rune
		map[string]any{"title": "☃"},          // 3-byte rune
		map[string]any{"title": "\U0001F600"}, // 4-byte rune: 2 UTF-16 units, 4 bytes
		map[string]any{"title": strings.Repeat("x", 1000)},
	}
	for _, v := range cases {
		body, _ := Encode(v)
		n, err := Size(v)
		if err != nil || n != len(body) {
			t.Errorf("Size(%v) = %d, %v; want %d", v, n, err, len(body))
		}
	}
	if _, err := Size(func() {}); err == nil {
		t.Errorf("Size of an unencodable value must fail")
	}
}

func TestFitsIsInclusiveAtTheLimit(t *testing.T) {
	v := map[string]any{"k": "vvvv"} // {"k":"vvvv"} is 12 bytes
	for limit, want := range map[int]bool{11: false, 12: true, 13: true, 0: false} {
		if got, err := Fits(v, limit); err != nil || got != want {
			t.Errorf("Fits(limit %d) = %v, %v; want %v", limit, got, err, want)
		}
	}
}
