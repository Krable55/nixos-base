package views

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
)

// Errors for input the Python route refuses before it asks HolyArrs anything. The builders assume
// nothing of their caller: an identifier or kind the route's grammar does not accept never reaches
// the loader.
var (
	// ErrBadKind: the kind is not movie or show.
	ErrBadKind = errors.New("views: bad title kind")
	// ErrBadID: the TMDB id is not 1 to 18 digits without a leading zero.
	ErrBadID = errors.New("views: bad title id")
	// ErrBadSeason: the season is not 0, or 1 to 3 digits without a leading zero.
	ErrBadSeason = errors.New("views: bad season")
)

var (
	titleIdent  = regexp.MustCompile(`^[1-9][0-9]{0,17}\z`)
	titleSeason = regexp.MustCompile(`^(?:0|[1-9][0-9]{0,2})\z`)
)

// TitleLabeler names a title part from its stage ("page", "extras", "more_from", "reviews",
// "people", "library", "season N", "files N"), kind and TMDB id. The name is what a cache keeps and
// a log shows, so it never contains the title: a keyed digest does.
type TitleLabeler func(stage, kind, ident string) string

// NewTitleLabeler is the Python proxy's label: "title <stage> <16 hex digits>", a keyed digest of
// "kind:ident". The key is new at each start; nothing needs it to last. The labeler keeps its own
// copy of key.
func NewTitleLabeler(key []byte) TitleLabeler {
	key = append([]byte(nil), key...)
	return func(stage, kind, ident string) string {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(kind + ":" + ident))
		return "title " + stage + " " + hex.EncodeToString(mac.Sum(nil))[:16]
	}
}

// titleCheck is the boundary: the kind and id the route would have matched.
func titleCheck(kind, ident string, label TitleLabeler) error {
	if kind != "movie" && kind != "show" {
		return ErrBadKind
	}
	if !titleIdent.MatchString(ident) {
		return ErrBadID
	}
	if label == nil {
		return ErrNoLabeler
	}
	return nil
}

// TitleMainSpec is the page part of a title: the one part a title or a season cannot do without.
// A 404 or 400 for it is final (TitleFinal).
func TitleMainSpec(kind, ident string, label TitleLabeler) (Spec, error) {
	if err := titleCheck(kind, ident, label); err != nil {
		return Spec{}, err
	}
	return Spec{Name: label("page", kind, ident), Path: fmt.Sprintf("/api/v1/metadata/%s/%s?region=%s", kind, ident, Region),
		Parse: titleDetails(kind, ident)}, nil
}

// TitleSpecs are the parts a title page asks for first, together and in this order: the page, the
// outside scores, more from the director or creator, and the reviews.
func TitleSpecs(kind, ident string, label TitleLabeler) ([]Spec, error) {
	main, err := TitleMainSpec(kind, ident, label)
	if err != nil {
		return nil, err
	}
	base := fmt.Sprintf("/api/v1/metadata/%s/%s", kind, ident)
	return []Spec{main,
		{Name: label("extras", kind, ident), Path: fmt.Sprintf("/api/v1/extras/%s/%s", kind, ident), Parse: titleParseExtras},
		{Name: label("more_from", kind, ident), Path: base + "/more-from", Parse: titleParseMoreFrom(kind, ident)},
		{Name: label("reviews", kind, ident), Path: base + "/reviews", Parse: titleParseReviews}}, nil
}

var titleFinalPath = regexp.MustCompile(`^/api/v1/metadata/(?:(?:movie|show)/[1-9][0-9]{0,17}\?region=US|show/[1-9][0-9]{0,17}/seasons/(?:0|[1-9][0-9]{0,2}))\z`)

// TitleFinal is true for the upstream paths whose 404 or 400 answers mean HolyArrs has no such title
// or season. The loader answers those with an Absent part (never cached, never served stale); for
// every other title path the same status is an outage and the part is simply left out.
func TitleFinal(path string) bool { return titleFinalPath.MatchString(path) }
