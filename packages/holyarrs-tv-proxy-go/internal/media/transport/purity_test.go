package transport

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The package may import only what it needs. Anything that could resolve
// names, read the environment, log, or build a general client is out.
var allowedImports = map[string]bool{
	"bufio": true, "bytes": true, "context": true, "crypto/tls": true, "errors": true, "io": true, "net": true,
	"net/http": true, "net/netip": true, "net/textproto": true, "strings": true, "sync/atomic": true, "time": true,
	"os": true, "holyarrs-tv-proxy-go/internal/ssrf": true,
}

func productionFiles(t *testing.T) []string {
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

func TestProductionSourceNeverTouchesImplicitNetworkingOrTheEnvironment(t *testing.T) {
	banned := []string{
		"http.Transport", "ProxyFromEnvironment", "DefaultTransport", "DefaultClient", "http.Get", "http.Client", "http.NewRequest",
		"net.DefaultResolver", "net.Lookup", "net.Dial(", "net.DialTimeout", "net.Resolver", "net.Dialer", "ResolveTCPAddr", "ResolveIPAddr",
		"os.Getenv", "os.LookupEnv", "os.Environ", "ForceAttemptHTTP2", "TLSNextProtos", "\"h2\"", "InsecureSkipVerify = true",
		"InsecureSkipVerify: true", "tls.Dial", "fmt.", "log.", "panic(", "http.ReadRequest", "gzip", "DisableCompression",
		"http.StatusText", "Printf", "Sprintf",
	}
	for _, f := range productionFiles(t) {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		code := stripComments(string(src))
		for _, b := range banned {
			if strings.Contains(code, b) {
				t.Errorf("%s contains %q", f, b)
			}
		}
	}
}

func stripComments(s string) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if i := strings.Index(line, "//"); i >= 0 && !strings.Contains(line[:i], "\"") {
			line = line[:i]
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func TestTheOnlyOutboundSurfaceIsTheHardenedOpen(t *testing.T) {
	fset := gotoken.NewFileSet()
	var exported []string
	for _, f := range productionFiles(t) {
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || !fn.Name.IsExported() {
				continue
			}
			name := fn.Name.Name
			if fn.Recv != nil {
				name = recvName(fn.Recv.List[0].Type) + "." + name
			}
			exported = append(exported, name)
		}
	}
	want := map[string]bool{"New": true, "Client.Open": true, "Error.Error": true, "Error.Unwrap": true, "Error.Is": true, "body.Read": true, "body.Close": true, "body.SetReadDeadline": true,
		"NewHLSOrigin": true, "HLSOrigin.Open": true,
		"HLSOrigin.String": true, "HLSOrigin.GoString": true, "HLSOrigin.MarshalJSON": true, "HLSOrigin.MarshalText": true}
	for _, e := range exported {
		if !want[e] {
			t.Errorf("unexpected exported function %s", e)
		}
		delete(want, e)
	}
	for missing := range want {
		t.Errorf("missing %s", missing)
	}
}

func recvName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.StarExpr:
		return recvName(x.X)
	case *ast.Ident:
		return x.Name
	}
	return "?"
}
