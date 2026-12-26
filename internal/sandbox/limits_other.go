//go:build !linux

package sandbox

// Watch holds nothing here: the limits are Linux's /proc (ADR 0042).
func Watch(root int, l Limits) (stop func() string) { return func() string { return "" } }

func hostMemoryMB() int { return 0 }

func countsPerNamespace() bool { return false }
