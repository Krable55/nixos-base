package token

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const hlsSecret = "HLSPRIVATEPATH"

// secrets returns every private value of an issued entry.
func secretsOf(e Entry) []string {
	return []string{e.Token(), mp4, "SECRETQUERY", "googlevideo", hlsSecret}
}

func issued(t *testing.T) (*Table, Entry) {
	c := newClock()
	tb := newTable(t, c)
	e, _, err := tb.Hold(tb.Ticket(), movie, Source{URL: mp4, Audio: true, Expires: far(c), HLS: hlsSecret})
	if err != nil {
		t.Fatal(err)
	}
	return tb, e
}

type holder struct {
	private Entry // unexported field: fmt cannot call its methods
	Public  Entry
	Ptr     *Entry
}

func TestNothingPrintsAnEntrysPrivateMaterial(t *testing.T) {
	tb, e := issued(t)
	src := Source{URL: mp4, Expires: time.Unix(1, 0), HLS: hlsSecret}
	values := map[string]any{
		"entry": e, "ptr": &e, "slice": []Entry{e}, "map": map[string]Entry{"k": e},
		"holder": holder{private: e, Public: e, Ptr: &e}, "holderptr": &holder{private: e, Public: e, Ptr: &e},
		"source": src, "sourceptr": &src, "table": tb,
		"any": any(e), "iface": []any{e, &e},
	}
	verbs := []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d", "%T%v", "%10.3v"}
	for name, v := range values {
		for _, verb := range verbs {
			out := fmt.Sprintf(verb, v)
			for _, s := range secretsOf(e) {
				if strings.Contains(out, s) {
					t.Errorf("%s with %s leaked %q: %s", name, verb, s, out)
				}
			}
		}
		for _, out := range []string{fmt.Sprint(v), fmt.Sprintln(v)} {
			for _, s := range secretsOf(e) {
				if strings.Contains(out, s) {
					t.Errorf("%s Print leaked %q: %s", name, s, out)
				}
			}
		}
	}
}

func TestNoEncoderOrLoggerRevealsAnEntry(t *testing.T) {
	_, e := issued(t)
	var all []string
	j, err := json.Marshal(map[string]any{"e": e, "p": &e, "l": []Entry{e}})
	if err != nil {
		t.Fatal(err)
	}
	all = append(all, string(j))
	var text, js bytes.Buffer
	slog.New(slog.NewTextHandler(&text, nil)).Info("m", "entry", e, "ptr", &e)
	slog.New(slog.NewJSONHandler(&js, nil)).Info("m", "entry", e, slog.Any("grp", holder{Public: e}))
	all = append(all, text.String(), js.String())
	for _, out := range all {
		for _, s := range secretsOf(e) {
			if strings.Contains(out, s) {
				t.Errorf("encoder/logger leaked %q: %s", s, out)
			}
		}
	}
}

func TestErrorsCarryNothingFromTheRequest(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	_, _, err404 := tb.Hold(0, "TITLEPRIVATE", Source{URL: mp4, Expires: c.Wall()})
	tb.Ticket()
	hold(t, tb, c, "x", mp4)
	_, _, err503 := tb.Hold(0, "TITLEPRIVATE", Source{URL: mp4, Expires: far(c)})
	tb.Close()
	_, _, errClosed := tb.Hold(9, "TITLEPRIVATE", Source{URL: mp4, Expires: far(c)})
	for _, err := range []error{err404, err503, errClosed, ErrEntropy} {
		if err == nil {
			t.Fatal("expected an error")
		}
		for _, out := range []string{err.Error(), fmt.Sprintf("%v|%+v|%#v|%q", err, err, err, err)} {
			for _, s := range []string{"TITLEPRIVATE", "SECRETQUERY", "googlevideo", mp4} {
				if strings.Contains(out, s) {
					t.Errorf("error %q leaked %q", out, s)
				}
			}
		}
	}
	if !errors.Is(errClosed, ErrClosed) {
		t.Fatalf("errClosed = %v", errClosed)
	}
}

func TestDifferentTokensAreIndependentOfTheirMaterial(t *testing.T) {
	c := newClock()
	a, b := newTable(t, c), newTable(t, c)
	ea, _, _ := a.Hold(0, movie, Source{URL: "https://a.googlevideo.com/1", Expires: far(c)})
	eb, _, _ := b.Hold(0, show, Source{URL: "https://zzz.googlevideo.com/2?x=y", Expires: far(c)})
	if ea.Token() != eb.Token() { // same deterministic reader position, different material
		t.Fatal("token depends on title or URL")
	}
}

// Production code must stay pure: no goroutines, no real clocks, no OS, network or loggers.
func TestProductionSourceIsPure(t *testing.T) {
	allowedImports := map[string]bool{
		"crypto/rand": true, "crypto/subtle": true, "encoding/base64": true, "errors": true,
		"fmt": true, "io": true, "log/slog": true, "sync": true, "time": true,
	}
	bannedTime := map[string]bool{"Now": true, "Since": true, "Until": true, "After": true, "AfterFunc": true,
		"NewTimer": true, "NewTicker": true, "Tick": true, "Sleep": true}
	files, _ := filepath.Glob("*.go")
	scanned := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		scanned++
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !allowedImports[p] {
				t.Errorf("%s imports %s", name, p)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.GoStmt:
				t.Errorf("%s starts a goroutine", name)
			case *ast.SelectorExpr:
				if id, ok := n.X.(*ast.Ident); ok && id.Name == "time" && bannedTime[n.Sel.Name] {
					t.Errorf("%s uses time.%s", name, n.Sel.Name)
				}
			}
			return true
		})
	}
	if scanned == 0 {
		t.Fatal("scanned no production files")
	}
}
