//go:build unix

package lane

import (
	"io/fs"
	"os"
	"syscall"
)

// ownedByCaller reports whether the file belongs to the user running this process. A file
// whose owner cannot be read is not.
func ownedByCaller(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}
