//go:build !unix

package lane

// Lock does nothing where there is no flock: two claims at once are then the human's to
// avoid.
func Lock(path string) (release func(), err error) { return func() {}, nil }
