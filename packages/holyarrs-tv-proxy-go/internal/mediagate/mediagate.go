// Package mediagate decides whether the proxy may read the media server for the TV, and as which
// user. The Gate (gate.go) holds the live reading; this file is one probe round. It copies the
// pattern of package capability, which guards the HolyArrs writes, and shares nothing with it.
//
// A round makes four GETs through the bounded upstream client, in this order, and stops at the
// first that does not give the one healthy answer:
//
//  1. /System/Info is 200: the server is up and takes the key.
//  2. /Users/Me is 400. A server-wide API key belongs to no user, so the server has none to name.
//     A 200 means the file holds a user's token. The relay decision rests on that never being so.
//  3. /Users holds exactly one user who is not disabled. There is no "first one".
//  4. That user's movie count, asked for with UserId, is above 0. Without UserId the server answers
//     200 with a different, plausible number, so the answer cannot show that the user was left out.
//
// All four or nothing: every other outcome is a closed reading with a fixed Reason. Off means
// somebody must change something; Down means the server may simply not be ready. No upstream text,
// user name or key is kept, and no user name is ever read out of an answer.
//
// The four answers are about one key, read once per round, and an Open reading is good for that key
// only: it holds the key's digest, and the Gate closes as soon as the key file holds another.
package mediagate

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"unique"

	"holyarrs-tv-proxy-go/internal/upstream"
	"holyarrs-tv-proxy-go/internal/views"
)

// State is what the TV is told. The zero State is closed.
type State uint8

const (
	Off  State = iota // misconfigured: 404, as if there were no Library
	Down              // unreachable or unusable for now: 503, retryable
	Open              // the Library may be read as Reading.UserID
)

// String is a fixed word.
func (s State) String() string {
	switch s {
	case Off:
		return "off"
	case Down:
		return "down"
	case Open:
		return "open"
	}
	return "unknown"
}

// Reason is the fixed outcome code of a round. It never carries upstream text.
type Reason string

const (
	ReasonOK Reason = "ok" // Open

	ReasonNotConfigured Reason = "not_configured" // Off: no media server is set
	ReasonNoKey         Reason = "no_key"         // Off: no key file, or not a media key in it
	ReasonKeyRefused    Reason = "key_refused"    // Off: a probe answered 401 or 403
	ReasonUserToken     Reason = "user_token"     // Off: /Users/Me is 200, so the key is a user's token
	ReasonNoUser        Reason = "no_user"        // Off: no user, or only disabled ones
	ReasonManyUsers     Reason = "many_users"     // Off: more than one user who is not disabled
	ReasonNoMovies      Reason = "no_movies"      // Off: the user's movie count is 0
	ReasonRefused       Reason = "refused"        // Off: the server refused a TV read; probing again

	ReasonNotProbed   Reason = "not_probed"  // Down: before the first reading
	ReasonTimeout     Reason = "timeout"     // Down: a call timed out
	ReasonUnavailable Reason = "unavailable" // Down: no answer, or one the client will not read
	ReasonStatus      Reason = "status"      // Down: any other status
	ReasonMalformed   Reason = "malformed"   // Down: a 200 without the expected content
	ReasonKeyChanged  Reason = "key_changed" // Down: the key is not the one the round checked; probing again
	ReasonCanceled    Reason = "canceled"    // Down: the proxy is stopping
)

// states gives each Reason its one State. A Reason not listed reads as Off.
var states = map[Reason]State{
	ReasonOK: Open,

	ReasonNotConfigured: Off, ReasonNoKey: Off, ReasonKeyRefused: Off, ReasonUserToken: Off,
	ReasonNoUser: Off, ReasonManyUsers: Off, ReasonNoMovies: Off, ReasonRefused: Off,

	ReasonNotProbed: Down, ReasonTimeout: Down, ReasonUnavailable: Down, ReasonStatus: Down,
	ReasonMalformed: Down, ReasonKeyChanged: Down, ReasonCanceled: Down,
}

// keyID tells one key from another without holding either: a handle to a handle to the key's SHA-256.
// Handles compare by the digest but print as addresses. There are two because fmt follows one pointer
// when the verb does not suit it, as %s does not. The zero keyID is no key's.
type keyID = unique.Handle[unique.Handle[[sha256.Size]byte]]

func identify(key string) keyID { return unique.Make(unique.Make(sha256.Sum256([]byte(key)))) }

// Reading is the outcome of a round. UserID and key, which says which key the round checked, are set
// if and only if State is Open.
type Reading struct {
	State  State
	Reason Reason
	UserID string
	key    keyID
}

