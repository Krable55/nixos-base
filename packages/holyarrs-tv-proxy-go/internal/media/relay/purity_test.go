package relay

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// The package does no network, OS, filesystem or environment access and never reads the global
// clock: the token table, openers, playlist reader and clock are injected.
var forbiddenImports = map[string]bool{
	"net": true, "net/http": true, "os": true, "os/exec": true, "os/signal": true, "unsafe": true,
	"io/ioutil": true, "io/fs": true, "path/filepath": true, "syscall": true, "plugin": true,
	"crypto/rand": true, "math/rand": true, "math/rand/v2": true, "runtime/debug": true, "log": true,
	"reflect": true, "fmt": false,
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
			if path := strings.Trim(imp.Path.Value, `"`); forbiddenImports[path] {
				t.Errorf("%s imports %s", name, path)
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" && forbiddenTime[sel.Sel.Name] {
					t.Errorf("%s uses time.%s", name, sel.Sel.Name)
				}
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "slog" && sel.Sel.Name != "Value" && sel.Sel.Name != "StringValue" {
					t.Errorf("%s uses slog.%s", name, sel.Sel.Name)
				}
			}
			return true
		})
	}
}
