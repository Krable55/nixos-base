"""Regenerates golden.json from the protected Python oracle (media.py). Read-only on the oracle.

    python3 -I internal/ssrf/testdata/gen_golden.py > internal/ssrf/testdata/golden.json
Run from packages/holyarrs-tv-proxy-go with the repo's packages/holyarrs-tv-proxy on sys.path.
"""
import ipaddress, json, os, sys
from urllib.parse import urljoin, urlsplit

here = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(here, "..", "..", "..", "..", "holyarrs-tv-proxy"))
import media  # noqa: E402

BASE = "https://b.googlevideo.com/a/b/c?ip=2600::9&x=1#f"
HOST = "https://b.googlevideo.com"

urls = [
    "https://r1---sn-abc.googlevideo.com/videoplayback?expire=1&ip=2600::9", "https://b.googlevideo.com",
    "https://b.googlevideo.com?x=1", "https://b.googlevideo.com:443/v", "HTTPS://B.GoogleVideo.COM/v",
    "https://a.b.c.googlevideo.com/v#frag", "https://b.googlevideo.com/v?", "http://b.googlevideo.com/v",
    "https://evil.test/v", "https://googlevideo.com.evil/v", "https://evilgooglevideo.com/v",
    "https://googlevideo.com/v", "https://u@b.googlevideo.com/v", "https://b.googlevideo.com:8443/v",
    "https://b.googlevideo.com:/v", "https://142.250.1.1/v", "https://[::1]/v", "//evil.test/v", "/v",
    "https://evil.test\\.googlevideo.com/v", "https://b.googlevideo.com/a b", "https://b.googlevideo.com/é",
    "https://b.googlevideo.com./v", "https://-a.googlevideo.com/v", "https://a_b.googlevideo.com/v",
    "https://evil.test#@b.googlevideo.com/v", "https:/b.googlevideo.com/v", "https:b.googlevideo.com/v",
    "https://b.googlevideo.com:443:443/v", "https://b.googlevideo.com/\x7f", "", "ftp://b.googlevideo.com/v",
    "https://b.googlevideo.com:0443/v", "https://" + "a" * 64 + ".googlevideo.com/v",
    "https://" + "a" * 63 + ".googlevideo.com/v",
]
queries = ["ip=2600%3A1700%3A%3A9&x=1", "x=1&ip=203.0.113.9", "x=1", "ip=junk", "", "ip=2600::9",
           "ip=::ffff:1.2.3.4", "ip=%3A%3Affff%3A1.2.3.4", "ip=fe80::1%25en0", "ip=1.2.3.4&ip=2600::9",
           "ip=&ip=2600::9", "ip&ip=2600::9", "ip=junk&ip=1.2.3.4", "%69p=1.2.3.4", "i%70=1.2.3.4",
           "IP=1.2.3.4", "ip=01.2.3.4", "ip=1.2.3", "ip=256.1.1.1", "ip=+1.2.3.4", "ip=%201.2.3.4",
           "ip=1.2.3.4%00", "ip=1.2.3.4;x=1", "x=1;ip=1.2.3.4", "ip=%zz", "ip=%ff", "ip=::1%", "ip=::1%/x",
           "ip=::1%a%b", "a=b=c&ip=1.2.3.4", "&&ip=1.2.3.4&&", "ip=1.2.3.4&", "ip=%2", "ip=%", "ip=::1",
           "ip=0:0:0:0:0:0:0:1", "ip=2001:DB8::1", "ip=1.2.3.4/32", "ip= 1.2.3.4", "ip=1.2.3.4 ",
           "ip=[::1]", "ip=1.2.3.4.", "ip=::1.2.3.4", "ip=1::1.2.3.4", "ip=1::01.2.3.4"]
