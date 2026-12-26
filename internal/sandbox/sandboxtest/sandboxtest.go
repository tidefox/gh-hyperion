// Package sandboxtest is for tests that start a real bubblewrap.
package sandboxtest

import (
	"os"
	"testing"
)

// NeedEnv, when set, says that this host must run the real sandbox tests, as CI does: one that
// finds no working bubblewrap then fails. Without it a skip would pass for a test.
const NeedEnv = "HYP_TEST_NEED_BWRAP"

// Skipf skips a test of the real sandbox on a host that cannot run it, or fails it where
// NeedEnv says that the host must.
func Skipf(t testing.TB, format string, args ...any) {
	t.Helper()
	if os.Getenv(NeedEnv) != "" {
		t.Fatalf(NeedEnv+" is set, so this must not be skipped: "+format, args...)
	}
	t.Skipf(format, args...)
}
