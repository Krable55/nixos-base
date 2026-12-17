"""Python oracle for relay.ResolveV1/OfferV2: replays random scenarios through the unchanged
media.Tokens (resolve/offer + offer_hls) with injected clocks and deterministic tokens, and writes
the observed outputs. Tokens are normalized to T<n> by first appearance."""
import json, random, sys, os, itertools
HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
sys.path.insert(0, os.path.join(REPO, "packages", "holyarrs-tv-proxy"))
import media  # noqa: E402

GO = os.path.join(REPO, "packages", "holyarrs-tv-proxy-go", "internal", "media")
START = 1_800_000_000
TOKEN = "u0pstreamttttttttttttttttttttttt"
MASTER = "/api/v1/trailer/stream/%s/manifest.m3u8" % TOKEN
VIDEO = "https://rr3---sn-ab5l6n7s.googlevideo.com/videoplayback?sig=SENTINELSIG&ip=203.0.113.7"
MASTERS = {"ok": open(os.path.join(GO, "source/testdata/master.m3u8")).read(),
           "dubbed": open(os.path.join(GO, "source/testdata/master-dubbed.m3u8")).read(),
           "unusable": "#EXTM3U\n", "missing": None}

def stamp(d):
    import datetime
    return datetime.datetime.fromtimestamp(START + d, datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")

def bodies(rnd):
    exp = rnd.choice([3600, 3600, 3600, 1500, 1500, 1260, 660, 659, 300, 7200])
    k = rnd.choice([0, 0, 0, 1, 2, 3, 4, 4, 4, 4, 5, 5, 5, 6, 7, 8, 9, 10, 11])
    if k == 0: return {"type": "mp4", "url": VIDEO, "expires_at": stamp(exp), "audio": rnd.choice([True, False])}
    if k == 1: return {"type": "mp4", "url": VIDEO, "expires_at": stamp(exp)}
    if k == 2: return {"type": "mp4", "expires_at": stamp(exp)}
    if k == 3: return {"type": "mp4", "url": "https://evil.example/v", "expires_at": stamp(exp)}
    if k == 4: return {"type": "hls", "proxy_url": MASTER, "mp4_url": VIDEO, "mp4_audio": True, "expires_at": stamp(exp), "width": 1280, "height": 720}
    if k == 5: return {"type": "hls", "proxy_url": MASTER, "expires_at": stamp(exp)}
    if k == 6: return {"type": "hls", "proxy_url": MASTER, "mp4_url": VIDEO, "expires_at": stamp(exp), "width": 720, "height": 1280}
    if k == 7: return {"type": "hls", "proxy_url": "/api/v1/other", "mp4_url": VIDEO, "expires_at": stamp(exp)}
    if k == 8: return {"type": "hls", "expires_at": stamp(exp)}
    if k == 9: return {"type": "dash", "url": VIDEO, "expires_at": stamp(exp)}
    if k == 10: return {"type": "mp4", "url": VIDEO, "expires_at": "soon"}
    return {"type": "hls", "proxy_url": MASTER, "mp4_url": VIDEO, "mp4_audio": "yes", "expires_at": stamp(exp)}

def run(steps):
    clock = {"wall": float(START), "mono": 3600.0}
    tokens = media.Tokens(lambda: clock["wall"], lambda: clock["mono"])
    counter = itertools.count()
    names = {}
    orig = media.secrets.token_urlsafe
    media.secrets.token_urlsafe = lambda n: "%032d" % next(counter)
    def norm(s):
        for tok in list(names) + []:
            s = s.replace(tok, names[tok])
        return s
    out = []
    try:
        for st in steps:
            clock["wall"] += st["advance"]; clock["mono"] += st["advance"]
            body = st["body"].encode()
            load = lambda: body
            def find(path):
                text = MASTERS[st["master"]]
                return None if text is None else media.offer_hls(path, text.encode())
            try:
                got = tokens.resolve(st["title"], load) if st["op"] == "v1" else tokens.offer(st["title"], load, find)
            except media.PreviewError as e:
                out.append({"status": e.status}); continue
            text = json.dumps(got, sort_keys=True)
            import re
            for tok in re.findall(r"/tv/v1/(?:media|hls)/([A-Za-z0-9_-]{32})", text):
                names.setdefault(tok, "T%d" % len(names))
            out.append(json.loads(norm(text)))
    finally:
        media.secrets.token_urlsafe = orig
    return out

def main():
    rnd = random.Random(int(sys.argv[1]) if len(sys.argv) > 1 else 5)
    scenarios = []
    for _ in range(400):
        steps = []
        for _ in range(rnd.randint(1, 7)):
            steps.append({"op": rnd.choice(["v1", "v2", "v2"]), "title": rnd.choice(["movie:1", "movie:1", "show:2", "movie:3"]),
                          "body": json.dumps(bodies(rnd)), "master": rnd.choice(["ok", "ok", "dubbed", "unusable", "missing"]),
                          "advance": rnd.choice([0, 0, 1, 10, 600, 1169, 1170, 1171, 1200, 1500])})
        scenarios.append({"steps": steps, "want": run(steps)})
    json.dump(scenarios, sys.stdout, indent=0, sort_keys=True)

main()
