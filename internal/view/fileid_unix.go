//go:build unix

package view

import (
	"io/fs"
	"syscall"
)

// fileID is the file's inode number, from the stat already made. A file renamed over another
// was created while that one still existed, so the two numbers differ.
func fileID(fi fs.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}
