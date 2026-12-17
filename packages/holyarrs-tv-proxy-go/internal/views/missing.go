package views

import "errors"

// ErrMissing: HolyArrs has no such category, genre or section (it answered 404, or 400 for a
// genre of another type). Answered 404. It is not ErrUnavailable: that is a 503.
var ErrMissing = errors.New("views: missing")

// Unkept is a part value that no cache may keep. A Spec's Parse returns one when the upstream
// body is understood but must not be stored or served later: a Browse section still being built
// (*Building), a New & Popular page that is building or has no hero (*Pending), or HolyArrs'
// answer that the thing does not exist (Absent). The loader hands it to the builder inside a
// Part without caching it, and without ever serving an older copy for it.
type Unkept interface{ Unkept() }

// Absent is the Part.Value that tells a builder HolyArrs has no such category, genre or section:
// the loader makes it for a 404 (or a 400 for a genre of another type) on a browse part. The
// builders answer ErrMissing. For a part that is only unreachable, the loader leaves the part out.
type Absent struct{}

// Unkept marks Absent as never cached.
func (Absent) Unkept() {}
