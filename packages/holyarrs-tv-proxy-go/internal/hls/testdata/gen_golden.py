"""Regenerates golden.json from the protected Python oracle (hls.py). Read-only on the oracle.

    python3 -I internal/hls/testdata/gen_golden.py | gzip -9 -n > internal/hls/testdata/golden.json.gz
Run from packages/holyarrs-tv-proxy-go. Deterministic: mutations use a fixed seed.
"""
import json, os, random, sys

here = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(here, "..", "..", "..", "..", "holyarrs-tv-proxy"))
import hls  # noqa: E402

TOKEN = "T" * 32
ROOT = "/api/v1/trailer/stream/%s/" % TOKEN
MASTER = ROOT + "manifest.m3u8"


def fx(name):
    with open(os.path.join(here, name + ".m3u8"), "rb") as h:
        return h.read()


def variant(codecs="avc1.4D401F,mp4a.40.2", resolution="1280x720", bandwidth="1000000", uri="seg/1", extra=',AUDIO="g"'):
    return '#EXT-X-STREAM-INF:BANDWIDTH=%s,CODECS="%s",RESOLUTION=%s%s\n%s\n' % (bandwidth, codecs, resolution, extra, uri)


def rendition(uri="seg/9", group="g", flags=",DEFAULT=YES,AUTOSELECT=YES", name="n", language=None):
    lang = ',LANGUAGE="%s"' % language if language else ""
    return '#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="%s",NAME="%s",URI="%s"%s%s\n' % (group, name, uri, lang, flags)


def pl(*parts):
    return ("#EXTM3U\n" + "".join(parts)).encode()


masters = [fx("master"), fx("master-dubbed"), b"", b"<html>", b"#EXTM3U", b"#EXTM3U\n", b"\xef\xbb\xbf#EXTM3U\n",
           b"#EXTM3U\r\n" + variant(extra="").replace("\n", "\r\n").encode(), pl(variant()) + b"\xff", pl(variant()) + b"\0"]
sizes = ["426x240", "360x640", "640x360", "854x480", "1280x720", "640x480", "960x720", "360x340", "360x360", "718x480",
         "540x360", "720x480", "1080x720", "1920x1080", "5000x720", "4096x720", "4097x720", "0x720", "01280x720", "1280X720"]
for s in sizes:
    masters.append(pl(rendition(), variant(resolution=s)))
for c in ("avc1.4D401F,vp09.00.31.08,mp4a.40.2", "avc1.4D401F,hvc1.1.6.L93", "avc1.4D40,mp4a.40.2", "avc1.4D401F,ac-3",
          "avc1.4D401F,mp4a.40.34", "mp4a.40.2", "avc1.4D401F,mp4a.40.29", "avc1.4D401F,mp4a.40.5", "avc1.4d401f,mp4a.40.2",
          "avc1.4D401F, mp4a.40.2", "avc1.4D401F,mp4a.40.2,", "avc1.4D401F,mp4a.40.2​", "", "avc1.4D401F,avc1.4D401E"):
    masters.append(pl(rendition(), variant(c)))
for b in ("1", "0", "4000000", "4000001", "9" * 9, "9" * 40, "1e6", "-1", "01", "1.5", "", "٣"):
    masters.append(pl(rendition(), variant(bandwidth=b)))
for fr in ("24", "60", "60.5", "60.000001", "0", "1e1", "999", "1000", "24.", ".5", "24.0000001", "٢٤", "25,"):
    masters.append(pl(rendition(), variant(extra=',AUDIO="g",FRAME-RATE=%s' % fr)))
