package capability

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// The package reaches the network only through internal/upstream: no direct network, OS,
// environment, logging or wall-clock access.
var forbiddenImports = map[string]bool{
	"net": true, "net/http": true, "net/url": true, "os": true, "os/exec": true, "os/signal": true,
	"io/ioutil": true, "io/fs": true, "path/filepath": true, "syscall": true, "plugin": true, "unsafe": true,
	"crypto/rand": true, "math/rand": true, "runtime/debug": true, "log": true, "log/slog": true, "fmt": true,
}

var forbiddenTime = map[string]bool{
	"Now": true, "Since": true, "Until": true, "Sleep": true, "After": true, "AfterFunc": true,
	"Tick": true, "NewTicker": true, "NewTimer": true,
}

func TestPackageIsPure(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			path := strings.Trim(imp.Path.Value, "\"")
			if forbiddenImports[path] {
				t.Errorf("%s imports %s", name, path)
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" && forbiddenTime[sel.Sel.Name] {
					t.Errorf("%s uses time.%s", name, sel.Sel.Name)
				}
			}
			return true
		})
	}
}

// The exported surface is fixed: callers get ids, reasons, a Result and the live Gate only.
func TestExportedSurface(t *testing.T) {
	allowed := map[string]bool{
		"ID": true, "Reason": true, "Result": true, "Evaluator": true, "New": true, "AllIDs": true,
		"AllReasons": true, "ProbeBodyCap": true, "ProbePath": true,
		"Allowed": true, "IDs": true, "Has": true, "Evaluate": true,
		// The live reading (gate.go): probes at start, on a tick and after an upstream refusal.
		"Gate": true, "NewGate": true, "Set": true, "Current": true, "Refused": true, "Run": true,
		"IsProbe": true, "ReprobeEvery": true, "Denied": true,
	}
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Name.IsExported() && !allowed[d.Name.Name] {
					t.Errorf("%s exports func %s", name, d.Name.Name)
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					switch s := s.(type) {
					case *ast.TypeSpec:
						if s.Name.IsExported() && !allowed[s.Name.Name] {
							t.Errorf("%s exports type %s", name, s.Name.Name)
						}
					case *ast.ValueSpec:
						for _, n := range s.Names {
							if n.IsExported() && !allowed[n.Name] && !strings.HasPrefix(n.Name, "Reason") && !strings.HasPrefix(n.Name, "Cap") {
								t.Errorf("%s exports %s", name, n.Name)
							}
						}
					}
				}
			}
		}
	}
}
