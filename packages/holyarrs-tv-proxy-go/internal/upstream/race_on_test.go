//go:build race

package upstream

// raceBuild: the race detector multiplies heap use, so heap bounds are not asserted.
const raceBuild = true
