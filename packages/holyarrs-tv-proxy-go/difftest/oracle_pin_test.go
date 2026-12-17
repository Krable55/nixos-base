package difftest

import (
	"os"
	"path/filepath"
	"testing"
)

// T6f F1: the oracle's answers depend on the interpreter. Python 3.11's http.client keeps an
// empty-first-line obs-fold Host as "\r\n <host>" (403), 3.13+ unfolds it to "<host>" (200, as
// net/http does). The harness must run only the pinned interpreter, never a PATH python3.
func TestOracleVersionPin(t *testing.T) {
	if err := CheckOracleVersion(OraclePython); err != nil {
		t.Fatalf("pinned version refused: %v", err)
	}
	for _, v := range []string{"", "3.11.9", "3.13.15", "3.14.60", "3.14", " 3.14.6", "3.14.6\n", "3.14.6+"} {
		if err := CheckOracleVersion(v); err == nil {
			t.Errorf("CheckOracleVersion(%q) accepted", v)
		}
	}
}

func TestOracleBinaryRequiresPYTHON(t *testing.T) {
	// A PATH python3 that even claims the pinned version must not be picked up.
	dir := t.TempDir()
	fake := "#!/bin/sh\necho " + OraclePython + "\n"
	if err := os.WriteFile(filepath.Join(dir, "python3"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got, err := oracleBinary(filepath.Join(dir, "python3")); err != nil || got == "" {
		t.Fatalf("fake pinned interpreter by path: %q %v", got, err)
	}
	if _, err := oracleBinary(""); err == nil {
		t.Fatal("an unset PYTHON fell back to a PATH interpreter")
	}
	if _, err := oracleBinary("/no/such/python3"); err == nil {
		t.Fatal("a missing interpreter was accepted")
	}
}
