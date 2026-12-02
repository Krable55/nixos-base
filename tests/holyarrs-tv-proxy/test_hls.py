"""hls.py: pure parsing, variant selection and rewriting, against sanitized live manifests."""
import os
import re
import unittest

import support  # noqa: F401  extends the path
import hls

FIXTURES = os.path.join(os.path.dirname(__file__), "hls")


def fixture(name):
    with open(os.path.join(FIXTURES, name + ".m3u8"), "rb") as handle:
        return handle.read()


GOLDEN = """#EXTM3U
#EXT-X-VERSION:3
#EXT-X-INDEPENDENT-SEGMENTS
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="a",NAME="Audio",DEFAULT=YES,AUTOSELECT=YES,URI="a.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=1169762,RESOLUTION=1280x720,CODECS="avc1.4D401F,mp4a.40.2",AUDIO="a"
v.m3u8
"""


class FixtureTest(unittest.TestCase):
    def test_fixtures_hold_no_key_host_or_token(self):
        for name in ("master", "master-dubbed", "video", "audio"):
            text = fixture(name).decode()
            self.assertIsNone(re.search(r"(?i)googlevideo|hak_|api/v1|https?:|[A-Za-z0-9_-]{32}", text), name)


class SelectTest(unittest.TestCase):
    def test_h1_the_720p_avc_variant_and_its_audio_make_the_golden_master(self):
        choice = hls.select(fixture("master"))
        self.assertEqual((choice.video, choice.audio_uri, choice.width, choice.height, choice.audio),
                         ("seg/48", "seg/43", 1280, 720, True))
        self.assertEqual(hls.master(choice), GOLDEN)

    def test_the_original_audio_of_the_chosen_group_beats_an_earlier_dub(self):
        choice = hls.select(fixture("master-dubbed"))
        self.assertEqual((choice.video, choice.audio_uri), ("seg/6", "seg/4"))
        self.assertEqual(hls.master(choice), GOLDEN)


def variant(codecs="avc1.4D401F,mp4a.40.2", resolution="1280x720", bandwidth="1000000", uri="seg/1",
            extra=',AUDIO="g"'):
    return '#EXT-X-STREAM-INF:BANDWIDTH=%s,CODECS="%s",RESOLUTION=%s%s\n%s\n' % (
        bandwidth, codecs, resolution, extra, uri)


def rendition(uri="seg/9", group="g", flags=",DEFAULT=YES,AUTOSELECT=YES"):
    return '#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="%s",NAME="n",URI="%s"%s\n' % (group, uri, flags)


def playlist(*parts):
    return ("#EXTM3U\n" + "".join(parts)).encode()


def spoken(uri, name="n", language=None, group="g", flags=""):
    extra = ',LANGUAGE="%s"' % language if language else ""
    return '#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="%s",NAME="%s",URI="%s"%s%s\n' % (group, name, uri, extra, flags)


def sound(*renditions):
    return hls.select(playlist(*renditions, variant())).audio_uri


