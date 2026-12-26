package sandboxtest

import (
	"fmt"
	"strings"
	"testing"
)

// recorder is a test that only notes how Skipf ended it.
type recorder struct {
	testing.TB
	skipped, failed string
}

func (r *recorder) Helper()                       {}
func (r *recorder) Skipf(format string, a ...any) { r.skipped = fmt.Sprintf(format, a...) }
func (r *recorder) Fatalf(format string, a ...any) {
	r.failed = fmt.Sprintf(format, a...)
	panic(r) // as Fatalf does, it does not return
}

func ended(t *testing.T) (r *recorder) {
	r = &recorder{TB: t}
	defer func() {
		if p := recover(); p != nil && p != any(r) {
			panic(p)
		}
	}()
	Skipf(r, "no bwrap: %v", "gone")
	return r
}

func TestSkipfFailsWhereTheSandboxIsNeeded(t *testing.T) {
	t.Setenv(NeedEnv, "")
	if r := ended(t); r.skipped != "no bwrap: gone" || r.failed != "" {
		t.Errorf("not needed: %+v", r)
	}
	t.Setenv(NeedEnv, "1")
	if r := ended(t); r.skipped != "" || !strings.HasSuffix(r.failed, "no bwrap: gone") {
		t.Errorf("needed: %+v", r)
	}
}
