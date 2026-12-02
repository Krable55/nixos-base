import contextlib
import io
import json
import os
import subprocess
import sys
import unittest

from support import KEY, ProxyCase

PACKAGE = os.path.join(os.path.dirname(__file__), "..", "..", "packages", "holyarrs-tv-proxy")
BAD_UPSTREAMS = ("ftp://host", "host:6262", "http://", "http://user:SENTINELPW@host", "http://host:99999",
                 "http://host:abc", "http://host/?q=1", "http://host/#f", "http://ho st")


class EntryPointTest(ProxyCase):
    def main(self, argv):
        import proxy
        bound, out = [], io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(out):
            try:
                code = proxy.main(argv, serve=lambda server: bound.append(server.server_address))
            except SystemExit as stop:
                code = stop.code
        self.assertNotIn("SENTINEL", out.getvalue())
        return code, bound

    def test_listens_on_loopback_only(self):
        code, bound = self.main(["--upstream", "http://127.0.0.1:9", "--port", "0"])
        self.assertEqual((code, bound[0][0]), (0, "127.0.0.1"))

    def test_there_is_no_way_to_pass_a_key_or_bind_address(self):
        for extra in ([KEY], ["--key", KEY], ["--api-key=" + KEY], ["--bind", "0.0.0.0"]):
            self.assertEqual(self.main(["--upstream", "http://127.0.0.1:9", *extra]), (2, []))

    def test_bad_upstream_urls_are_refused(self):
        for url in BAD_UPSTREAMS:
            self.assertEqual(self.main(["--upstream", url, "--port", "0"]), (2, []), url)

    def test_environment_key_is_ignored(self):
        import proxy
        for environ in ({"API_KEY": KEY, "HOLYARRS_API_KEY": KEY}, {}):
            self.assertIsNone(proxy.read_key(environ))

    def test_script_runs_from_its_directory(self):
        done = subprocess.run([sys.executable, "-B", os.path.join(PACKAGE, "proxy.py"), "--help"],
                              capture_output=True, timeout=20)
        self.assertEqual(done.returncode, 0)


class CrashTest(ProxyCase):
    def test_a_crash_never_prints_a_traceback(self):
        class Broken(dict):
            def get(self, name, default=None):
                raise ValueError("SENTINELCRASH")

        errors = io.StringIO()
        with contextlib.redirect_stderr(errors):
            server = self.start()
            server.environ = server.catalog.environ = Broken()
            for path in ("/healthz", "/img/c/a.jpg"):
                with self.assertLogs("holyarrs-tv-proxy") as logs:
                    status, _, body = self.request(path)
                self.assertEqual((status, json.loads(body)["error"]["code"]), (500, "internal"))
                self.assertNotIn("SENTINEL", "\n".join(logs.output))
            try:
                raise ConnectionResetError("SENTINELSOCKET")
            except ConnectionResetError:
                with self.assertLogs("holyarrs-tv-proxy"):
                    server.handle_error(None, ("127.0.0.1", 1))
        self.assertNotIn("SENTINEL", errors.getvalue())


if __name__ == "__main__":
    unittest.main()
