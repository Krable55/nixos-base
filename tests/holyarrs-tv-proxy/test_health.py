import json
import unittest

from support import KEY, ProxyCase


class HealthTest(ProxyCase):
    def test_not_ready_without_key(self):
        self.start(key=None)
        status, _, body = self.request("/healthz")
        self.assertEqual((status, json.loads(body)), (200, {"status": "ok", "ready": False}))

    def test_ready_only_with_a_well_formed_key(self):
        for key, ready in ((KEY, True), ("hak_short", False)):
            self.start(key=key)
            _, _, body = self.request("/healthz")
            self.assertIs(json.loads(body)["ready"], ready)
            self.assertNotIn(key.encode(), body)


if __name__ == "__main__":
    unittest.main()
