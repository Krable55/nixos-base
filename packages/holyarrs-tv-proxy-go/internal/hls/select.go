package hls

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	videoCodec = regexp.MustCompile(`^avc1\.[0-9A-Fa-f]{6}$`)
	audioCodec = regexp.MustCompile(`^mp4a\.40\.(?:2|5|29)$`)
	resolution = regexp.MustCompile(`^([1-9][0-9]{0,3})x([1-9][0-9]{0,3})$`)
	bandwidth  = regexp.MustCompile(`^[1-9][0-9]{0,8}$`)
	frameRate  = regexp.MustCompile(`^[0-9]{1,3}(?:\.[0-9]{1,6})?$`)
)

// Choice is the rendition pair to play. Video and AudioURI are as written in
// the master (references to be resolved, never emitted). AudioURI is empty
// and SeparateAudio false when the variant carries its own sound.
type Choice struct {
	Width, Height, Bandwidth int
	// Codecs is "<avc1.XXXXXX>,<mp4a.40.N>", the video codec first.
	Codecs        string
	Video         string
	AudioURI      string
	SeparateAudio bool
}

// landscape is width / height of at least 3:2; anything narrower is never previewed.
func landscape(width, height int) bool { return 2*width >= 3*height }

// audioKey sorts a rendition: original, then English, then DEFAULT, then
// AUTOSELECT. A false field sorts first.
func audioKey(media map[string]string) [4]bool {
	original := false
	for _, w := range words(lower(media["NAME"])) {
		if w == "original" {
			original = true
		}
	}
	language := lower(media["LANGUAGE"])
	english := language == "en" || strings.HasPrefix(language, "en-")
	return [4]bool{!original, !english, media["DEFAULT"] != "YES", media["AUTOSELECT"] != "YES"}
}

func keyLess(a, b [4]bool) bool {
	for i := range a {
		if a[i] != b[i] {
			return !a[i]
		}
	}
	return false
}

func candidate(variant map[string]string, uri string, renditions []map[string]string) (Choice, bool) {
	codecs := strings.Split(variant["CODECS"], ",")
	var video, audio []string
	for _, c := range codecs {
		if videoCodec.MatchString(c) {
			video = append(video, c)
		}
		if audioCodec.MatchString(c) {
			audio = append(audio, c)
		}
	}
	size := resolution.FindStringSubmatch(variant["RESOLUTION"])
	bw := variant["BANDWIDTH"]
	rate, hasRate := variant["FRAME-RATE"]
	if !hasRate {
		rate = "0"
	}
	if len(video) != 1 || len(audio) != 1 || len(codecs) != 2 || size == nil {
		return Choice{}, false
	}
	width, _ := strconv.Atoi(size[1])
	height, _ := strconv.Atoi(size[2])
	if !(Lowest <= height && height <= Highest && width <= MaxWidth && landscape(width, height) &&
		bandwidth.MatchString(bw) && frameRate.MatchString(rate) && uri != "" && !strings.HasPrefix(uri, "#")) {
		return Choice{}, false
	}
	bandwidthValue, _ := strconv.Atoi(bw)
	if bandwidthValue > MaxBandwidth {
		return Choice{}, false
	}
	if f, _ := strconv.ParseFloat(rate, 64); f > MaxFrameRate {
		return Choice{}, false
	}
	choice := Choice{Width: width, Height: height, Bandwidth: bandwidthValue, Codecs: video[0] + "," + audio[0], Video: uri}
	if group, wanted := variant["AUDIO"]; wanted {
		var best map[string]string
		for _, media := range renditions {
			if media["GROUP-ID"] != group || media["URI"] == "" {
				continue
			}
			// The first listed among equals wins.
			if best == nil || keyLess(audioKey(media), audioKey(best)) {
				best = media
			}
		}
		if best == nil {
			return Choice{}, false
		}
		choice.AudioURI, choice.SeparateAudio = best["URI"], true
	}
	return choice, true
}

// round1 is Python's round(x, 1): correctly rounded, ties to even.
func round1(x float64) float64 {
	f, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 1, 64), 64)
	return f
}

type rank struct {
	aspect         float64
	height, bandwi int
}

// The aspect is compared to one decimal: encoders round widths, and 854x480 is 16:9.
func preference(c Choice) rank {
	aspect := float64(c.Width)/float64(c.Height) - 16.0/9
	if aspect < 0 {
		aspect = -aspect
	}
	height := c.Height - Target
	if height < 0 {
		height = -height
	}
	return rank{round1(aspect), height, c.Bandwidth}
}

func (a rank) less(b rank) bool {
	if a.aspect != b.aspect {
		return a.aspect < b.aspect
	}
	if a.height != b.height {
		return a.height < b.height
	}
	return a.bandwi < b.bandwi
}

// Select is the Choice to play from a master playlist's bytes. It reports
// false for anything that is not a playlist or offers no usable pair.
func Select(body []byte) (Choice, bool) {
	found, err := lines(body)
	if err != nil {
		return Choice{}, false
	}
	var renditions []map[string]string
	type pending struct {
		attrs map[string]string
		uri   string
	}
	var variants []pending
	for number, line := range found {
		tag, rest, _ := strings.Cut(line, ":")
		switch tag {
		case "#EXT-X-MEDIA":
			if media, ok := attributes(rest); ok && media["TYPE"] == "AUDIO" {
				renditions = append(renditions, media)
			}
		case "#EXT-X-STREAM-INF":
			uri := ""
			for _, next := range found[number+1:] {
				if next != "" {
					uri = next
					break
				}
			}
			if attrs, ok := attributes(rest); ok {
				variants = append(variants, pending{attrs, uri})
			}
		}
	}
	var best Choice
	found2 := false
	for _, variant := range variants {
		if len(variant.attrs) == 0 {
			continue
		}
		c, ok := candidate(variant.attrs, variant.uri, renditions)
		if ok && (!found2 || preference(c).less(preference(best))) {
			best, found2 = c, true
		}
	}
	return best, found2
}
