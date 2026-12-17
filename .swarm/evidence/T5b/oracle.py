"""Drives the UNCHANGED protected media.Relay.open (and media.video_url/select/public through it) with a fake
resolver, a fake connector and canned HTTP answers, recording outcome plus the exact resolve/connect/request
trace. Run: python3 -I -B oracle.py ROOT OUT   (-I drops the script dir; the read-only source is added explicitly)"""
import io
import json
import random
import socket
import sys

ROOT, OUT = sys.argv[1], sys.argv[2]
sys.path.insert(0, ROOT + "/packages/holyarrs-tv-proxy")
import media  # noqa: E402

A, B, C = "rr3---sn-ab5l6n7s.googlevideo.com", "b.googlevideo.com", "c.googlevideo.com"
HOSTS = [A, B, C]
PUB4 = ["142.250.1.1", "142.250.1.2", "142.250.1.3", "8.8.8.8", "93.184.216.34", "1.1.1.1"]
PUB6 = ["2607:f8b0::1", "2607:f8b0::2", "2a00:1450::1", "2606:4700::1111"]
PRIVATE = ["10.0.0.1", "172.16.0.1", "192.168.50.154", "127.0.0.1", "169.254.169.254", "100.64.0.1", "100.127.255.254",
           "0.0.0.0", "224.0.0.1", "239.1.1.1", "240.0.0.1", "255.255.255.255", "192.0.2.1", "198.18.0.1", "198.51.100.1",
           "203.0.113.1", "::", "::1", "fc00::1", "fd12::1", "fe80::1", "fec0::1", "ff02::1", "ff0e::1", "100::1",
           "2001:db8::1", "::ffff:10.0.0.1", "::ffff:142.250.1.1", "64:ff9b::a00:1", "2002:a00:1::1", "2001::1",
           "fe80::1%en0", "not-an-address", ""]
# Refused by Go's table (a documented superset) but accepted by Python's ipaddress rules.
TABLE_ONLY = ["192.0.0.8", "192.31.196.1", "192.52.193.1", "192.88.99.1", "192.175.48.1", "64:ff9b:1::1", "3fff::1", "5f00::1"]
STATS = {}


def bump(k):
    STATS[k] = STATS.get(k, 0) + 1


class Sock:
    def __init__(self, raw):
        self.raw, self.sent = raw, b""

    def sendall(self, data):
        self.sent += bytes(data)

    def settimeout(self, value):
        pass

    def shutdown(self, how):
        pass

    def close(self):
        pass

    def makefile(self, mode):
        return io.BytesIO(self.raw)


class Watch:
    def call(self, function, discard=lambda value: None):
        return function()

    def guard(self, abort):
        pass

    def remaining(self):
        return 5.0


