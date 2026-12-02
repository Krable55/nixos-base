"""The LAN launcher and the runtime-check helper, against loopback fakes only."""
import contextlib
import io
import os
import subprocess
import sys
import unittest

from explore_support import probe_routes
from support import KEY, FakeUpstream, ProxyCase, catalog, serve

HERE = os.path.dirname(__file__)
PACKAGE = os.path.join(HERE, "..", "..", "packages", "holyarrs-tv-proxy")
CHECK = os.path.join(HERE, "..", "pi4-holyarrs-tv-proxy-runtime.sh")
UPSTREAM = ["--upstream", "http://127.0.0.1:9"]


class ServeTest(ProxyCase):
    def run_main(self, argv, probe):
        import serve as launcher
        out = io.StringIO()

        def serving(server):
            self.port = serve(self, server).server_address[1]
            probe(server)

        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(out):
            try:
                code = launcher.main(argv, environ=self.credentials(None), serve=serving)
            except SystemExit as stop:
                code = stop.code
        self.assertNotIn("SENTINEL", out.getvalue())
        return code

    def test_listens_where_told_and_accepts_only_named_hosts(self):
        seen = []

        def probe(server):
            seen.append(server.server_address[0])
            for host in ("pi4.local:5410", "192.168.50.238:5410", "127.0.0.1:%d" % self.port,
                         "evil.test", "pi4.local", "0.0.0.0:%d" % self.port):
                seen.append(self.request("/healthz", host=host)[0])

        # The launcher closes its server on return, so the probe runs inside serve().
        argv = [*UPSTREAM, "--listen", "0.0.0.0", "--port", "0",
                "--allow-host", "pi4.local:5410", "--allow-host", "192.168.50.238:5410"]
        self.assertEqual(self.run_main(argv, probe), 0)
        self.assertEqual(seen, ["0.0.0.0", 200, 200, 200, 403, 403, 403])

    def test_listen_and_port_are_required_and_a_key_is_never_an_argument(self):
        never = lambda server: self.fail("served")
        full = [*UPSTREAM, "--listen", "127.0.0.1", "--port", "0"]
        for argv in ([*UPSTREAM, "--port", "0"], [*UPSTREAM, "--listen", "127.0.0.1"],
                     [*full, KEY], [*full, "--key=" + KEY]):
            self.assertEqual(self.run_main(argv, never), 2)


class RuntimeCheckTest(ProxyCase):
    def check(self, *argv):
        environ = dict(os.environ, HOLYARRS_TV_SERVE=os.path.join(PACKAGE, "serve.py"),
                       PYTHON=sys.executable, PYTHONDONTWRITEBYTECODE="1")
        done = subprocess.run(["bash", CHECK, *argv], capture_output=True, timeout=60, env=environ)
        output = (done.stdout + done.stderr).decode()
        self.assertNotIn("SENTINEL", output)
        return done.returncode, output

    def ready_proxy(self, key=KEY):
        fake = FakeUpstream(self)
        catalog(fake)
        probe_routes(fake)
        self.start(fake.url, key=key)
        return "http://127.0.0.1:%d" % self.port

    def test_without_key_it_starts_its_own_keyless_proxy(self):
        code, output = self.check("no-key")
        self.assertEqual(code, 0, output)
        self.assertIn("PASS no-key", output)

    def test_with_key_passes_on_a_ready_proxy(self):
        code, output = self.check("with-key", self.ready_proxy())
        self.assertEqual(code, 0, output)
        self.assertIn("PASS with-key", output)

    def test_with_key_fails_without_a_key_or_a_server(self):
        for url in (self.ready_proxy(key=None), "http://127.0.0.1:9"):
            code, output = self.check("with-key", url)
            self.assertEqual(code, 1, output)
            self.assertIn("FAIL", output)

    def test_a_missing_guard_fails(self):
        fake = FakeUpstream(self)  # answers any Host and Origin, so it guards nothing
        fake.routes["/healthz"] = {"json": {"status": "ok", "ready": True}}
        fake.routes["/tv/v1/home"] = {"json": {"schema_version": 1}}
        code, output = self.check("with-key", fake.url)
        self.assertEqual(code, 1, output)
        self.assertIn("FAIL bad Host", output)

    def test_usage(self):
        for argv in ((), ("bogus",)):
            self.assertEqual(self.check(*argv)[0], 2)


if __name__ == "__main__":
    unittest.main()
