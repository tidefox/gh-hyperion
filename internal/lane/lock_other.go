//go:build !unix

package lane

// Lock does nothing where there is no flock: two claims at once are then the human's to
// avoid.
func Lock(path string) (release func(), err error) { return func() {}, nil }

// TryLock does nothing where there is no flock: it always says the lock was taken.
func TryLock(path string) (release func(), ok bool, err error) { return func() {}, true, nil }