// String is "media open", "media off <reason>" or "media down <reason>": the user id is left out.
func (r Reading) String() string {
	if r.State == Open {
		return "media open"
	}
	return "media " + r.State.String() + " " + string(r.Reason)
}

// GoString is String.
func (r Reading) GoString() string { return r.String() }

// closed is the reading for any reason but ReasonOK.
func closed(reason Reason) Reading { return Reading{State: states[reason], Reason: reason} }

const (
	infoPath  = "/System/Info"
	mePath    = "/Users/Me"
	usersPath = "/Users"
)

// countPath asks for the movie count of one user. It is the only item query here, so none can be
// made without a user.
func countPath(userID string) string {
	return "/Items?UserId=" + userID + "&Recursive=true&IncludeItemTypes=Movie&Limit=0"
}

// prober makes rounds. key reads the key file, once for all the calls of a round; client's own key
// function is never used.
type prober struct {
	client *upstream.Client
	key    func() string
}

func (p prober) round(ctx context.Context) Reading {
	if p.client == nil || p.key == nil {
		return closed(ReasonNotConfigured)
	}
	ctx = markProbe(ctx) // the refusals these calls draw are answers, not a reason to probe again
	key := p.key()
	if !upstream.MediaServer.Accepts(key) {
		return closed(ReasonNoKey)
	}
	client := p.client.WithKey(func() string { return key })
	if _, err := client.JSON(ctx, infoPath); err != nil {
		return closed(callReason(err))
	}
	if reason := keyKind(ctx, client); reason != ReasonOK {
		return closed(reason)
	}
	body, err := client.JSON(ctx, usersPath)
	if err != nil {
		return closed(callReason(err))
	}
	userID, reason := onlyUser(body)
	if reason != ReasonOK {
		return closed(reason)
	}
	if body, err = client.JSON(ctx, countPath(userID)); err != nil {
		return closed(callReason(err))
	}
	if reason := hasMovies(body); reason != ReasonOK {
		return closed(reason)
	}
	// The four answers are about key. If the file holds another by now, nothing is known about that
	// one. Gate asks again at every use; this only saves opening for a key already gone.
	if p.key() != key {
		return closed(ReasonKeyChanged)
	}
	return Reading{State: Open, Reason: ReasonOK, UserID: userID, key: identify(key)}
}

// keyKind is ReasonOK only if the server says the key belongs to no user.
func keyKind(ctx context.Context, client *upstream.Client) Reason {
	_, err := client.JSON(ctx, mePath)
	if err == nil {
		return ReasonUserToken
	}
	var ue *upstream.Error
	if errors.As(err, &ue) && ue.Status == 400 {
		return ReasonOK
	}
	return callReason(err)
}

// callReason classifies a call that did not give a usable 200.
func callReason(err error) Reason {
	var ue *upstream.Error
	switch {
	case !errors.As(err, &ue):
		return ReasonUnavailable
	case errors.Is(err, context.Canceled):
		return ReasonCanceled
	case ue.Status == 401 || ue.Status == 403:
		return ReasonKeyRefused
	case ue.Status != 0:
		return ReasonStatus
	case ue.Kind == upstream.KindTimeout:
		return ReasonTimeout
	}
	return ReasonUnavailable
}

// onlyUser is the id of the one user who is not disabled. An entry that does not say whether it is
// disabled, or has no id the library can use, spoils the whole answer: skipping it could turn two
// users into one. Nothing else of an entry is looked at.
func onlyUser(body []byte) (string, Reason) {
	raw, err := views.Decode(body)
	list, ok := raw.([]any)
	if err != nil || !ok {
		return "", ReasonMalformed
	}
	var enabled []string
	for _, entry := range list {
		user, _ := entry.(map[string]any)
		id, _ := user["Id"].(string)
		policy, _ := user["Policy"].(map[string]any)
		disabled, ok := policy["IsDisabled"].(bool)
		if _, err := views.ParseLibraryUser(id); err != nil || !ok {
			return "", ReasonMalformed
		}
		if !disabled {
			enabled = append(enabled, id)
		}
	}
	switch len(enabled) {
	case 0:
		return "", ReasonNoUser
	case 1:
		return enabled[0], ReasonOK
	}
	return "", ReasonManyUsers
}

// hasMovies is ReasonOK if the count answer holds a whole number above 0.
func hasMovies(body []byte) Reason {
	raw, err := views.Decode(body)
	obj, _ := raw.(map[string]any)
	number, ok := obj["TotalRecordCount"].(json.Number)
	if err != nil || !ok {
		return ReasonMalformed
	}
	count, err := number.Int64()
	switch {
	case err != nil || count < 0:
		return ReasonMalformed
	case count == 0:
		return ReasonNoMovies
	}
	return ReasonOK
}
