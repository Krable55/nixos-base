package views

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"time"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/text"
)

// The Choose a release list (releases.v2, GET /tv/v2/releases/{scope}): the releases of the newest
// search of a title, a season or a Review download's slot, as cards of fixed codes. Nothing private
// is sent: no release name, Source, info link, verdict, reason text, episode or version label and
// no group name (a group is only an opaque per-start gk- key). A card's id is an rl- handle bound
// to the scope it was listed under.

// ReleasesBytes is the cap of an encoded release list (releases.v2: at most 30 KiB).
const ReleasesBytes = 30 * 1024

// releasesShown is the most cards sent: the first 50 in upstream order.
const releasesShown = 50

// ReleaseIDs issues the rl- handle of an upstream release id listed under scope; "" when refused.
type ReleaseIDs func(id int64, scope string) string

// GroupKeys is a release group's gk- key.
type GroupKeys func(group string) string

// NewGroupKeys is "gk-" and 16 hex digits of an HMAC-SHA256 of the lowercased group under key
// (new at each proxy start). The function keeps its own copy of key.
func NewGroupKeys(key []byte) GroupKeys {
	key = append([]byte(nil), key...)
	return func(group string) string {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(text.Lower(group)))
		return "gk-" + hex.EncodeToString(mac.Sum(nil))[:16]
	}
}

// ReleaseCard is releases.v2's release. Optional numbers are pointers: 0 is a value for age_days.
type ReleaseCard struct {
	ID         string   `json:"id"`
	Quality    string   `json:"quality"`
	Resolution int      `json:"resolution,omitempty"`
	Tags       []string `json:"tags"`
	Size       int64    `json:"size,omitempty"`
	AgeDays    *int64   `json:"age_days,omitempty"`
	Protocol   string   `json:"protocol"`
	Points     *int64   `json:"points,omitempty"`
	Rank       int64    `json:"rank,omitempty"`
	Status     string   `json:"status"`
	Good       bool     `json:"good"`
	Reason     string   `json:"reason"`
	GroupKey   string   `json:"group_key,omitempty"`
	Actions    []string `json:"actions"`
}

// ReleasesResponse is releases.v2's releasesResponse.
type ReleasesResponse struct {
	SchemaVersion int           `json:"schema_version"`
	GeneratedAt   string        `json:"generated_at"`
	Scope         string        `json:"scope"`
	Building      bool          `json:"building"`
	RulesChanged  bool          `json:"rules_changed"`
	AllCount      int64         `json:"all_count"`
	GoodCount     int           `json:"good_count"`
	EmptyReason   string        `json:"empty_reason,omitempty"`
	Releases      []ReleaseCard `json:"releases"`
}

// NoStore is true (Cache-Control: no-store); the proxy itself keeps an answer fresh for 2 s.
func (*ReleasesResponse) NoStore() bool { return true }

// CORS is true: the TV page (Origin "null") reads it.
func (*ReleasesResponse) CORS() bool { return true }

// upstreamRelease is what a card is made of; every other upstream field is never read.
type upstreamRelease struct {
	id, size, rank, points int64
	hasPoints              bool
	state, protocol, step  string
	passed, needsForce     bool
	published              time.Time
	reasons                []releaseReason
	read                   map[string]any
}

type releaseReason struct{ code, effect string }

// ReleaseList is the parsed upstream list.
type ReleaseList struct {
	releases     []upstreamRelease
	total        int64
	running      bool
	rulesChanged bool
	searched     bool // last_search is present: a search ran and found nothing listable
}

// ReleasesSpec is the release list of Library title titleID under scope; query is "",
// "season=S" or "slot_id=SL". The part is named by the TV scope, never by an upstream id.
func ReleasesSpec(scope string, titleID int64, query string) Spec {
	path := "/api/v1/titles/" + strconv.FormatInt(titleID, 10) + "/releases?"
	if query != "" {
		path += query + "&"
	}
	return Spec{"releases " + scope, path + "limit=100", func(raw any) any { return nilless(parseReleases(raw)) }}
}

func parseReleases(raw any) *ReleaseList {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if _, ok := obj["releases"].([]any); !ok {
		return nil
	}
	out := &ReleaseList{rulesChanged: obj["rules_changed"] == true}
	out.total, _ = downloadWhole(obj["total"], 0, downloadBytesCap)
	running, _ := obj["running_job_ids"].([]any)
	out.running = len(running) > 0
	_, out.searched = obj["last_search"].(map[string]any)
	for _, r := range objects(obj["releases"]) {
		id, ok := downloadWhole(r["id"], 1, downloadBytesCap)
		if !ok {
			continue
		}
		u := upstreamRelease{id: id, state: str(r["state"]), protocol: str(r["protocol"]), step: str(r["step"]),
			passed: r["passed"] == true, needsForce: r["needs_force"] == true}
		u.size, _ = downloadWhole(r["size"], 1, downloadBytesCap)
		u.rank, _ = downloadWhole(r["rank"], 1, 100000)
		u.points, u.hasPoints = downloadWhole(r["points"], -100000, 100000)
		if s, ok := r["published_at"].(string); ok {
			u.published, _ = time.Parse(time.RFC3339Nano, s)
		}
		for _, x := range objects(r["reasons"]) {
			u.reasons = append(u.reasons, releaseReason{code: str(x["code"]), effect: str(x["effect"])})
		}
		u.read, _ = r["read"].(map[string]any)
		out.releases = append(out.releases, u)
	}
	return out
}

