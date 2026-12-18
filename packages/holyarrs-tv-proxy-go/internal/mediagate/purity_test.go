package mediagate

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// allowedImports is everything the package may use. The network is reached only through
// internal/upstream; there is no OS, environment, logging or formatting.
var allowedImports = []string{
	"context", "crypto/sha256", "encoding/json", "errors", "sync", "time", "unique",
	"holyarrs-tv-proxy-go/internal/upstream", "holyarrs-tv-proxy-go/internal/views",
}

// allowedTime is all of package time it may name: it never reads the clock or starts a timer.
var allowedTime = []string{"Duration", "Time", "Minute", "Second"}

func sources(t *testing.T) map[string]*ast.File {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*ast.File{}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		if out[name], err = parser.ParseFile(token.NewFileSet(), name, nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	if len(out) == 0 {
		t.Fatal("no source files")
	}
	return out
}

// Nothing is kept outside a Gate, and nothing is printed: the built-in print and println need no import.
func TestPackageIsPure(t *testing.T) {
	for name, file := range sources(t) {
		for _, d := range file.Decls {
			if gen, ok := d.(*ast.GenDecl); ok && gen.Tok == token.VAR {
				for _, s := range gen.Specs {
					for _, id := range s.(*ast.ValueSpec).Names {
						if id.Name != "states" {
							t.Errorf("%s has the package variable %s", name, id.Name)
						}
					}
				}
			}
		}
		for _, imp := range file.Imports {
			if path := strings.Trim(imp.Path.Value, `"`); imp.Name != nil || !slices.Contains(allowedImports, path) {
				t.Errorf("%s imports %s", name, path)
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && (id.Name == "print" || id.Name == "println") {
				t.Errorf("%s uses %s", name, id.Name)
			}
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" && !slices.Contains(allowedTime, sel.Sel.Name) {
					t.Errorf("%s uses time.%s", name, sel.Sel.Name)
				}
			}
			return true
		})
	}
}

// The exported surface is exact. There is no way to set a reading from outside.
func TestExportedSurface(t *testing.T) {
	want := []string{
		"Down", "Gate", "Gate.Current", "Gate.Key", "Gate.Refused", "Gate.Run", "IsProbe", "New", "Off", "Open",
		"Reading", "Reading.GoString", "Reading.Reason", "Reading.State", "Reading.String", "Reading.UserID",
		"Reason", "ReasonCanceled", "ReasonKeyChanged", "ReasonKeyRefused", "ReasonMalformed", "ReasonManyUsers",
		"ReasonNoKey", "ReasonNoMovies", "ReasonNoUser", "ReasonNotConfigured", "ReasonNotProbed", "ReasonOK",
		"ReasonRefused", "ReasonStatus", "ReasonTimeout", "ReasonUnavailable", "ReasonUserToken",
		"State", "State.String",
	}
	got := map[string]bool{}
	add := func(prefix string, id *ast.Ident) {
		if id.IsExported() {
			got[prefix+id.Name] = true
		}
	}
	for _, file := range sources(t) {
		for _, d := range file.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				prefix := ""
				if d.Recv != nil {
					typ := d.Recv.List[0].Type
					if star, ok := typ.(*ast.StarExpr); ok {
						typ = star.X
					}
					prefix = typ.(*ast.Ident).Name + "."
				}
				add(prefix, d.Name)
			case *ast.GenDecl:
				for _, s := range d.Specs {
					switch s := s.(type) {
					case *ast.TypeSpec:
						add("", s.Name)
						if st, ok := s.Type.(*ast.StructType); ok {
							for _, f := range st.Fields.List {
								for _, n := range f.Names {
									add(s.Name.Name+".", n)
								}
							}
						}
					case *ast.ValueSpec:
						for _, n := range s.Names {
							add("", n)
						}
					}
				}
			}
		}
	}
	if have := slices.Sorted(maps.Keys(got)); !slices.Equal(have, want) {
		t.Fatalf("exported\n%q\nwant\n%q", have, want)
	}
}

// Each declared Reason has a State, and only ReasonOK is Open.
func TestEveryReasonHasAState(t *testing.T) {
	declared := 0
	for _, file := range sources(t) {
		ast.Inspect(file, func(n ast.Node) bool {
			if v, ok := n.(*ast.ValueSpec); ok {
				if typ, ok := v.Type.(*ast.Ident); ok && typ.Name == "Reason" {
					declared += len(v.Names)
				}
			}
			return true
		})
	}
	if declared != len(states) {
		t.Errorf("%d reasons, %d with a state", declared, len(states))
	}
	for r, s := range states {
		if (s == Open) != (r == ReasonOK) {
			t.Errorf("%s is %v", r, s)
		}
	}
}