class FilterTest(unittest.TestCase):
    def chosen(self, *parts):
        choice = hls.select(playlist(rendition(), *parts))
        return choice and choice.video

    def test_h2_without_an_avc_variant_there_is_no_choice(self):
        self.assertIsNone(self.chosen(variant("vp09.00.31.08,mp4a.40.2"), variant("av01.0.05M.08,mp4a.40.2")))
        for codecs in ("avc1.4D401F,vp09.00.31.08,mp4a.40.2", "avc1.4D401F,hvc1.1.6.L93", "avc1.4D40,mp4a.40.2",
                       "avc1.4D401F,ac-3", "avc1.4D401F,mp4a.40.34", "mp4a.40.2"):
            self.assertIsNone(self.chosen(variant(codecs)), codecs)

    def test_h3_only_landscape_of_at_least_360_lines_is_chosen(self):
        small = variant(resolution="426x240", uri="seg/small")
        tall = variant(resolution="360x640", uri="seg/tall")
        wide = variant(resolution="640x360", uri="seg/wide")
        self.assertEqual(self.chosen(small, tall, wide), "seg/wide")
        self.assertIsNone(self.chosen(small, tall))

    def test_16_9_is_accepted(self):
        for size in ("640x360", "854x480", "1280x720"):
            self.assertEqual(self.chosen(variant(resolution=size)), "seg/1", size)

    def test_narrower_than_3_2_is_never_a_fallback(self):
        for size in ("640x480", "960x720", "360x340", "360x360", "360x640", "718x480"):
            self.assertIsNone(self.chosen(variant(resolution=size)), size)

    def test_exactly_3_2_is_accepted(self):
        for size in ("540x360", "720x480", "1080x720"):
            self.assertEqual(self.chosen(variant(resolution=size)), "seg/1", size)

    def test_order_is_aspect_then_height_then_bandwidth(self):
        self.assertEqual(self.chosen(variant(resolution="720x480", uri="seg/32"),
                                     variant(resolution="640x360", uri="seg/169")), "seg/169")
        self.assertEqual(self.chosen(variant(resolution="640x360", uri="seg/360"),
                                     variant(resolution="854x480", uri="seg/480")), "seg/480")
        self.assertEqual(self.chosen(variant(bandwidth="900000", uri="seg/more"),
                                     variant(bandwidth="800000", uri="seg/less")), "seg/less")

    def test_limits_on_height_bandwidth_width_and_frame_rate(self):
        for bad in (variant(resolution="1920x1080"), variant(bandwidth="4000001"),
                    variant(resolution="5000x720"), variant(extra=',AUDIO="g",FRAME-RATE=60.5')):
            self.assertIsNone(self.chosen(bad), bad)
        self.assertEqual(self.chosen(variant(bandwidth="4000000", extra=',AUDIO="g",FRAME-RATE=60')), "seg/1")

    def test_default_then_autoselect_then_first_rendition(self):
        def audio(*renditions):
            return hls.select(playlist(*renditions, variant())).audio_uri

        plain = rendition("seg/p", flags="")
        auto = rendition("seg/a", flags=",AUTOSELECT=YES")
        default = rendition("seg/d", flags=",DEFAULT=YES")
        self.assertEqual(audio(plain, auto, default), "seg/d")
        self.assertEqual(audio(plain, auto), "seg/a")
        self.assertEqual(audio(plain, rendition("seg/q", flags="")), "seg/p")

    def test_an_original_marker_beats_english_default_and_autoselect(self):
        dub = spoken("seg/en", "English - dubbed-auto", "en-US", flags=",DEFAULT=YES,AUTOSELECT=YES")
        for name in ("Japanese - original", "original", "Japanese (Original)", "ORIGINAL audio"):
            self.assertEqual(sound(dub, spoken("seg/ja", name, "ja")), "seg/ja", name)

    def test_original_inside_a_longer_word_is_not_a_marker(self):
        for name in ("Originals", "unoriginal", "Originalton", "originally dubbed", "non-original",
                     "original_dub", "origin"):
            self.assertEqual(sound(spoken("seg/first"), spoken("seg/no", name)), "seg/first", name)

    def test_without_an_original_english_beats_default_and_autoselect(self):
        dub = spoken("seg/de", "German - dubbed-auto", "de-DE", flags=",DEFAULT=YES,AUTOSELECT=YES")
        for language in ("en", "en-US", "en-GB", "EN-us"):
            self.assertEqual(sound(dub, spoken("seg/en", language=language)), "seg/en", language)
        for language in ("eng", "en_US", "fr-en", "enm", None):
            self.assertEqual(sound(dub, spoken("seg/no", language=language)), "seg/de", language)

    def test_among_equal_markers_and_languages_the_flags_then_order_decide(self):
        for name, language in (("x - original", "fr"), ("n", "en")):
            plain = spoken("seg/p", name, language)
            auto = spoken("seg/a", name, language, flags=",AUTOSELECT=YES")
            default = spoken("seg/d", name, language, flags=",DEFAULT=YES")
            self.assertEqual(sound(plain, auto, default), "seg/d", name)
            self.assertEqual(sound(plain, auto), "seg/a", name)
            self.assertEqual(sound(plain, spoken("seg/q", name, language)), "seg/p", name)
        self.assertEqual(sound(spoken("seg/fr", "x - original", "fr"), spoken("seg/en", "y - original", "en")),
                         "seg/en")

    def test_a_rendition_of_another_group_is_never_chosen(self):
        other = spoken("seg/other", "English - original", "en", group="h", flags=",DEFAULT=YES")
        self.assertEqual(sound(other, spoken("seg/de", language="de")), "seg/de")

    def test_a_malformed_rendition_is_ignored_even_when_original(self):
        good = spoken("seg/de", language="de")
        marked = spoken("seg/bad", "English - original", "en").rstrip("\n")
        for bad in (marked + " junk\n", marked + ',NAME="again"\n', marked + ',X="open\n'):
            self.assertEqual(sound(bad, good), "seg/de", bad)

    def test_a_variant_without_a_usable_audio_rendition_is_skipped(self):
        self.assertIsNone(self.chosen(variant(extra=',AUDIO="missing"')))
        self.assertIsNone(self.chosen(variant("avc1.4D401F")))
        self.assertIsNone(self.chosen(variant("avc1.4D401F", extra="")))

    def test_a_muxed_variant_has_sound_and_no_audio_playlist(self):
        choice = hls.select(playlist(variant(extra="")))
        self.assertEqual((choice.audio_uri, choice.audio), (None, True))
        text = hls.master(choice)
        self.assertNotIn("EXT-X-MEDIA", text)
        self.assertNotIn("AUDIO", text)

    def test_h8_injected_or_oversize_attributes_refuse_the_variant(self):
        for bad in (variant('avc1.64001f\\"\nhttp://x'), variant('avc1.64001f",X="y'),
                    variant(bandwidth="9" * 40), variant(bandwidth="1e6"), variant(resolution="1280x720x1"),
                    variant(extra=',AUDIO="g",BANDWIDTH=1'), variant(extra=',AUDIO="g" junk'),
                    variant(uri="#EXT-X-ENDLIST")):
            self.assertIsNone(self.chosen(bad), bad)

    def test_h7_a_master_that_is_not_a_playlist_gives_no_choice(self):
        good = playlist(rendition(), variant())
        self.assertIsNotNone(hls.select(good))
        for bad in (good + b"\xff", good + b"\0", good[1:], b"", b"<html>"):
            self.assertIsNone(hls.select(bad), bad)