def run(case):
    resolved, connected, socks = [], [], []
    calls = {}
    hops = iter(case["hops"])

    def resolve(host):
        resolved.append(host)
        if host not in case["dns"]:
            raise socket.gaierror("no such host")
        seq = case["dns"][host]
        i = calls.get(host, 0)
        calls[host] = i + 1
        return list(seq[min(i, len(seq) - 1)])

    def connect(address, host, timeout):
        connected.append([address, host])
        raw = next(hops, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
        sock = Sock(raw.encode("latin-1"))
        socks.append(sock)
        return sock

    relay = media.Relay(None, resolve, connect)
    ranges = [case["range"]] if case["range"] is not None else []
    try:
        sock, connection, response = relay.open(Watch(), case["url"], ranges)
        outcome = ["ok", response.status, [[k, v] for k, v in response.getheaders()]]
        outcome.append(response.length if response.length is not None else -1)
        outcome.append(bool(response.chunked))
        response.close()
        connection.close()
    except media.Refused as error:
        outcome = ["refused", error.args[0]]
    except socket.gaierror:
        outcome = ["resolve"]
    except Exception as error:  # a malformed answer, as http.client sees it
        outcome = ["error", type(error).__name__]
    requests = []
    for s in socks:
        lines = s.sent.decode("latin-1").split("\r\n")
        target = lines[0].split(" ")[1]
        names = [l.split(":", 1)[0] for l in lines[1:] if l]
        vals = {l.split(":", 1)[0]: l.split(": ", 1)[1] for l in lines[1:] if l}
        requests.append([target, vals.get("Host"), vals.get("Range"), names])
    return {"outcome": outcome, "resolved": resolved, "connected": connected, "requests": requests}


def head(status, headers, body=""):
    return "HTTP/1.1 %d X\r\n%s\r\n%s" % (status, "".join(h + "\r\n" for h in headers), body)


def pick_addrs(rng, tags):
    r = rng.random()
    if r < 0.55:
        return [rng.choice(PUB4)]
    if r < 0.65:
        return [rng.choice(PUB6)]
    if r < 0.8:
        a = [rng.choice(PUB4), rng.choice(PUB6)]
        rng.shuffle(a)
        return a
    if r < 0.85:
        return [rng.choice(PUB4), rng.choice(PUB4), rng.choice(PUB6), rng.choice(PUB4)]
    if r < 0.9:
        return []
    if r < 0.95:
        bad = rng.choice(PRIVATE)
        a = [rng.choice(PUB4), bad]
        rng.shuffle(a)
        bump("addr_private")
        return a
    if r < 0.98:
        bad = rng.choice(TABLE_ONLY)
        tags.add("table")
        a = [rng.choice(PUB4), bad]
        rng.shuffle(a)
        return a
    return [rng.choice(PRIVATE)]


QUERIES = ["", "", "?x=1", "?id=1&ip=1.2.3.4", "?ip=2600%3A1700%3A%3A9&x=1", "?x=1&ip=203.0.113.9", "?ip=junk", "?ip=",
           "?ip=2600::9&ip=1.2.3.4", "?ip=1.2.3.4&ip=2600::9", "?a=b&ip=%32%36%30%30::9", "?ip=1.2.3.4%26x", "?ip=+1.2.3.4"]
PATHS = ["", "/", "/videoplayback", "/a/b/c", "/a;p=1/b", "/a%2Fb", "/x;y", "/v%41", "/a/./b/../c", "/%7Efoo"]
GOODHOST = lambda rng: rng.choice(HOSTS + ["rr1---sn-xyz.googlevideo.com", "A.googlevideo.com".upper(), "x.y.googlevideo.com"])


def initial_url(rng, tags):
    r = rng.random()
    host = GOODHOST(rng)
    if r < 0.55:
        return "https://" + host + rng.choice(PATHS) + rng.choice(QUERIES)
    if r < 0.62:
        return "https://" + host + ":443" + rng.choice(PATHS) + rng.choice(QUERIES)
    if r < 0.66:
        return "HTTPS://" + host.upper() + rng.choice(PATHS)
    if r < 0.70:
        tags.add("fragment")
        return "https://" + host + rng.choice(PATHS) + "#frag"
    if r < 0.74:
        tags.add("escape")
        return "https://" + host + "/p%zz?x=1"
    bad = ["http://" + host + "/v", "https://evil.test/v", "https://googlevideo.com/v", "https://googlevideo.com.evil/v",
           "https://evilgooglevideo.com/v", "https://u@" + host + "/v", "https://" + host + ":8443/v", "https://142.250.1.1/v",
           "//" + host + "/v", host + "/v", "https://" + host + "/a b", "https://" + host + "\\@evil/v", "", "https://",
           "https://" + host + ".evil.test/v", "https://-a.googlevideo.com/v", "ftp://" + host + "/v", "https://" + host + ":/v",
           "https://" + host + ":443:443/v", "https://[::1]/v", "https:///v", "https://" + host + "/é"]
    return rng.choice(bad)


def location(rng, tags):
    r = rng.random()
    host = rng.choice(HOSTS)
    if r < 0.18:
        return "https://" + host + rng.choice(PATHS) + rng.choice(QUERIES)
    if r < 0.26:
        return "https://" + host + ":443" + rng.choice(PATHS)
    if r < 0.40:
        return rng.choice(["/next", "/n/m?q=1", "next", "../up", "./same", "?only=q", ";p=1", "/", "/a/../b", "sub/x?ip=1.2.3.4",
                           "/x?ip=2600::9", "", "/a;b/c", "../../..", "/%41", "/x/y/.."])
    if r < 0.50:
        return "//" + host + rng.choice(PATHS) + rng.choice(QUERIES)
    if r < 0.55:
        return "HTTPS://" + host.upper() + "/up"
    if r < 0.58:
        tags.add("fragment")
        return rng.choice(["/v#f", "https://" + host + "/v#f", "#only"])
    if r < 0.61:
        tags.add("escape")
        return rng.choice(["/p%zz", "/p%", "?q=%1"])
    if r < 0.63:
        tags.add("scheme-nohost")
        return rng.choice(["https:path", "https:/path", "https:?q=1"])
    return rng.choice(["http://" + host + "/v", "https://evil.test/v", "https://googlevideo.com.evil/v", "https://evilgooglevideo.com/v",
                       "https://u@" + host + "/v", "https://u:p@" + host + "/v", "https://" + host + ":8443/v", "https://142.250.1.1/v",
                       "//evil.test/v", "https://evil.test\\." + host + "/v", "https://" + host + "/a b", "/a b", "ftp://" + host + "/v",
                       "javascript:alert(1)", "https://" + host + "\\@evil.test/", "//" + host + "@evil.test/", "https://[::1]/v",
                       "https://" + host + ".evil.test/v", "https://" + host + "./v", "///x", "///" + host, "https://" + host + ":/v",
                       "https://-a.googlevideo.com/v", "/é", "https://" + "a" * 64 + ".googlevideo.com/", "//", "https://"])


def hop_response(rng, tags, redirect):
    if redirect:
        status = rng.choice([301, 302, 303, 307, 308])
        loc = location(rng, tags)
        hs = ["Content-Length: 0"]
        if rng.random() < 0.04:
            return head(status, hs)  # no Location at all
        if rng.random() < 0.06:
            hs = ["Location: " + loc, "Location: https://evil.test/second"] + hs
        else:
            hs = ["Location: " + loc] + hs
        return head(status, hs)
    status = rng.choice([200, 200, 200, 206, 206, 404, 416, 500, 503, 300, 304, 305])
    hs = []
    kind = rng.random()
    if kind < 0.5:
        hs += ["Content-Type: video/mp4", "Content-Length: %d" % rng.choice([0, 5, 100])]
    elif kind < 0.7:
        hs += ["Content-Type: video/mp4", "Transfer-Encoding: chunked"]
    elif kind < 0.8:
        hs += ["Content-Type: video/mp4"]
    elif kind < 0.85:
        hs += ["Content-Type: video/mp4", "Content-Length: 5", "Content-Length: 5"]
    elif kind < 0.9:
        hs += ["Content-Type: video/mp4", "Content-Encoding: gzip", "Accept-Ranges: bytes"]
    elif kind < 0.95:
        hs += ["Content-Type: video/mp4", "Content-Range: bytes 0-4/9", "Content-Length: 5"]
    else:
        hs += ["Content-Type: text/html", "Location: https://evil.test/ignored", "Content-Length: 0"]
    body = "hello" if "Content-Length: 5" in hs else ""
    return head(status, hs, body)


def build(seed):
    rng = random.Random(seed)
    tags = set()
    url = initial_url(rng, tags)
    dns = {}
    for host in set(HOSTS + ["rr1---sn-xyz.googlevideo.com", "a.googlevideo.com", "x.y.googlevideo.com"]):
        if rng.random() < 0.04:
            continue  # the lookup fails
        seq = [pick_addrs(rng, tags)]
        if rng.random() < 0.15:  # a rebinding: later lookups of the same name answer differently
            seq.append(pick_addrs(rng, tags))
            if rng.random() < 0.5:
                seq.append([rng.choice(PRIVATE)])
        dns[host] = seq
    nredirects = rng.choice([0, 0, 1, 1, 2, 3, 3, 4, 5])
    hops = [hop_response(rng, tags, True) for _ in range(nredirects)] + [hop_response(rng, tags, False)]
    if rng.random() < 0.03:
        hops.insert(rng.randrange(len(hops)), "SENTINEL not http\r\n\r\n")
    rangev = rng.choice([None, None, "bytes=0-", "bytes=10-99", "bytes=5-"])
    case = {"id": seed, "url": url, "range": rangev, "dns": dns, "hops": hops}
    py = run(case)
    case["py"] = py
    case["tags"] = sorted(tags)
    o = py["outcome"]
    bump("outcome_" + o[0] + ("_" + str(o[1]) if o[0] == "refused" else ""))
    bump("hops_%d" % len(py["connected"]))
    return case


def main():
    n = int(sys.argv[3]) if len(sys.argv) > 3 else 1500
    cases = [build(s) for s in range(n)]
    for c in cases:
        for t in c["tags"]:
            bump("tag_" + t)
    with open(OUT, "w") as f:
        json.dump({"python": sys.version.split()[0], "cases": cases}, f, separators=(",", ":"))
    print(json.dumps({"python": sys.version.split()[0], "cases": n, "stats": STATS}, sort_keys=True))


main()