masters += [
    pl(rendition(), variant(uri="#EXT-X-ENDLIST")), pl(rendition(), variant(uri="")), pl(rendition(), variant(uri=" ")),
    pl(rendition(), "#EXT-X-STREAM-INF:BANDWIDTH=1000000,CODECS=\"avc1.4D401F,mp4a.40.2\",RESOLUTION=1280x720,AUDIO=\"g\"\n\n\nseg/x\n"),
    pl(rendition(), "#EXT-X-STREAM-INF:BANDWIDTH=1000000,CODECS=\"avc1.4D401F,mp4a.40.2\",RESOLUTION=1280x720,AUDIO=\"g\"\n#EXT-X-ENDLIST\n"),
    pl(rendition(), "#EXT-X-STREAM-INF:\nseg/x\n"), pl(rendition(), "#EXT-X-STREAM-INF\nseg/x\n"),
    pl(rendition(), variant(extra=',AUDIO="g",BANDWIDTH=1')), pl(rendition(), variant(extra=',AUDIO="g" junk')),
    pl(rendition(), variant(extra=',AUDIO="missing"')), pl(variant("avc1.4D401F", extra="")), pl(variant(extra="")),
    pl(rendition(uri=""), variant()), pl(rendition(flags=""), variant(), variant(resolution="640x360", uri="seg/2")),
    pl(variant(), rendition()), pl(rendition(), rendition("seg/10"), variant()),
    pl(variant(extra=',AUDIO="g",AUDIO="h"'), rendition()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",NAME="n",URI="seg/9",DEFAULT=YES\n', variant()),
    pl('#EXT-X-MEDIA:TYPE=VIDEO,GROUP-ID="g",NAME="n",URI="seg/9"\n', variant()),
    pl('#EXT-X-MEDIA:TYPE="AUDIO",GROUP-ID="g",URI="seg/9"\n', variant()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="seg/9",NAME="n"junk\n', variant()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="seg/9",NAME="n",\n', variant()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="seg/9",name="n"\n', variant()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="seg/9",' + "A" * 65 + '=1\n', variant()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="seg/9",' + "A" * 64 + '=1\n', variant()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="seg/9",X="aé中"\n', variant()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="seg/9",X="a\rb"\n', variant()),
    pl('#EXT-X-MEDIA: TYPE=AUDIO,GROUP-ID="g",URI="seg/9"\n', variant()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="seg/9" \n', variant()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="seg/9",X=\n', variant()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="seg/9",X=a=b\n', variant()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="seg/9",X="a,b",Y=1\n', variant()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="seg/9",X="a""b"\n', variant()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="seg/9",X="a"b\n', variant()),
    pl('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="seg/9",X=a"b\n', variant()),
]
# Audio preference combinations.
names = ["n", "Japanese - original", "original", "Japanese (Original)", "ORIGINAL audio", "Originals", "unoriginal", "Originalton",
         "originally dubbed", "non-original", "original_dub", "origin", "orİginal", "originaĺ", "éoriginal", "original2",
         "x’original", "Original-", "-original", "de original", "ORIGINAL", "orİginal", "ORİGINAL", "Koriginal"]
langs = [None, "en", "en-US", "en-GB", "EN-us", "eng", "en_US", "fr-en", "enm", "ja", "de", "EN", "En-", "en-", "e", "İn"]
flagsets = ["", ",DEFAULT=YES", ",AUTOSELECT=YES", ",DEFAULT=YES,AUTOSELECT=YES", ",DEFAULT=NO", ",DEFAULT=yes"]
rng = random.Random(20260722)
for i in range(400):
    rs = [rendition("seg/r%d" % k, name=rng.choice(names), language=rng.choice(langs), flags=rng.choice(flagsets))
          for k in range(rng.randint(1, 5))]
    masters.append(pl(*rs, variant()))


def mutate(data):
    lines = data.split(b"\n")
    for _ in range(rng.randint(1, 3)):
        kind = rng.randrange(7)
        i = rng.randrange(len(lines))
        if kind == 0 and len(lines) > 2:
            del lines[i]
        elif kind == 1:
            lines.insert(i, lines[rng.randrange(len(lines))])
        elif kind == 2 and lines[i]:
            j = rng.randrange(len(lines[i]))
            lines[i] = lines[i][:j] + bytes([rng.choice(b'",=\r:# 09aZ\\-')]) + lines[i][j + 1:]
        elif kind == 3 and lines[i]:
            j = rng.randrange(len(lines[i]) + 1)
            lines[i] = lines[i][:j] + bytes([rng.choice(b'",=\r:#\x00\xff')]) + lines[i][j:]
        elif kind == 4:
            lines[i] = lines[i] + b"\r"
        elif kind == 5 and lines[i]:
            lines[i] = lines[i][:rng.randrange(len(lines[i]))]
        else:
            lines.insert(i, b"")
    return b"\n".join(lines)


for base in (fx("master"), fx("master-dubbed")):
    for _ in range(300):
        masters.append(mutate(base))


def choice_json(c):
    if c is None:
        return None
    return {"width": c.width, "height": c.height, "bandwidth": c.bandwidth, "codecs": c.codecs, "video": c.video,
            "audio_uri": c.audio_uri}


out = {"masters": [], "resolve": [], "media": []}
for body in masters:
    c = hls.select(body)
    e = {"hex": body.hex(), "choice": choice_json(c)}
    if c:
        e["master"] = hls.master(c)
    out["masters"].append(e)

REFS = ["seg/6", "../x", "seg/../../other/1", "/abs", "https://r1.googlevideo.com/v", "//h/x", "a?b", "a#b", "a\\b",
        "%2e%2e/x", "a b", "a@b", "", ".", "..", "seg//6", "seg/6/", "x" * 513, "x" * 512, "/api/v1/trailer/stream/%s/x" % ("U" * 32),
        "seg/é", "seg/6\n", "60", "./1.ts", "../init.mp4", "seg/./6", "seg/x/../6", "seg/x/../../6", "seg/x/../../../6",
        ROOT + "seg/7", ROOT[:-1], ROOT[:-1] + "/x", ROOT + "../" + "stream/%s/x" % TOKEN, "~", "a~b", "A_b", "a:b", "a+b",
        "a;b", "a,b", "a%b", "-", "--", "../../../../x", ROOT[1:] + "x", "/api/v1/trailer/stream/%s" % TOKEN]
BASES = [MASTER, ROOT + "seg/48", ROOT + "seg/6", ROOT + "a/b/c", ROOT, "/api/v1/trailer/stream/%s/x/y/../z" % TOKEN,
         "//api/v1/trailer/stream/%s/x" % TOKEN, "api/v1/trailer/stream/%s/x" % TOKEN, "", "/", "/api/v1/trailer/stream/" + "U" * 32 + "/x"]
for base in BASES:
    for ref in REFS:
        try:
            r = hls.resolve(base, ref, TOKEN)
            out["resolve"].append({"base": base, "ref": ref, "ok": True, "path": r})
        except hls.Refused:
            out["resolve"].append({"base": base, "ref": ref, "ok": False})


def vod(*lines, head=("#EXTM3U", "#EXT-X-TARGETDURATION:8"), end=("#EXT-X-ENDLIST",)):
    return ("\n".join((*head, *lines, *end)) + "\n").encode()


one = ("#EXTINF:4,", "1")
medias = [fx("video"), fx("audio"), b"", b"#EXTM3U", vod(*one), vod(*one, end=()),
          vod('#EXT-X-MAP:URI="init"', "# seg secret", '#EXT-X-DATERANGE:ID="seg"', "#EXTINF:4.5,SECRET TITLE",
              "#EXT-X-DISCONTINUITY", "7", head=("#EXTM3U", "#EXT-X-VERSION:6", "#EXT-X-TARGETDURATION:8",
              "#EXT-X-MEDIA-SEQUENCE:0", "#EXT-X-PLAYLIST-TYPE:VOD", "#EXT-X-INDEPENDENT-SEGMENTS", "#EXT-X-KEY:METHOD=NONE", "#SECRET")),
          vod(*("#EXTINF:0.9,", "1") * 1000), vod(*("#EXTINF:0.5,", "1") * 1001), vod(*("#EXTINF:30,", "1") * 30),
          vod(*("#EXTINF:30,", "1") * 30, "#EXTINF:1,", "1"), vod(*("#EXTINF:30,", "1") * 30, "#EXTINF:0.000000001,", "1"),
          vod('#EXT-X-KEY:METHOD=AES-128,URI="k"', *one), vod("#EXT-X-KEY:junk", *one), vod("#EXT-X-KEY:METHOD=NONE", *one),
          vod('#EXT-X-KEY:METHOD="NONE"', *one), vod("#EXT-X-KEY", *one), vod("#EXT-X-KEY:", *one),
          vod("#EXT-X-BYTERANGE:10@0", *one), vod("#EXT-X-BYTERANGE", *one), vod("#EXT-X-BYTERANGE:", *one),
          vod('#EXT-X-MAP:URI="i",BYTERANGE="10@0"', *one), vod('#EXT-X-MAP:URI="i"', *one, '#EXT-X-MAP:URI="j"', *one),
          vod('#EXT-X-MAP:URI="i"', *one, '#EXT-X-MAP:URI="i"', *one), vod('#EXT-X-MAP:URI="./i"', *one, '#EXT-X-MAP:URI="i"', *one),
          vod("#EXT-X-MAP:X=1", *one), vod("#EXT-X-MAP", *one), vod("#EXT-X-MAP:", *one), vod("#EXT-X-MAP:URI=i", *one),
          vod('#EXT-X-MAP:URI="https://h/i"', *one), vod('#EXT-X-MAP:URI="i",URI="j"', *one),
          vod("#EXTINF:30.1,", "1"), vod("#EXTINF:nan,", "1"), vod("#EXTINF:4", "1"), vod("1"), vod("#EXTINF:4,"),
          vod("#EXTINF:4,", *one), vod(), vod(*one, head=("#EXTM3U",)), vod(*one, head=("#EXTM3U", "#EXT-X-TARGETDURATION:31")),
          vod(*one, head=("#EXTM3U", "#EXT-X-TARGETDURATION:30")), vod(*one, head=("#EXTM3U", "#EXT-X-TARGETDURATION:0")),
          vod(*one, head=("#EXTM3U", "#EXT-X-TARGETDURATION:08")), vod(*one, head=("#EXTM3U", "#EXT-X-TARGETDURATION:")),
          vod(*one, head=("#EXTM3U", "#EXT-X-TARGETDURATION")), vod(*one, head=("#EXTM3U", "#EXT-X-TARGETDURATION:8", "#EXT-X-TARGETDURATION:9")),
          vod("#EXT-X-VERSION:x", *one), vod("#EXT-X-VERSION:99", *one), vod("#EXT-X-VERSION:100", *one), vod("#EXT-X-VERSION:0", *one),
          vod("#EXT-X-VERSION", *one), vod("#EXT-X-VERSION:3", "#EXT-X-VERSION:4", *one),
          vod("#EXT-X-MEDIA-SEQUENCE:-1", *one), vod("#EXT-X-MEDIA-SEQUENCE:0", *one), vod("#EXT-X-MEDIA-SEQUENCE:9999999999", *one),
          vod("#EXT-X-MEDIA-SEQUENCE:10000000000", *one), vod("#EXTINF:4,", "https://h/x"), vod("#EXTINF:4,", "../x"),
          vod("#EXTINF:4,", "seg/../../x"), vod("#EXTINF:4,", "a b"), vod("#EXTINF:4,", " "),
          vod(*one) + b"#EXTINF:4,\n2\n", vod(*one) + b"\n\n\n", vod(*one) + b"#EXT-X-ENDLIST\n", vod(*one) + b"# c\n",
          vod(*one) + b"\xff", vod(*one) + b"\0", vod(*one)[1:], vod(*one).replace(b"\n", b"\r\n"), vod(*one, end=("#EXT-X-ENDLIST:x",)),
          vod(*one, end=("#EXT-X-ENDLIST", "#EXT-X-ENDLIST")), vod("#EXT-X-ENDLIST", *one, end=()), vod("#EXTINF:4,", end=("#EXT-X-ENDLIST",)),
          vod("#EXT-X-PLAYLIST-TYPE:VOD", "#EXT-X-PLAYLIST-TYPE:EVENT", *one), vod("#EXT-X-PLAYLIST-TYPE:EVENT", *one),
          vod("#EXT-X-INDEPENDENT-SEGMENTS", "#EXT-X-INDEPENDENT-SEGMENTS:x", *one), vod("#EXT-X-DISCONTINUITY:x", *one),
          vod("#EXT-X-DISCONTINUITY", "#EXT-X-DISCONTINUITY", *one), vod("#EXTINF:4.5,a,b", "1"), vod("#EXTINF:04,", "1"),
          vod("#EXTINF:4.,", "1"), vod("#EXTINF:.5,", "1"), vod("#EXTINF:4.1234567890,", "1"), vod("#EXTINF:4.123456789,", "1"),
          vod("#EXTINF:100,", "1"), vod("#EXTINF:4 ,", "1"), vod("#EXTINF: 4,", "1"), vod("#EXTINF:4,\r", "1"),
          vod("#EXTINF:4,é中", "1"), vod("#EXTINF:٤,", "1"), vod("#EXTINF:-4,", "1"), vod("#EXTINF:+4,", "1"),
          vod("#EXTINF:4,x\ry", "1"), vod("#EXTINF:4,", "# c", "1"), vod("#EXTINF:4,", "", "1"), vod("#EXTINF:4,", "#EXT-X-DISCONTINUITY", "1"),
          vod("#EXT-X-STREAM-INF:BANDWIDTH=1", "#EXTINF:4,", "1"), vod("#EXTINF:4,", "seg/1\r"), vod("#EXTINF:4,", "seg/1 "),
          vod("#EXTINF:" + "9," * 3, "1"), b"#EXTM3U\n#EXT-X-TARGETDURATION:8\n#EXTINF:4,\n1\n#EXT-X-ENDLIST",
          b"#EXTM3U\r\r\n#EXT-X-TARGETDURATION:8\n#EXTINF:4,\n1\n#EXT-X-ENDLIST\n", b"#EXTM3U \n#EXT-X-TARGETDURATION:8\n#EXTINF:4,\n1\n#EXT-X-ENDLIST\n",
          b"\xef\xbb\xbf" + vod(*one), b"#EXTM3U\n#EXT-X-TARGETDURATION:8\n#EXTINF:4,\n1\n#EXT-X-ENDLIST\n\xc0\x80",
          b"#EXTM3U\n#EXT-X-TARGETDURATION:8\n#EXTINF:4,\n1\n#EXT-X-ENDLIST\n\xed\xa0\x80",
          b"#EXTM3U\n#EXT-X-TARGETDURATION:8\n#EXTINF:4,\n1\n#EXT-X-ENDLIST\n\xf4\x90\x80\x80"]
for base in (fx("video"), fx("audio")):
    for _ in range(300):
        medias.append(mutate(base))
    for _ in range(100):
        medias.append(mutate(medias[rng.randrange(6, 60)]))
for body in medias:
    for track, path in (("v", ROOT + "seg/48"), ("a", ROOT + "a/b/seg/43"), ("v", MASTER)):
        try:
            p = hls.media(body, path, TOKEN, track)
            out["media"].append({"hex": body.hex(), "path": path, "track": track, "ok": True, "text": p.text,
                                 "segments": list(p.segments), "init": p.init})
        except hls.Refused as e:
            out["media"].append({"hex": body.hex(), "path": path, "track": track, "ok": False, "reason": e.args[0]})
json.dump(out, sys.stdout, sort_keys=True, separators=(",", ":"))
print()
