package stream

import "strings"

// sent maps (track, upstream type) to the type sent (Python SEGMENT_TYPES). The upstream's own
// string is never sent.
var sent = map[Kind]map[string]string{
	Video: {"video/mp2t": "video/mp2t", "video/mp4": "video/mp4", "video/iso.segment": "video/mp4"},
	Audio: {"video/mp2t": "audio/mp2t", "video/mp4": "audio/mp4", "audio/mp4": "audio/mp4",
		"video/iso.segment": "audio/mp4", "audio/aac": "audio/aac"},
}

// segmentType is Python's segment_type: the Content-Type to send for a segment of kind whose
// body starts with first, or false.
func segmentType(kind Kind, h head, first []byte) (string, bool) {
	if kind != Video && kind != Audio {
		return "", false
	}
	if h.ctype != untyped {
		t, ok := sent[kind][h.ctype]
		return t, ok
	}
	if h.status == 206 && !strings.HasPrefix(h.contentRange, "bytes 0-") {
		return "", false // a later part says nothing about the whole
	}
	prefix := "video/"
	if kind == Audio {
		prefix = "audio/"
	}
	if len(first) >= 1 && first[0] == 'G' { // the MPEG-TS sync byte
		return prefix + "mp2t", true
	}
	if len(first) >= 8 {
		if box := string(first[4:8]); box == "ftyp" || box == "styp" || box == "moof" {
			return prefix + "mp4", true
		}
	}
	// Packed audio: an ID3 tag, or an ADTS header.
	if kind == Audio && (len(first) >= 3 && string(first[:3]) == "ID3" ||
		len(first) >= 2 && first[0] == 0xff && first[1]&0xf6 == 0xf0) {
		return "audio/aac", true
	}
	return "", false
}
