"""tests/pi4-holyarrs-tv-proxy-runtime.sh, the home.v2 checks."""
import os
import subprocess
import sys
import unittest

from explore_support import PARTS, ExploreCase, probe_routes
from support import KEY, catalog

TESTS = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SCRIPT = os.path.join(TESTS, "pi4-holyarrs-tv-proxy-runtime.sh")
SERVE = os.path.join(TESTS, "..", "packages", "holyarrs-tv-proxy", "serve.py")


class ProbeTest(ExploreCase):
    def run_script(self, *arguments):
        environ = dict(os.environ, HOLYARRS_TV_SERVE=SERVE, PYTHON=sys.executable)
        done = subprocess.run(["bash", SCRIPT, *arguments], capture_output=True, text=True, timeout=60, env=environ)
        self.assertEqual(done.stderr, "")
        # No body, title or key is printed.
        self.assertNotRegex(done.stdout, "Example|SENTINEL|hak_")
        return done.returncode, done.stdout

    def with_key(self):
        catalog(self.fake)
        probe_routes(self.fake)
        for path in PARTS:  # the same objects, so a test can change them
            self.fake.routes[path.replace("type=shows", "type=all")] = self.fake.routes[path]
        self.boot()
        return self.run_script("with-key", "http://127.0.0.1:%d" % self.port)

    def test_without_a_key_the_v2_routes_answer_503(self):
        code, out = self.run_script("no-key")
        self.assertEqual(code, 0, out)
        for line in ("ok   home v2 (503)", "ok   home v2 rows (503)", "ok   v2 extra query refused (400)",
                     "ok   search status (503)", "ok   search term too short (400)", "PASS no-key"):
            self.assertIn(line, out)

    def test_a_working_proxy_passes(self):
        code, out = self.with_key()
        self.assertEqual(code, 0, out)
        for line in ("ok   home v2 (200)", "ok   home v2 rows (200)", "ok   search status (200)",
                     "ok   search order refused (400)", "PASS with-key"):
            self.assertIn(line, out)

    def test_upstream_data_in_a_v2_body_fails(self):
        self.upstream[next(iter(PARTS))]["head"][0]["title"] = "See api/v1/auth"
        code, out = self.with_key()
        self.assertEqual(code, 1, out)
        self.assertIn("FAIL home v2: upstream data in the body", out)


if __name__ == "__main__":
    unittest.main()
