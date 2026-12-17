"""Drives the UNCHANGED protected media.Tokens/Allowance with fake clocks and a deterministic token
source, recording random op sequences and the exact results. Run: python3 -I -B oracle.py ROOT OUT"""
import json
import math
import random
import sys

ROOT, OUT = sys.argv[1], sys.argv[2]
sys.path.insert(0, ROOT + "/packages/holyarrs-tv-proxy")  # -I drops the script dir; add the read-only source explicitly
import media  # noqa: E402

BASE_WALL, BASE_MONO = 1_700_000_000.0, 1000.0
TITLES = ["movie:603", "show:1399", "movie:1"]
DTS = [0, 0.25, 1, 29.75, 30, 30.25, 100, 659.75, 660, 1169.75, 1170, 1170.25, 1199.75, 1200, 1200.25, 1500, 3600]
OFFS = [-5, 0, 659.75, 660, 660.25, 661, 700, 1199, 1200, 1200.25, 1800, 1801, 5000, 7200]
STATS = {}


def bump(key):
    STATS[key] = STATS.get(key, 0) + 1


class Run:
    def __init__(self, rng):
        self.rng = rng
        self.wall, self.mono = BASE_WALL, BASE_MONO
        self.minted = 0
        media.secrets.token_urlsafe = self.mint
        self.tokens = media.Tokens(lambda: self.wall, lambda: self.mono)
        self.names = []  # ordinal -> token string
        self.entries = []  # hold results, in order
        self.alloc_ids = {}
        self.ops, self.results = [], []

    def mint(self, nbytes):
        assert nbytes == 24
        self.minted += 1
        token = "t%031d" % (self.minted - 1)
        self.names.append(token)
        return token

    def alloc(self, entry):
        return self.alloc_ids.setdefault(id(entry.allowance), len(self.alloc_ids))

    def summary(self, entry):
        if entry is None:
            return None
        return [self.names.index(entry.token), entry.title, entry.url, entry.audio, entry.deadline,
                entry.ticket, entry.hls, self.alloc(entry), entry.allowance.left]

    def state(self):
        return self.summary(self.tokens.entry)

    def token_for(self, ref):
        if ref == -1:
            return "A" * 32
        if ref == -2:
            return "é" * 32
        if ref == -3:
            return ""
        return self.names[ref]

    def pick_op(self):
        r, rng = self.rng, self.rng
        kinds = ["hold"] * 8 + ["get"] * 5 + ["adv"] * 5 + ["ticket"] * 2 + ["check", "reusable"] + ["take"] * 2 + ["refund"]
        kind = r.choice(kinds)
        if kind == "hold":
            return {"op": "hold", "tk": rng.randint(max(0, self.tokens_issued() - 3), self.tokens_issued() + 1), "title": rng.choice(TITLES),
                    "url": rng.choice([None, "u%d" % rng.randint(1, 4), "u%d" % rng.randint(1, 4)]),
                    "off": rng.choice(OFFS), "audio": rng.random() < 0.5,
                    "hls": rng.choice([None, None, "h%d" % rng.randint(1, 3)])}
        if kind == "get":
            refs = list(range(len(self.names))) + [-1, -2, -3]
            recent = [len(self.names) - 1] * 6 if self.names else []
            return {"op": "get", "ref": rng.choice(refs + recent)}
        if kind == "adv":
            return {"op": "adv", "mono": rng.choice(DTS), "wall": rng.choice(DTS) if rng.random() < 0.3 else None}
        if kind == "ticket":
            return {"op": "ticket"}
        if kind == "check":
            return {"op": "check", "off": rng.choice(OFFS)}
        if kind == "reusable":
            return {"op": "reusable", "title": rng.choice(TITLES)}
        if not self.entries:
            return {"op": "ticket"}
        e = rng.randrange(len(self.entries))
        left = self.entries[e].allowance.left
        if kind == "take":
            return {"op": "take", "e": e, "n": rng.choice([0, 1, 65536, left, left + 1, 64 << 20, 200 << 20])}
        outstanding = media.TOKEN_CAP - left
        return {"op": "refund", "e": e, "n": rng.choice([0, outstanding, outstanding // 2, min(outstanding, 7)])}

    def tokens_issued(self):
        return next_ticket(self.tokens)

    def apply(self, op):
        k = op["op"]
        t = self.tokens
        if k == "ticket":
            return next(t.tickets)
        if k == "hold":
            try:
                entry, left = t.hold(op["tk"], op["title"], op["url"], self.wall + op["off"], op["audio"], op["hls"])
            except media.PreviewError as error:
                bump("hold_err_%d" % error.status)
                return ["err", error.status]
            self.entries.append(entry)
            return ["ok", self.summary(entry), left]
        if k == "get":
            return self.summary(t.get(self.token_for(op["ref"])))
        if k == "adv":
            self.mono += op["mono"]
            self.wall += op["wall"] if op["wall"] is not None else op["mono"]
            return None
        if k == "check":
            try:
                t.check(self.wall + op["off"])
            except media.PreviewError as error:
                return ["err", error.status]
            return "ok"
        if k == "reusable":
            with t.lock:
                return self.summary(t.reusable(op["title"], self.mono))
        if k == "take":
            return self.entries[op["e"]].allowance.take(op["n"])
        if k == "refund":
            self.entries[op["e"]].allowance.refund(op["n"])
            return None
        raise AssertionError(k)

    def go(self, n):
        for _ in range(n):
            op = self.pick_op()
            before = self.minted
            result = self.apply(op)
            if op["op"] == "hold" and result[0] == "ok":
                bump("hold_new" if self.minted > before else "hold_reuse")
            if op["op"] == "get":
                bump("get_hit" if result else "get_miss")
            bump("op_" + op["op"])
            self.ops.append(op)
            self.results.append([result, self.state()])


def next_ticket(tokens):
    # peek without consuming: itertools.count repr is count(N)
    return int(repr(tokens.tickets)[6:-1])


def main():
    seqs = []
    for seed in range(400):
        rng = random.Random(seed)
        run = Run(rng)
        run.go(rng.randint(25, 70))
        seqs.append({"seed": seed, "ops": run.ops, "results": run.results})
    with open(OUT, "w") as f:
        json.dump({"python": sys.version.split()[0], "base_wall": BASE_WALL, "base_mono": BASE_MONO,
                   "sequences": seqs}, f, separators=(",", ":"))
    total = sum(len(s["ops"]) for s in seqs)
    print(json.dumps({"sequences": len(seqs), "ops": total, "stats": STATS}, sort_keys=True))


main()
