package contract

// Size is the byte length of v as Encode writes it: the size the TV receives.
func Size(v any) (int, error) {
	body, err := Encode(v)
	return len(body), err
}

// Fits reports whether v encodes within limit bytes.
func Fits(v any, limit int) (bool, error) {
	n, err := Size(v)
	return n <= limit, err
}
