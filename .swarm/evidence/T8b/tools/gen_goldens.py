"""Writes internal/text/testdata/longtoken_python.json from the protected Python PRIVATE.

Usage: python3 -I -B gen_goldens.py <explore.py> <out.json>   (Python 3.14.6, pinned)
private = PRIVATE.search(s); long = PRIVATE's last alternative alone, same flags.
"""
import json, random, re, sys, time

src = open(sys.argv[1]).read()
start = src.index("PRIVATE = re.compile(")
end = src.index("\n", src.index('""")', start))
ns = {"re": re}
exec(src[start:end], ns)
P = ns["PRIVATE"]
alt = P.pattern.rsplit("|", 1)[1].strip()
assert alt == r"(?=[A-Za-z_-]*\d)[A-Za-z0-9_-]{40,}", alt
LT = re.compile(alt, P.flags)

# Same boundary set as the Go test, less the invalid byte (not a Python str).
B = ["a", "Z", "_", "-", "0", "9", "\x00", "\t", "\n", "\x1f", " ", "\x7f",
     "\u0080", "\u0085", "\u009f", " ",
     "٣", "۳", "०", "０", "\U0001d7ce", "᠐",
     "²", "Ⅳ", "①", "İ", "ı", "ſ", "K", "é"]

cases = []
for n in (0, 1, 38, 39, 40, 41, 80):
    for b in B:
        cases += [[["a", n], [b, 1]], [[b, 1], ["a", n]], [["a", n], [b, 1], ["1", 1]],
                  [["-", n], [b, 1]], [[b, 1], ["_", n], [b, 1]],
                  [["a", n // 2], ["7", 1], ["b", n - n // 2], [b, 1]],
                  [["ſ", n], [b, 1]], [["K", n], [b, 1]]]
for n in (20000, 80000):
    for tail in ("", "5", " ", "\x00", "\u0085", "٣", "０", "²"):
        cases.append([["x", n], [tail, 1]])
    cases.append([["x", n // 2], ["8", 1], ["x", n // 2]])
rng = random.Random(8)
for _ in range(400):
    cases.append([[rng.choice(B), rng.choice((1, 2, 5, 13, 20, 39, 40, 41, 60))] for _ in range(rng.randint(1, 6))])

out = []
t0 = time.perf_counter()
for parts in cases:
    s = "".join(t * k for t, k in parts)
    out.append({"parts": parts, "private": bool(P.search(s)), "long": bool(LT.search(s))})
json.dump(out, open(sys.argv[2], "w"), ensure_ascii=True, separators=(",", ":"))
print(f"python {sys.version.split()[0]} goldens={len(out)} long={sum(o['long'] for o in out)} "
      f"private={sum(o['private'] for o in out)} elapsed={time.perf_counter() - t0:.1f}s")
