package hls

import (
	"fmt"
	"regexp"
)

var emittedCodecs = regexp.MustCompile(`^avc1\.[0-9A-Fa-f]{6},mp4a\.40\.(?:2|5|29)$`)

// Master is the master playlist the TV gets, with local paths only: v.m3u8
// and, when the choice has separate audio, a.m3u8. Every number and the codec
// string are re-validated, so a Choice that Select did not return cannot
// smuggle text into the output.
func Master(c Choice) (string, error) {
	if c.Width < 1 || c.Width > 9999 || c.Height < 1 || c.Height > 9999 || c.Bandwidth < 1 || c.Bandwidth > 999_999_999 ||
		!emittedCodecs.MatchString(c.Codecs) {
		return "", refuse("choice")
	}
	out := "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-INDEPENDENT-SEGMENTS\n"
	group := ""
	if c.SeparateAudio {
		out += `#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="a",NAME="Audio",DEFAULT=YES,AUTOSELECT=YES,URI="a.m3u8"` + "\n"
		group = `,AUDIO="a"`
	}
	out += fmt.Sprintf("#EXT-X-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d,CODECS=\"%s\"%s\nv.m3u8\n", c.Bandwidth, c.Width, c.Height, c.Codecs, group)
	return out, nil
}
