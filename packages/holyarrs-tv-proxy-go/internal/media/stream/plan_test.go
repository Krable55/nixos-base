package stream

import (
	"reflect"
	"testing"
)

func TestPlanHeadersMatchPythonHeadOrder(t *testing.T) {
	h := head{status: 206, ctype: "video/webm", length: 7, contentRange: "bytes 0-6/9", acceptRanges: "bytes"}
	p := newPlan(h, "video/mp4")
	want := Plan{Status: 206, ContentType: "video/mp4", Length: 7, ContentRange: "bytes 0-6/9",
		AcceptRanges: "bytes", Mode: Known}
	if p != want {
		t.Fatalf("plan %+v", p)
	}
	got := p.Header()
	wantHeader := [][2]string{{"Content-Type", "video/mp4"}, {"Content-Length", "7"},
		{"Content-Range", "bytes 0-6/9"}, {"Accept-Ranges", "bytes"},
		{"Cache-Control", "no-store"}, {"X-Content-Type-Options", "nosniff"}}
	if !reflect.DeepEqual(got, wantHeader) {
		t.Fatalf("header %q", got)
	}
}

func TestPlanUnknownLengthIsCloseDelimitedWithoutContentLength(t *testing.T) {
	p := newPlan(head{status: 200, ctype: untyped, length: -1}, "audio/aac")
	if p.Mode != CloseDelimited || p.Length != -1 {
		t.Fatalf("plan %+v", p)
	}
	want := [][2]string{{"Content-Type", "audio/aac"}, {"Cache-Control", "no-store"}, {"X-Content-Type-Options", "nosniff"}}
	if got := p.Header(); !reflect.DeepEqual(got, want) {
		t.Fatalf("header %q", got)
	}
}

func TestPlanZeroLengthIsKnown(t *testing.T) {
	p := newPlan(head{status: 200, ctype: "video/mp4", length: 0}, "video/mp4")
	if p.Mode != Known {
		t.Fatalf("plan %+v", p)
	}
	if got := p.Header(); got[1] != [2]string{"Content-Length", "0"} {
		t.Fatalf("header %q", got)
	}
	big := newPlan(head{status: 200, length: 64 << 20}, "video/mp4").Header()
	if big[1] != [2]string{"Content-Length", "67108864"} {
		t.Fatalf("header %q", big)
	}
}

func TestZeroPlanHasNoMode(t *testing.T) {
	if (Plan{}).Mode == Known || (Plan{}).Mode == CloseDelimited || Known == CloseDelimited {
		t.Fatal("zero Mode must not be a mode")
	}
}
