package source

import "errors"

// Refused is a playlist, master or request that may not be used. Reason is fixed text, safe to
// log; it never holds upstream content.
type Refused struct{ Reason string }

func (r *Refused) Error() string { return "source: refused: " + r.Reason }

func refuse(reason string) error { return &Refused{reason} }

// ErrNotFound means a local name stands for nothing the state holds: an unknown name, a track
// the title does not have, a playlist not read yet or a segment past the end. The caller
// answers 404.
var ErrNotFound = errors.New("source: not found")
