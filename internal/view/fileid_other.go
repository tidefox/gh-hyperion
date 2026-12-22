//go:build !unix

package view

import "io/fs"

// fileID has no inode number to read on a platform without one; name, size and time are all
// that tell files apart there.
func fileID(fs.FileInfo) uint64 { return 0 }
