package hls

import (
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"testing"
)

func fixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".m3u8")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type goldenChoice struct {
	Width     int     `json:"width"`
	Height    int     `json:"height"`
	Bandwidth int     `json:"bandwidth"`
	Codecs    string  `json:"codecs"`
	Video     string  `json:"video"`
	AudioURI  *string `json:"audio_uri"`
}

type golden struct {
	Masters []struct {
		Hex    string        `json:"hex"`
		Choice *goldenChoice `json:"choice"`
		Master string        `json:"master"`
	} `json:"masters"`
	Resolve []struct {
		Base string `json:"base"`
		Ref  string `json:"ref"`
		OK   bool   `json:"ok"`
		Path string `json:"path"`
	} `json:"resolve"`
	Media []struct {
		Hex      string   `json:"hex"`
		Path     string   `json:"path"`
		Track    string   `json:"track"`
		OK       bool     `json:"ok"`
		Reason   string   `json:"reason"`
		Text     string   `json:"text"`
		Segments []string `json:"segments"`
		Init     *string  `json:"init"`
	} `json:"media"`
}

func loadGolden(t testing.TB) golden {
	t.Helper()
	f, err := os.Open("testdata/golden.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	var g golden
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

func unhex(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func describe(c Choice) string {
	return fmt.Sprintf("%dx%d bw=%d codecs=%q video=%q audio=%q/%v", c.Width, c.Height, c.Bandwidth, c.Codecs, c.Video, c.AudioURI, c.SeparateAudio)
}
