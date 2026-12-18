package upstream

import (
	"net/http"
	"regexp"
)

// Credential names one of the two API keys this proxy holds and binds everything that depends on
// which one it is: the file it is read from, the shape it must have and the header that carries it.
// The two shapes share no string, so a key in the wrong file, or given to the wrong client, matches
// nothing and is never sent. It holds no key, so printing one is safe.
type Credential uint8

const (
	// HolyArrs is the zero value: "hak_" and 43 base64url characters, sent as X-Api-Key.
	HolyArrs Credential = iota
	// MediaServer is the media server's server-wide key: 32 lower-case hex digits, sent in the
	// Authorization: MediaBrowser form (the server answers 401 to a bare token).
	MediaServer
)

const (
	keyHeader   = "X-Api-Key"
	mediaHeader = "Authorization"
	// mediaIdentity is what the media server is told about this client. It is fixed: nothing about
	// the household, the host or the TV goes into it.
	mediaIdentity = `MediaBrowser Client="HolyArrs TV", Device="holyarrs-tv-proxy", DeviceId="holyarrs-tv-proxy", Version="1"`
)

var (
	// holyArrsKey is proxy.KEY_PATTERN.
	holyArrsKey = regexp.MustCompile(`\Ahak_[A-Za-z0-9_-]{43}\z`)
	// mediaKey admits no quote, comma or space, so a key cannot end its Token="…" early.
	mediaKey = regexp.MustCompile(`\A[0-9a-f]{32}\z`)
)

// Accepts reports that key has exactly this credential's shape. An unknown credential accepts nothing.
func (c Credential) Accepts(key string) bool {
	switch c {
	case HolyArrs:
		return holyArrsKey.MatchString(key)
	case MediaServer:
		return mediaKey.MatchString(key)
	}
	return false
}

// File is the credential's file name under $CREDENTIALS_DIRECTORY; "" for an unknown credential.
func (c Credential) File() string {
	switch c {
	case HolyArrs:
		return "api-key"
	case MediaServer:
		return "media-api-key"
	}
	return ""
}

// String is a fixed name.
func (c Credential) String() string {
	switch c {
	case HolyArrs:
		return "holyarrs"
	case MediaServer:
		return "media-server"
	}
	return "unknown"
}

// authorize puts key, which Accepts has passed, in this credential's header.
func (c Credential) authorize(h http.Header, key string) {
	switch c {
	case HolyArrs:
		h[keyHeader] = []string{key}
	case MediaServer:
		h[mediaHeader] = []string{mediaIdentity + `, Token="` + key + `"`}
	}
}