TOKEN = "T" * 32
ROOT = "/api/v1/trailer/stream/%s/" % TOKEN
MASTER = ROOT + "manifest.m3u8"
HEAD = ("#EXTM3U", "#EXT-X-TARGETDURATION:8")


def vod(*lines, head=HEAD, end=("#EXT-X-ENDLIST",)):
    return ("\n".join((*head, *lines, *end)) + "\n").encode()


def parse(body, track="v"):
    return hls.media(body, ROOT + "seg/48", TOKEN, track)


class ResolveTest(unittest.TestCase):
    def test_h4_only_plain_references_inside_this_stream_are_followed(self):
        self.assertEqual(hls.resolve(MASTER, "seg/6", TOKEN), ROOT + "seg/6")
        for bad in ("../x", "seg/../../other/1", "/abs", "https://r1.googlevideo.com/v", "//h/x", "a?b", "a#b",
                    "a\\b", "%2e%2e/x", "a b", "a@b", "", ".", "..", "seg//6", "seg/6/", "x" * 513,
                    "/api/v1/trailer/stream/%s/x" % ("U" * 32), "seg/\u00e9", "seg/6\n"):
            with self.assertRaises(hls.Refused, msg=bad):
                hls.resolve(MASTER, bad, TOKEN)

    def test_h5_references_resolve_against_the_containing_playlist(self):
        golden = ((MASTER, "seg/48", ROOT + "seg/48"),
                  (ROOT + "seg/48", "60", ROOT + "seg/60"),
                  (ROOT + "seg/6", "0", ROOT + "seg/0"),
                  (ROOT + "seg/6", "./1.ts", ROOT + "seg/1.ts"),
                  (ROOT + "seg/6", "../init.mp4", ROOT + "init.mp4"),
                  (MASTER, ROOT + "seg/7", ROOT + "seg/7"))
        for base, reference, expected in golden:
            self.assertEqual(hls.resolve(base, reference, TOKEN), expected)


