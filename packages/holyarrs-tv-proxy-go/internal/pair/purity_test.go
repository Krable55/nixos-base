package pair

import (
	"go/parser"
	gotoken "go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The store is pure: no network, OS state, logging or wall-clock globals. fmt is allowed only
// for the redacting fmt.Formatter interface.
var allowedImports = map[string]bool{
	"crypto/hmac": true, "crypto/rand": true, "crypto/sha256": true, "crypto/subtle": true,
	"encoding/base64": true, "errors": true, "fmt": true, "io": true, "sync": true, "time": true,
}

func productionFiles(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		if !strings.HasSuffix(f, "_test.go") {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		t.Fatal("no production files")
	}
	return out
}

func TestProductionSourceImportsOnlyTheAllowedPackages(t *testing.T) {
	fset := gotoken.NewFileSet()
	for _, f := range productionFiles(t) {
		file, err := parser.ParseFile(fset, f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if !allowedImports[path] {
				t.Errorf("%s imports %s", f, path)
			}
		}
	}
}

func TestProductionSourceAvoidsGlobalsAndGoroutines(t *testing.T) {
	banned := []string{"time.Now", "time.Since", "time.Until", "time.After", "time.NewTimer", "time.Tick", "go func", "panic(", "os.", "log.", "fmt.Sprint", "fmt.Print", "fmt.Fprint", "fmt.Errorf"}
	for _, f := range productionFiles(t) {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range banned {
			if strings.Contains(string(src), b) {
				t.Errorf("%s contains %q", f, b)
			}
		}
	}
}
