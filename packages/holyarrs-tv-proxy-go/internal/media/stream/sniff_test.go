package stream

import "testing"

var (
	box = append([]byte("\x00\x00\x00\x18ftypiso5"), repeat('m', 50)...)
	ts  = append([]byte("G@\x00\x10"), repeat(0xff, 184)...)
	aac = append([]byte("\xff\xf1\x50\x80"), repeat('a', 20)...)
)

func TestSegmentTypeMappingFromPythonH13(t *testing.T) {
	good := []struct {
		kind     Kind
		upstream string
		first    []byte
		want     string
	}{
		{Video, "video/mp2t", ts, "video/mp2t"}, {Video, "video/mp4", box, "video/mp4"},
		{Video, "video/iso.segment", box, "video/mp4"}, {Video, untyped, box, "video/mp4"},
		{Audio, "audio/mp4", box, "audio/mp4"}, {Audio, "video/mp4", box, "audio/mp4"},
		{Audio, "audio/aac", aac, "audio/aac"}, {Audio, "video/mp2t", ts, "audio/mp2t"},
		{Audio, untyped, ts, "audio/mp2t"}, {Audio, untyped, append([]byte("\xff\xf1"), repeat('a', 20)...), "audio/aac"},
		{Audio, untyped, box, "audio/mp4"}, {Audio, "video/iso.segment", nil, "audio/mp4"},
		{Video, untyped, []byte("G"), "video/mp2t"}, {Video, untyped, []byte("....styp"), "video/mp4"},
		{Video, untyped, []byte("....moof"), "video/mp4"}, {Audio, untyped, []byte("ID3\x04"), "audio/aac"},
		{Audio, untyped, []byte("\xff\xf0"), "audio/aac"}, {Audio, untyped, []byte("\xff\xf9"), "audio/aac"},
		{Video, "video/mp2t", nil, "video/mp2t"},
	}
	for _, c := range good {
		got, ok := segmentType(c.kind, head{status: 200, ctype: c.upstream}, c.first)
		if !ok || got != c.want {
			t.Errorf("%v %s %q: %q %v", c.kind, c.upstream, c.first, got, ok)
		}
	}
	bad := []struct {
		kind     Kind
		upstream string
		first    []byte
	}{
		{Video, "text/html", ts}, {Video, "audio/aac", aac}, {Video, "audio/mp4", box},
		{Video, "application/vnd.apple.mpegurl", ts}, {Video, untyped, aac}, {Video, untyped, []byte("<html>nothing")},
		{Audio, untyped, nil}, {Audio, "application/json", aac}, {Video, untyped, []byte("ID3\x04")},
		{Audio, untyped, []byte("\xff")}, {Audio, untyped, []byte("\xff\xf2")}, {Audio, untyped, []byte("\xfe\xf1")},
		{Audio, untyped, []byte("ID")}, {Video, untyped, []byte("...ftyp")}, {Video, untyped, []byte("xxxxxftyp")},
		{MP4, "video/mp4", box},
	}
	for _, c := range bad {
		if got, ok := segmentType(c.kind, head{status: 200, ctype: c.upstream}, c.first); ok {
			t.Errorf("%v %s %q: %q", c.kind, c.upstream, c.first, got)
		}
	}
}

func TestALaterPartOfAnUntypedSegmentCannotBeIdentified(t *testing.T) {
	for _, r := range []string{"bytes 100-199/404", "", "bytes 0-", "Bytes 0-99/404", " bytes 0-99/404"} {
		h := head{status: 206, ctype: untyped, contentRange: r}
		got, ok := segmentType(Video, h, ts)
		want := r == "bytes 0-"
		if ok != want {
			t.Errorf("%q: %q %v", r, got, ok)
		}
	}
	h := head{status: 206, ctype: untyped, contentRange: "bytes 0-99/404"}
	if got, ok := segmentType(Video, h, ts); !ok || got != "video/mp2t" {
		t.Errorf("first part: %q %v", got, ok)
	}
	h = head{status: 206, ctype: "video/mp2t", contentRange: "bytes 100-199/404"}
	if got, ok := segmentType(Video, h, ts); !ok || got != "video/mp2t" {
		t.Errorf("typed later part: %q %v", got, ok)
	}
	h = head{status: 200, ctype: untyped, contentRange: "bytes 100-199/404"}
	if got, ok := segmentType(Video, h, ts); !ok || got != "video/mp2t" {
		t.Errorf("200 ignores Content-Range: %q %v", got, ok)
	}
}
