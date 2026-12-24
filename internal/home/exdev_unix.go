//go:build unix

package home

import (
	"errors"
	"syscall"
)

// crossDevice says whether a rename failed because it would cross file systems.
func crossDevice(err error) bool { return errors.Is(err, syscall.EXDEV) }