class MediaTest(unittest.TestCase):
    def test_h6_the_fixtures_are_rewritten_to_local_indices_only(self):
        for name, track, base, first in (("video", "v", "seg/48", 60), ("audio", "a", "seg/43", 84)):
            found = hls.media(fixture(name), ROOT + base, TOKEN, track)
            self.assertEqual(found.segments, tuple(ROOT + "seg/%d" % n for n in range(first, first + 24)))
            self.assertIsNone(found.init)
            expected = fixture(name).decode().split("\n")
            uris = [i for i, line in enumerate(expected) if line and not line.startswith("#")]
            for index, position in enumerate(uris):
                expected[position] = "%s/%d" % (track, index)
            self.assertEqual(found.text, "\n".join(expected))

    def test_h6_unknown_tags_comments_and_titles_are_dropped(self):
        found = parse(vod('#EXT-X-MAP:URI="init"', "# seg secret", "#EXT-X-DATERANGE:ID=\"seg\"",
                          "#EXTINF:4.5,SECRET TITLE", "#EXT-X-DISCONTINUITY", "7",
                          head=("#EXTM3U", "#EXT-X-VERSION:6", "#EXT-X-TARGETDURATION:8",
                                "#EXT-X-MEDIA-SEQUENCE:0", "#EXT-X-PLAYLIST-TYPE:VOD",
                                "#EXT-X-INDEPENDENT-SEGMENTS", "#EXT-X-KEY:METHOD=NONE", "#SECRET")))
        self.assertEqual(found.text.split("\n"), [
            "#EXTM3U", "#EXT-X-VERSION:6", "#EXT-X-TARGETDURATION:8", "#EXT-X-MEDIA-SEQUENCE:0",
            "#EXT-X-PLAYLIST-TYPE:VOD", "#EXT-X-INDEPENDENT-SEGMENTS", '#EXT-X-MAP:URI="v/i"',
            "#EXTINF:4.5,", "#EXT-X-DISCONTINUITY", "v/0", "#EXT-X-ENDLIST", ""])
        self.assertEqual((found.init, found.segments), (ROOT + "seg/init", (ROOT + "seg/7",)))

    def test_h7_refusals(self):
        one = ("#EXTINF:4,", "1")
        self.assertEqual(len(parse(vod(*one)).segments), 1)
        self.assertEqual(len(parse(vod(*("#EXTINF:0.9,", "1") * 1000)).segments), 1000)
        self.assertEqual(len(parse(vod(*("#EXTINF:30,", "1") * 30)).segments), 30)
        bad = {
            "live": vod(*one, end=()),
            "encrypted": vod('#EXT-X-KEY:METHOD=AES-128,URI="k"', *one),
            "unparsed key": vod("#EXT-X-KEY:junk", *one),
            "byte range": vod("#EXT-X-BYTERANGE:10@0", *one),
            "map byte range": vod('#EXT-X-MAP:URI="i",BYTERANGE="10@0"', *one),
            "two maps": vod('#EXT-X-MAP:URI="i"', *one, '#EXT-X-MAP:URI="j"', *one),
            "map without URI": vod("#EXT-X-MAP:X=1", *one),
            "too many": vod(*("#EXTINF:0.5,", "1") * 1001),
            "too long": vod(*("#EXTINF:30,", "1") * 30, "#EXTINF:1,", "1"),
            "long segment": vod("#EXTINF:30.1,", "1"),
            "bad duration": vod("#EXTINF:nan,", "1"),
            "no comma": vod("#EXTINF:4", "1"),
            "no duration": vod("1"),
            "no URI": vod("#EXTINF:4,"),
            "twice": vod("#EXTINF:4,", *one),
            "empty": vod(),
            "no target": vod(*one, head=("#EXTM3U",)),
            "long target": vod(*one, head=("#EXTM3U", "#EXT-X-TARGETDURATION:31")),
            "bad version": vod("#EXT-X-VERSION:x", *one),
            "bad sequence": vod("#EXT-X-MEDIA-SEQUENCE:-1", *one),
            "bad URI": vod("#EXTINF:4,", "https://h/x"),
            "after the end": vod(*one) + b"#EXTINF:4,\n2\n",
            "utf-8": vod(*one) + b"\xff",
            "nul": vod(*one) + b"\0",
            "magic": vod(*one)[1:],
        }
        for name, body in bad.items():
            with self.assertRaises(hls.Refused, msg=name):
                parse(body)


if __name__ == "__main__":
    unittest.main()
