package contract

// Fit returns full if it encodes within limit. Otherwise it returns trim(n) for the
// largest n in [1, high] that does, found by binary search, with its encoding. If
// not even one item fits it returns trim(1): a row always keeps one item. trim must
// encode no larger for a smaller n.
func Fit[T any](limit int, full T, high int, trim func(count int) T) (T, []byte, error) {
	body, err := Encode(full)
	if err != nil || len(body) <= limit {
		return full, body, err
	}
	low := 1
	for low < high {
		middle := (low + high + 1) / 2
		n, err := Size(trim(middle))
		if err != nil {
			return full, nil, err
		}
		if n <= limit {
			low = middle
		} else {
			high = middle - 1
		}
	}
	best := trim(low)
	body, err = Encode(best)
	return best, body, err
}

// Ordered is an array in first-seen order that holds each id once; the first value
// for an id wins. Its zero value is ready to use.
type Ordered[V any] struct {
	seen  map[string]bool
	items []V
}

// Add appends v unless id is already held, and says whether it did.
func (o *Ordered[V]) Add(id string, v V) bool {
	if o.seen[id] {
		return false
	}
	if o.seen == nil {
		o.seen = map[string]bool{}
	}
	o.seen[id] = true
	o.items = append(o.items, v)
	return true
}

// Has reports whether id is held.
func (o *Ordered[V]) Has(id string) bool { return o.seen[id] }

// Len is the number of values held.
func (o *Ordered[V]) Len() int { return len(o.items) }

// Items is a copy of the values in order; never nil, so it encodes as [].
func (o *Ordered[V]) Items() []V {
	return append(make([]V, 0, len(o.items)), o.items...)
}
