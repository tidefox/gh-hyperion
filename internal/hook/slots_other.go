//go:build !unix

package hook

// trySlot holds nothing where there is no flock: host.verify_slots limits nothing there.
func trySlot(string) (release func(), ok bool, err error) { return func() {}, true, nil }
