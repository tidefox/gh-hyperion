//go:build !unix

package home

// crossDevice is false where the error cannot be told apart: the move then fails as it did.
func crossDevice(error) bool { return false }
