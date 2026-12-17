package relay

import (
	"fmt"
	"testing"
)

// A Relay value (not pointer) also prints as its marker.
func TestRelayValuePrintsMarker(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	if got := fmt.Sprintf("%v|%+v|%#v", r, f.config(), r); got != "relay.Relay|relay.Config|relay.Relay" {
		t.Fatal(got)
	}
}