// releaseStatus is releases.v2 "Status"; "" for a state outside the table.
func releaseStatus(u upstreamRelease) string {
	switch u.state {
	case "chosen", "held":
		return u.state
	case "turned_down":
		return "never"
	case "seen", "judged", "passed_over":
		return "available"
	case "refused":
		for _, r := range u.reasons {
			if r.code == "hard.blocked_group" && r.effect == "fail" {
				return "blocked"
			}
		}
		return "refused"
	}
	return ""
}

// releaseReasons is releases.v2 "Reason": upstream code to TV code.
var releaseReasons = map[string]string{
	"rank.first": "best", "rank.lost": "ranked_lower",
	"better.not_better": "not_better", "better.lower_step": "not_better", "better.good_enough_already": "not_better",
	"wait.hold": "waiting", "wait.language_hold": "waiting",
	"step.not_allowed": "quality_not_allowed", "step.none": "quality_not_allowed",
	"hard.size": "wrong_size", "hard.size_mismatch": "wrong_size",
	"hard.language": "wrong_language", "hard.french_version": "wrong_language", "better.language": "wrong_language",
	"better.french_version": "wrong_language",
	"hard.seeders":          "few_seeders", "hard.seeders_claimed": "few_seeders",
	"hard.gate": "not_released_yet", "hard.never": "rule_never", "hard.safety": "unsafe",
	"points.below_min": "low_score", "better.under_min": "low_score",
	"match.none": "no_match", "match.title": "no_match", "match.no_wanted_slot": "no_match",
	"match.needs_hand_pick": "no_match", "match.year_near": "no_match",
	"hard.blocked_group": "group_blocked", "hard.turned_down": "never_pick",
}

// releaseReason is the code of the primary reason (the first fail, else the first hold, else the
// first rank.*); a turned-down release is always never_pick. Reason text is never read.
func releaseReasonOf(u upstreamRelease) string {
	if u.state == "turned_down" {
		return "never_pick"
	}
	primary := ""
	for _, pick := range []func(releaseReason) bool{
		func(r releaseReason) bool { return r.effect == "fail" },
		func(r releaseReason) bool { return r.effect == "hold" },
		func(r releaseReason) bool { return strings.HasPrefix(r.code, "rank.") },
	} {
		for _, r := range u.reasons {
			if pick(r) {
				primary = r.code
				break
			}
		}
		if primary != "" {
			break
		}
	}
	if code, ok := releaseReasons[primary]; ok {
		return code
	}
	return "other"
}

var releaseQuality = regexp.MustCompile(`^[a-z0-9_]{1,24}\z`)

// The tag allowlist (releases.v2): upstream read token, lowercased, to TV tag.
var (
	releaseResolutions = map[int64]string{2160: "2160p", 1080: "1080p", 720: "720p", 480: "480p"}
	releaseSources     = map[string]string{"bluray": "BluRay", "remux": "Remux", "webdl": "WEB-DL", "webrip": "WEBRip",
		"hdtv": "HDTV", "dvd": "DVD"}
	releaseCodecs = map[string]string{"hevc": "HEVC", "x265": "HEVC", "h265": "HEVC", "avc": "AVC", "x264": "AVC",
		"h264": "AVC", "av1": "AV1"}
	releaseHDR    = map[string]string{"hdr": "HDR", "hdr10": "HDR", "hdr10+": "HDR10+", "dv": "DV", "hlg": "HLG"}
	releaseAudios = map[string]string{"truehd": "TrueHD", "dtshd": "DTS-HD MA", "dts-hd ma": "DTS-HD MA", "dts": "DTS",
		"ddp": "DD+", "eac3": "DD+", "dd": "DD", "ac3": "DD", "aac": "AAC", "flac": "FLAC"}
	releaseChannels = map[string]string{"7.1": "7.1", "5.1": "5.1", "2.0": "2.0"}
)

const releaseTagCap = 6