locations = [
    "http://b.googlevideo.com/v", "https://evil.test/v", "https://googlevideo.com.evil/v", "https://u@b.googlevideo.com/v",
    "https://b.googlevideo.com:8443/v", "https://142.250.1.1/v", "//evil.test/v", "https://evil.test\\.googlevideo.com/v",
    "https://b.googlevideo.com/a b", "/a b", "", "/next", "next", "./next", "../next", "../../../../x", "/../x", "/./x",
    "?q=1", "?", "#f", "?ip=203.0.113.9", "/c?ip=203.0.113.9", "//c.googlevideo.com/x", "//C.GOOGLEVIDEO.COM:443/x?y",
    "https://c.googlevideo.com", "https://c.googlevideo.com?z", "https://c.googlevideo.com/p/../q", "x//y", "/x//y",
    "a/./b/../c", "a/..", "a/.", ".", "..", "/", "https:/x", "https:x", "HTTPS://c.googlevideo.com/x", "http:x",
    "//", "///x", "https://c.googlevideo.com#@evil.test", "https://c.googlevideo.com/x#frag", "x;y=1", "x?a=b#c",
    "https://c.googlevideo.com/x?ip=::1", "%2e%2e/x", "a%2Fb", "a/%2e%2e/b", "https://c.googlevideo.com:443",
    "mailto:x", "javascript:x", "1:x", "a:b", "//b.googlevideo.com", "//b.googlevideo.com/", "/a/b/../../../..",
    "c/../../..", "https://c.googlevideo.com/a/./b/.", "https://c.googlevideo.com/a/b/..",
]
out = {"urls": [], "queries": [], "redirects": [], "public": []}
for u in urls:
    ok = media.video_url(u)
    e = {"in": u, "ok": ok}
    if ok:
        p = urlsplit(u)
        e["host"] = p.hostname
        e["target"] = (p.path or "/") + ("?" + p.query if p.query else "")
        e["family"] = media.family(u)
    out["urls"].append(e)
for q in queries:
    out["queries"].append({"query": q, "family": media.family("https://b.googlevideo.com/v?" + q)})
for b in (BASE, HOST, "https://b.googlevideo.com/", "https://b.googlevideo.com/a/", "https://b.googlevideo.com/x?y=1",
          "https://b.googlevideo.com/a;p/b"):
    for l in locations:
        e = {"base": b, "location": l}
        if not l or not all("!" <= c <= "~" for c in l) or "\\" in l:
            e["ok"] = False
        else:
            j = urljoin(b, l)
            e["ok"] = media.video_url(j)
            if e["ok"]:
                p = urlsplit(j)
                e["host"] = p.hostname
                e["target"] = (p.path or "/") + ("?" + p.query if p.query else "")
                e["family"] = media.family(j)
        out["redirects"].append(e)

def candidates():
    seen = set()
    nets = [str(n) for n in ["0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
            "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15",
            "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4", "192.31.196.0/24", "192.52.193.0/24",
            "192.175.48.0/24", "::/128", "::1/128", "::ffff:0:0/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64",
            "2001::/23", "2001::/32", "2001:db8::/32", "2002::/16", "3fff::/20", "5f00::/16", "fc00::/7",
            "fe80::/10", "fec0::/10", "ff00::/8", "2000::/3", "4000::/3", "::/8", "8000::/1", "2001:4860::/32",
            "2a00::/12"]]
    for n in nets:
        net = ipaddress.ip_network(n)
        lo, hi = int(net.network_address), int(net.broadcast_address)
        top = (1 << (32 if net.version == 4 else 128)) - 1
        for x in (lo - 1, lo, lo + 1, (lo + hi) // 2, hi - 1, hi, hi + 1):
            if 0 <= x <= top:
                a = str(ipaddress.ip_address(x) if net.version == 6 else ipaddress.IPv4Address(x))
                if a not in seen:
                    seen.add(a)
                    yield a
    for a in ["8.8.8.8", "142.250.1.1", "203.0.113.9", "2607:f8b0::1", "2600:1700::9", "2a00:1450:4001::1",
              "1.1.1.1", "9.255.255.255", "11.0.0.0", "172.15.255.255", "172.32.0.0", "100.63.255.255", "100.128.0.0",
              "fe80::1%en0", "::ffff:10.0.0.1", "::ffff:142.250.1.1", "64:ff9b::a00:1", "2002:a00:1::1", "2001::1"]:
        if a not in seen:
            seen.add(a)
            yield a

for a in candidates():
    try:
        v = media.public(ipaddress.ip_address(a))
    except ValueError:
        v = None
    out["public"].append({"addr": a, "python": v})
json.dump(out, sys.stdout, indent=1, sort_keys=True)
print()
