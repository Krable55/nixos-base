"""tests/pi4-holyarrs-tv-proxy-runtime.sh hls, run against a proxy and a fake HolyArrs."""
import os
import subprocess
import unittest

from hls_support import ROOT, TOKEN, HlsCase, fixture, manifest

SCRIPT = os.path.join(os.path.dirname(__file__), "..", "pi4-holyarrs-tv-proxy-runtime.sh")


class HlsProbeTest(HlsCase):
    def probe(self, *arguments):
        url = "http://127.0.0.1:%d" % self.port
        done = subprocess.run(["bash", SCRIPT, "hls", url, *arguments], capture_output=True, text=True, timeout=60)
        self.assertEqual(done.stderr, "")
        # Neither a token nor a path that carries one is printed.
        self.assertNotRegex(done.stdout, r"[A-Za-z0-9_-]{32}|/tv/v1/(media|hls)/")
        self.assertNotIn(TOKEN, done.stdout)
        return done.returncode, done.stdout

    def test_a_working_relay_passes(self):
        code, out = self.probe()
        self.assertEqual(code, 0, out)
        for line in ("ok   resolve (200)", "ok   master (200)", "ok   v playlist (200)", "ok   a playlist (200)",
                     "ok   v segment (200 video/mp2t)", "ok   a segment (200 audio/aac)", "PASS hls"):
            self.assertIn(line, out)

    def test_a_failing_segment_fails_the_probe(self):
        self.fake.routes[ROOT + "seg/84"] = {"status": 500}
        code, out = self.probe()
        self.assertEqual(code, 1)
        self.assertIn("FAIL a segment", out)
        self.assertNotIn("PASS", out)

    def test_an_mp4_only_answer_fails_the_probe(self):
        self.fake.routes[ROOT + "manifest.m3u8"] = {"status": 500}
        code, out = self.probe()
        self.assertEqual(code, 1)
        self.assertIn("FAIL resolve", out)

    def test_a_broken_playlist_fails_the_probe(self):
        self.fake.routes[ROOT + "seg/48"] = manifest(fixture("video").replace(b"#EXT-X-ENDLIST", b""))
        code, out = self.probe("movie:1003596")
        self.assertEqual(code, 1)
        self.assertIn("FAIL v playlist", out)


if __name__ == "__main__":
    unittest.main()
