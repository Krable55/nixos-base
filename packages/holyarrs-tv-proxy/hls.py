"""Pure HLS handling: parse an upstream master, pick one rendition pair, and re-emit playlists.

Nothing here does I/O. Upstream text is never copied out: every emitted value is parsed first.
"""
import posixpath
import re
from collections import namedtuple

ATTRIBUTE = re.compile(r'([A-Z0-9-]{1,64})=("[^"\r\n]*"|[^",\r\n]*)(?:,|$)')
VIDEO_CODEC = re.compile(r"avc1\.[0-9A-Fa-f]{6}")
AUDIO_CODEC = re.compile(r"mp4a\.40\.(?:2|5|29)")
RESOLUTION = re.compile(r"([1-9][0-9]{0,3})x([1-9][0-9]{0,3})")
BANDWIDTH = re.compile(r"[1-9][0-9]{0,8}")
FRAME_RATE = re.compile(r"[0-9]{1,3}(?:\.[0-9]{1,6})?")
WORD = re.compile(r"[\w-]+")  # a hyphenated compound is one word: "non-original" is not "original"
LOWEST, HIGHEST, TARGET = 360, 720, 720  # lines
WIDEST = 4096
MOST_BANDWIDTH = 4_000_000
MOST_FRAMES = 60


def landscape(width, height):
    """True for width / height of at least 3:2; anything narrower is never previewed."""
    return 2 * width >= 3 * height

# video and audio_uri are as written in the master; audio_uri is None when the variant carries its sound.
Choice = namedtuple("Choice", "width height bandwidth codecs video audio_uri audio")


class Refused(Exception):
    """A playlist or URI may not be used. Its one argument is a fixed reason, safe to log."""


def lines(body):
    """The lines of a playlist's bytes."""
    try:
        text = body.decode("utf-8")
    except UnicodeError:
        raise Refused("encoding") from None
    found = [line.rstrip("\r") for line in text.split("\n")]
    if "\0" in text or found[0] != "#EXTM3U":
        raise Refused("not a playlist")
    return found


def attributes(text):
    """An attribute list as a dict (quotes removed), or None unless every character of it parses."""
    found, position = {}, 0
    while position < len(text):
        match = ATTRIBUTE.match(text, position)
        if not match or match[1] in found:
            return None
        value = match[2]
        found[match[1]] = value[1:-1] if value.startswith('"') else value
        position = match.end()
    return found


def audio_preference(media):
    """Sort key of an audio rendition: original, then English, then DEFAULT, then AUTOSELECT."""
    language = media.get("LANGUAGE", "").lower()
    return ("original" not in WORD.findall(media.get("NAME", "").lower()),
            not (language == "en" or language.startswith("en-")),
            media.get("DEFAULT") != "YES", media.get("AUTOSELECT") != "YES")


def candidate(variant, uri, renditions):
    """The Choice this variant offers, or None."""
    codecs = variant.get("CODECS", "").split(",")
    video = [codec for codec in codecs if VIDEO_CODEC.fullmatch(codec)]
    audio = [codec for codec in codecs if AUDIO_CODEC.fullmatch(codec)]
    size = RESOLUTION.fullmatch(variant.get("RESOLUTION", ""))
    bandwidth = variant.get("BANDWIDTH", "")
    rate = variant.get("FRAME-RATE", "0")
    if len(video) != 1 or len(audio) != 1 or len(codecs) != 2 or not size:
        return None
    width, height = int(size[1]), int(size[2])
    if not (LOWEST <= height <= HIGHEST and width <= WIDEST and landscape(width, height)
            and BANDWIDTH.fullmatch(bandwidth) and int(bandwidth) <= MOST_BANDWIDTH
            and FRAME_RATE.fullmatch(rate) and float(rate) <= MOST_FRAMES
            and uri and not uri.startswith("#")):
        return None
    audio_uri = None
    if "AUDIO" in variant:
        group = [media for media in renditions if media.get("GROUP-ID") == variant["AUDIO"] and media.get("URI")]
        if not group:
            return None
        # min() keeps the first listed among equals.
        audio_uri = min(group, key=audio_preference)["URI"]
    return Choice(width, height, int(bandwidth), video[0] + "," + audio[0], uri, audio_uri, True)


def preference(choice):
    # The aspect is compared to one decimal: encoders round widths, and 854x480 is 16:9.
    return (round(abs(choice.width / choice.height - 16 / 9), 1),
            abs(choice.height - TARGET), choice.bandwidth)


