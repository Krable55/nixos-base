package hls

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	durationPattern = regexp.MustCompile(`^([0-9]{1,2}(?:\.[0-9]{1,9})?),.*$`)
	// numbered tags are re-emitted when their whole value has this form.
	numbered = map[string]*regexp.Regexp{
		"#EXT-X-VERSION":        regexp.MustCompile(`^[1-9][0-9]?$`),
		"#EXT-X-TARGETDURATION": regexp.MustCompile(`^(?:[1-9]|[12][0-9]|30)$`),
		"#EXT-X-MEDIA-SEQUENCE": regexp.MustCompile(`^[0-9]{1,10}$`),
	}
	// plain tags are re-emitted when the whole line is exactly one of these.
	plain = map[string]bool{
		"#EXT-X-PLAYLIST-TYPE:VOD":    true,
		"#EXT-X-INDEPENDENT-SEGMENTS": true,
		"#EXT-X-DISCONTINUITY":        true,
	}
)

// Playlist is a rewritten VOD media playlist. Text names local paths only
// ("<track>/<index>" and "<track>/i"); Segments and Init are the upstream
// paths those stand for, already confined to the stream. HasInit is false
// when the playlist has no EXT-X-MAP.
type Playlist struct {
	Text     string
	Segments []string
	Init     string
	HasInit  bool
}

// Media rewrites the VOD media playlist fetched from path (an upstream path)
// for token's stream. track is "v" or "a". It refuses live playlists,
// encryption, byte ranges, more than MaxSegments segments, segments longer
// than MaxSegmentSeconds, more than MaxSeconds in all, and any reference
// that is not plain and inside the stream. Unknown tags, comments and EXTINF
// titles are dropped, never copied.
func Media(body []byte, path, token, track string) (Playlist, error) {
	if track != "v" && track != "a" {
		return Playlist{}, refuse("track")
	}
	found, err := lines(body)
	if err != nil {
		return Playlist{}, err
	}
	out := []string{"#EXTM3U"}
	var segments []string
	var init string
	hasInit, hasDuration, hasTarget, ended := false, false, false, false
	total := 0.0
	for _, line := range found[1:] {
		tag, value, _ := strings.Cut(line, ":")
		if line == "" {
			continue
		}
		if ended {
			return Playlist{}, refuse("after the end")
		}
		switch {
		case !strings.HasPrefix(line, "#"):
			if !hasDuration || len(segments) == MaxSegments {
				return Playlist{}, refuse("segments")
			}
			resolved, err := Resolve(path, line, token)
			if err != nil {
				return Playlist{}, err
			}
			out = append(out, track+"/"+strconv.Itoa(len(segments)))
			segments = append(segments, resolved)
			hasDuration = false
		case tag == "#EXTINF":
			m := durationPattern.FindStringSubmatch(value)
			if m == nil || hasDuration {
				return Playlist{}, refuse("duration")
			}
			seconds, _ := strconv.ParseFloat(m[1], 64)
			if seconds > MaxSegmentSeconds {
				return Playlist{}, refuse("duration")
			}
			hasDuration = true
			total += seconds
			if total > MaxSeconds {
				return Playlist{}, refuse("duration")
			}
			out = append(out, "#EXTINF:"+m[1]+",")
		case numbered[tag] != nil:
			if !numbered[tag].MatchString(value) {
				return Playlist{}, refuse("number")
			}
			hasTarget = hasTarget || tag == "#EXT-X-TARGETDURATION"
			out = append(out, line)
		case tag == "#EXT-X-MAP":
			attrs, ok := attributes(value)
			uri, hasURI := attrs["URI"]
			if _, ranged := attrs["BYTERANGE"]; !ok || !hasURI || ranged {
				return Playlist{}, refuse("map")
			}
			named, err := Resolve(path, uri, token)
			if err != nil {
				return Playlist{}, err
			}
			if hasInit && init != named {
				return Playlist{}, refuse("map")
			}
			init, hasInit = named, true
			out = append(out, `#EXT-X-MAP:URI="`+track+`/i"`)
		case tag == "#EXT-X-KEY":
			if attrs, ok := attributes(value); !ok || attrs["METHOD"] != "NONE" {
				return Playlist{}, refuse("encrypted")
			}
		case tag == "#EXT-X-BYTERANGE":
			return Playlist{}, refuse("byte range")
		case line == "#EXT-X-ENDLIST":
			ended = true
			out = append(out, line)
		case plain[line]:
			out = append(out, line)
		}
	}
	if !(ended && hasTarget && len(segments) > 0) || hasDuration {
		return Playlist{}, refuse("incomplete")
	}
	return Playlist{Text: strings.Join(append(out, ""), "\n"), Segments: segments, Init: init, HasInit: hasInit}, nil
}
