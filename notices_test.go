package repo

import (
	"os/exec"
	"runtime"
	"testing"
)

// The risk: a dependency comes in without its licence being read or shipped (ADR 0033).
func TestThirdPartyNoticesAreUpToDate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the script needs a POSIX shell")
	}
	if out, err := exec.Command("sh", "scripts/notices.sh", "--check").CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