// releaseTags are a release's TV tags in the contract's order (resolution, source, codec, HDR,
// audio, channels, PROPER), unique, at most 6. Any other token is dropped.
func releaseTags(read map[string]any) (tags []string, resolution int) {
	tags = []string{}
	add := func(t string) {
		for _, x := range tags {
			if x == t {
				return
			}
		}
		tags = append(tags, t)
	}
	lower := func(k string) string { return strings.ToLower(str(read[k])) }
	if n, ok := downloadWhole(read["resolution"], 1, 10000); ok && releaseResolutions[n] != "" {
		add(releaseResolutions[n])
		resolution = int(n)
	}
	if t := releaseSources[lower("source")]; t != "" {
		add(t)
	}
	if t := releaseCodecs[lower("codec")]; t != "" {
		add(t)
	}
	if list, ok := read["hdr"].([]any); ok {
		for _, h := range list {
			if t := releaseHDR[strings.ToLower(str(h))]; t != "" {
				add(t)
			}
		}
	}
	if read["atmos"] == true {
		add("Atmos")
	}
	if t := releaseAudios[lower("audio")]; t != "" {
		add(t)
	}
	if t := releaseChannels[str(read["channels"])]; t != "" {
		add(t)
	}
	if read["proper"] == true {
		add("PROPER")
	}
	return tags[:min(len(tags), releaseTagCap)], resolution
}

// releaseAgeCap is the oldest age_days sent.
const releaseAgeCap = 36500

// releaseCard is one card, or ok false for a release left out (a state outside the table, or no
// handle could be issued).
func releaseCard(scope string, u upstreamRelease, at time.Time, allowed Allowed, ids ReleaseIDs, groups GroupKeys) (ReleaseCard, bool) {
	status := releaseStatus(u)
	if status == "" {
		return ReleaseCard{}, false
	}
	h := ids(u.id, scope)
	if h == "" {
		return ReleaseCard{}, false
	}
	c := ReleaseCard{ID: h, Quality: "other", Protocol: "other", Status: status, Size: u.size,
		Good: u.passed && u.state != "turned_down", Reason: releaseReasonOf(u), Actions: []string{}}
	if releaseQuality.MatchString(u.step) {
		c.Quality = u.step
	}
	c.Tags, c.Resolution = releaseTags(u.read)
	if !u.published.IsZero() {
		days := int64(at.Sub(u.published) / (24 * time.Hour))
		if at.Before(u.published) {
			days = 0
		}
		if days <= releaseAgeCap {
			c.AgeDays = &days
		}
	}
	if u.protocol == "usenet" || u.protocol == "torrent" {
		c.Protocol = u.protocol
	}
	// points and rank describe a ranked release only.
	if u.rank >= 1 {
		c.Rank = u.rank
		if u.hasPoints {
			p := u.points
			c.Points = &p
		}
	}
	group := str(u.read["group"])
	if group != "" {
		c.GroupKey = groups(group)
	}
	open := status != "never" && status != "blocked"
	if (status == "available" || status == "held") && !u.needsForce && allowed("releases.pick") {
		c.Actions = append(c.Actions, "pick")
	}
	if open && allowed("releases.never") {
		c.Actions = append(c.Actions, "never")
	}
	if open && group != "" && allowed("releases.block_group") {
		c.Actions = append(c.Actions, "block")
	}
	return c, true
}

// BuildReleases is the release list of scope from its fetched part (a *ReleaseList), with its
// encoding. ErrUnavailable if the part holds no list.
func BuildReleases(scope string, part Part, allowed Allowed, ids ReleaseIDs, groups GroupKeys) (*ReleasesResponse, []byte, error) {
	return buildReleases(scope, part, allowed, ids, groups, ReleasesBytes)
}

// buildReleases is BuildReleases with the encoded-size limit as an argument: cards are dropped
// from the end until the answer fits; counts stay.
func buildReleases(scope string, part Part, allowed Allowed, ids ReleaseIDs, groups GroupKeys, limit int) (*ReleasesResponse, []byte, error) {
	list, ok := part.Value.(*ReleaseList)
	if !ok || allowed == nil || ids == nil || groups == nil {
		return nil, nil, ErrUnavailable
	}
	stamp, _ := Envelope(map[string]Part{"releases": part}, false)
	at, _ := time.Parse(time.RFC3339, stamp)
	r := &ReleasesResponse{SchemaVersion: 2, GeneratedAt: stamp, Scope: scope, Building: list.running,
		RulesChanged: list.rulesChanged, AllCount: list.total, Releases: []ReleaseCard{}}
	for _, u := range list.releases {
		if u.passed && u.state != "turned_down" {
			r.GoodCount++
		}
		if len(r.Releases) == releasesShown {
			continue
		}
		if c, ok := releaseCard(scope, u, at, allowed, ids, groups); ok {
			r.Releases = append(r.Releases, c)
		}
	}
	if len(r.Releases) == 0 {
		r.EmptyReason = "nothing_found"
		if list.total == 0 && !list.searched {
			r.EmptyReason = "not_searched"
		}
	}
	for {
		body, err := contract.Encode(r)
		if err != nil || len(body) <= limit || len(r.Releases) == 0 {
			if err == nil && len(body) > limit {
				return nil, nil, ErrTooLarge
			}
			return r, body, err
		}
		r.Releases = r.Releases[:len(r.Releases)-1]
	}
}
