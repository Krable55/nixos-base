package hls

import (
	"errors"
	"strings"
	"testing"
)

const (
	tok    = "TTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTT"
	root   = "/api/v1/trailer/stream/" + tok + "/"
	master = root + "manifest.m3u8"
)

func TestH4OnlyPlainReferencesInsideTheStream(t *testing.T) {
	if got, err := Resolve(master, "seg/6", tok); err != nil || got != root+"seg/6" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, bad := range []string{"../x", "seg/../../other/1", "/abs", "https://r1.googlevideo.com/v", "//h/x", "a?b", "a#b",
		"a\\b", "%2e%2e/x", "a b", "a@b", "", ".", "..", "seg//6", "seg/6/", strings.Repeat("x", 513),
		"/api/v1/trailer/stream/" + strings.Repeat("U", 32) + "/x", "seg/é", "seg/6\n", "a:b", "a;b", "a%2e", "a\x00b", "a\tb"} {
		var r *Refused
		if got, err := Resolve(master, bad, tok); !errors.As(err, &r) || got != "" {
			t.Errorf("%q = %q, %v", bad, got, err)
		}
	}
	if _, err := Resolve(master, strings.Repeat("x", 512), tok); err != nil {
		t.Errorf("512 bytes refused: %v", err)
	}
}

func TestH5ReferencesResolveAgainstTheContainingPlaylist(t *testing.T) {
	for _, c := range []struct{ base, ref, want string }{
		{master, "seg/48", root + "seg/48"},
		{root + "seg/48", "60", root + "seg/60"},
		{root + "seg/6", "0", root + "seg/0"},
		{root + "seg/6", "./1.ts", root + "seg/1.ts"},
		{root + "seg/6", "../init.mp4", root + "init.mp4"},
		{master, root + "seg/7", root + "seg/7"},
	} {
		if got, err := Resolve(c.base, c.ref, tok); err != nil || got != c.want {
			t.Errorf("%q + %q = %q, %v; want %q", c.base, c.ref, got, err, c.want)
		}
	}
}

func TestResolveRefusesBasesAndTokensOutsideTheStream(t *testing.T) {
	for _, base := range []string{"", "/", "x", "api/v1/trailer/stream/" + tok + "/x", "//api/v1/trailer/stream/" + tok + "/x",
		"/api/v1/trailer/stream/" + strings.Repeat("U", 32) + "/x", "/other/" + tok + "/x", "/../" + tok + "/x"} {
		if got, err := Resolve(base, "seg/1", tok); err == nil {
			t.Errorf("base %q resolved to %q", base, got)
		}
	}
	for _, bad := range []string{"", "../x", "a/b", "a b", "a?", strings.Repeat("a", 129), "té", ".."} {
		if got, err := Resolve(master, "seg/1", bad); err == nil {
			t.Errorf("tok %q resolved to %q", bad, got)
		}
	}
}

func TestResolveNeverEscapesTheStream(t *testing.T) {
	for _, ref := range []string{"..", "../", "../../x", "seg/../..", "seg/../../x", "./..", "a/../../b", "../" + tok + "/x"} {
		got, err := Resolve(master, ref, tok)
		if err == nil && !strings.HasPrefix(got, root) {
			t.Errorf("%q escaped to %q", ref, got)
		}
	}
}

func TestGoldenResolve(t *testing.T) {
	ok := 0
	for _, c := range loadGolden(t).Resolve {
		got, err := Resolve(c.Base, c.Ref, tok)
		if (err == nil) != c.OK {
			// Stricter than Python: a base that is not an absolute single-slash path is refused up front.
			if err != nil && c.OK {
				t.Errorf("%q + %q refused (%v); python resolves to %q", c.Base, c.Ref, err, c.Path)
			} else {
				t.Errorf("%q + %q resolved to %q; python refuses", c.Base, c.Ref, got)
			}
			continue
		}
		if err == nil {
			ok++
			if got != c.Path {
				t.Errorf("%q + %q = %q; python %q", c.Base, c.Ref, got, c.Path)
			}
		}
	}
	if ok < 100 {
		t.Errorf("only %d resolved cases", ok)
	}
}

// A relative reference inherits its directory from base, so base is held to
// the reference alphabet too: no space, escape, query or control byte.
func TestResolveRefusesBaseOutsideTheReferenceAlphabet(t *testing.T) {
	for _, dir := range []string{" ", "a b", "a%2e", "a?b", "a#b", "a\\b", "a@b", "a\nb", "a\x00b", "aé", "a:b", "a;b"} {
		base := root + dir + "/x"
		if got, err := Resolve(base, "seg/1", tok); err == nil {
			t.Errorf("base %q resolved to %q", base, got)
		}
	}
	if got, err := Resolve(root+"a/b/x", "00..", tok); err != nil || got != root+"a/b/00.." {
		t.Errorf("a name that merely contains dots: %q, %v", got, err)
	}
	// An absolute reference never reads the base.
	if got, err := Resolve("junk with spaces", root+"seg/7", tok); err != nil || got != root+"seg/7" {
		t.Errorf("absolute reference: %q, %v", got, err)
	}
}
