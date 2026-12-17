package hls

import "errors"

func asRefused(err error, target **Refused) bool { return errors.As(err, target) }
