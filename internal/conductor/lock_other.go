//go:build !unix

package conductor

// tryLock has no cross-process lock here; one process still runs one turn at a time.
func tryLock(string) (func(), error) { return func() {}, nil }
