//go:build !unix

package lane

import "io/fs"

// ownedByCaller has no owner to check on a platform without Unix file ownership; the mode
// check still applies there.
func ownedByCaller(fs.FileInfo) bool { return true }