def select(body):
    """The Choice to play from a master playlist's bytes, or None."""
    try:
        found = lines(body)
    except Refused:
        return None
    renditions, variants = [], []
    for number, line in enumerate(found):
        tag, _, rest = line.partition(":")
        if tag == "#EXT-X-MEDIA":
            media = attributes(rest)
            if media and media.get("TYPE") == "AUDIO":
                renditions.append(media)
        elif tag == "#EXT-X-STREAM-INF":
            following = (found[after] for after in range(number + 1, len(found)) if found[after])
            variants.append((attributes(rest), next(following, "")))
    choices = [candidate(variant, uri, renditions) for variant, uri in variants if variant]
    return min(filter(None, choices), key=preference, default=None)


def master(choice):
    """The master playlist the TV gets."""
    out = ["#EXTM3U", "#EXT-X-VERSION:3", "#EXT-X-INDEPENDENT-SEGMENTS"]
    group = ""
    if choice.audio_uri is not None:
        out.append('#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="a",NAME="Audio",DEFAULT=YES,AUTOSELECT=YES,URI="a.m3u8"')
        group = ',AUDIO="a"'
    out.append('#EXT-X-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d,CODECS="%s"%s'
               % (choice.bandwidth, choice.width, choice.height, choice.codecs, group))
    return "\n".join(out + ["v.m3u8", ""])


# No scheme, query, fragment, escape, userinfo or space can be spelled with these.
REFERENCE = re.compile(r"[A-Za-z0-9._~/-]{1,512}")
STREAM = "/api/v1/trailer/stream/%s/"
MOST_SEGMENTS = 1000
LONGEST = 900  # seconds in a whole playlist
LONGEST_SEGMENT = 30
DURATION = re.compile(r"([0-9]{1,2}(?:\.[0-9]{1,9})?),.*")
# Tags re-emitted when their whole value has this form.
NUMBERED = {"#EXT-X-VERSION": re.compile(r"[1-9][0-9]?"),
            "#EXT-X-TARGETDURATION": re.compile(r"[1-9]|[12][0-9]|30"),
            "#EXT-X-MEDIA-SEQUENCE": re.compile(r"[0-9]{1,10}")}
PLAIN = ("#EXT-X-PLAYLIST-TYPE:VOD", "#EXT-X-INDEPENDENT-SEGMENTS", "#EXT-X-DISCONTINUITY")

# text uses local URIs only; segments and init are upstream paths, init None without EXT-X-MAP.
Playlist = namedtuple("Playlist", "text segments init")


def resolve(base, reference, token):
    """The upstream path a reference in the playlist at base names, inside token's stream only."""
    if not REFERENCE.fullmatch(reference) or "//" in reference or reference.endswith("/"):
        raise Refused("reference")
    path = posixpath.normpath(posixpath.join(posixpath.dirname(base), reference))
    if not path.startswith(STREAM % token):
        raise Refused("reference")
    return path


def media(body, path, token, track):
    """The Playlist for a VOD media playlist fetched from path; track is "v" or "a"."""
    out, segments, init = ["#EXTM3U"], [], None
    total, duration, target, ended = 0.0, None, False, False
    for line in lines(body)[1:]:
        tag, _, value = line.partition(":")
        if not line:
            continue
        if ended:
            raise Refused("after the end")
        if not line.startswith("#"):
            if duration is None or len(segments) == MOST_SEGMENTS:
                raise Refused("segments")
            out.append("%s/%d" % (track, len(segments)))
            segments.append(resolve(path, line, token))
            duration = None
        elif tag == "#EXTINF":
            match = DURATION.fullmatch(value)
            if not match or duration is not None or float(match[1]) > LONGEST_SEGMENT:
                raise Refused("duration")
            duration = match[1]
            total += float(duration)
            if total > LONGEST:
                raise Refused("duration")
            out.append("#EXTINF:%s," % duration)
        elif tag in NUMBERED:
            if not NUMBERED[tag].fullmatch(value):
                raise Refused("number")
            target = target or tag == "#EXT-X-TARGETDURATION"
            out.append(line)
        elif tag == "#EXT-X-MAP":
            found = attributes(value)
            if not found or "URI" not in found or "BYTERANGE" in found:
                raise Refused("map")
            named = resolve(path, found["URI"], token)
            if init not in (None, named):
                raise Refused("map")
            init = named
            out.append('#EXT-X-MAP:URI="%s/i"' % track)
        elif tag == "#EXT-X-KEY":
            if (attributes(value) or {}).get("METHOD") != "NONE":
                raise Refused("encrypted")
        elif tag == "#EXT-X-BYTERANGE":
            raise Refused("byte range")
        elif line == "#EXT-X-ENDLIST":
            ended = True
            out.append(line)
        elif line in PLAIN:
            out.append(line)
    if not (ended and target and segments) or duration is not None:
        raise Refused("incomplete")
    return Playlist("\n".join(out + [""]), tuple(segments), init)
