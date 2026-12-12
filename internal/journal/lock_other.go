//go:build !unix

package journal

import "os"

// lock does nothing where there is no flock; concurrent appends there are not supported.
func lock(*os.File, bool) (func(), error) { return func() {}, nil }
