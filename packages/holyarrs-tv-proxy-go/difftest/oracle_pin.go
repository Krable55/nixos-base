package difftest

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// OraclePython is the exact interpreter version the Python oracle must run on: the flake's
// nixpkgs python3, which is the Pi module's package.python
// (nix build --inputs-from . nixpkgs#python3). The oracle's parser answers depend on it: Python
// 3.11 keeps an empty-first-line obs-fold Host as "\r\n <host>" and refuses it (403), while
// 3.13+ unfolds it as net/http does (200). A different interpreter is refused, not compared.
const OraclePython = "3.14.6"

// CheckOracleVersion fails unless v is exactly OraclePython.
func CheckOracleVersion(v string) error {
	if v != OraclePython {
		return fmt.Errorf("oracle interpreter is Python %q, want %q", v, OraclePython)
	}
	return nil
}

// oracleBinary returns python, the value of $PYTHON, once its version is checked. There is no
// PATH fallback: an unset PYTHON is an error.
func oracleBinary(python string) (string, error) {
	if python == "" {
		return "", errors.New("PYTHON must name the pinned oracle interpreter (Python " + OraclePython + ")")
	}
	cmd := exec.Command(python, "-I", "-B", "-s", "-c", "import sys; print('%d.%d.%d' % sys.version_info[:3])")
	cmd.Env = []string{"PYTHONDONTWRITEBYTECODE=1", "PATH=/usr/bin:/bin"}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("oracle interpreter %q: %w", python, err)
	}
	if err := CheckOracleVersion(strings.TrimSuffix(string(out), "\n")); err != nil {
		return "", err
	}
	return python, nil
}
