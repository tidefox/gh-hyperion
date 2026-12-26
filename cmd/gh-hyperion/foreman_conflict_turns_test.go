package main

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// hyp tick reads the other lanes' conflicts: a lane behind one woken for the same file is not
// woken, journals that it waits, and hyp status names the lane it waits for.
func TestTickWaitsForTheLaneAheadAndStatusSaysSo(t *testing.T) {
	c := newConflictEnv(t)
	pushFile(t, c.remote, "main", "CHANGELOG.md", "changes:\n- the other lane\n", "feat: the other lane")
	if _, err := c.jr.Append("acme-widgets", "PVTI_ahead01", lanerec.KindClaim, map[string]any{"lane": "1"}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{lanerec.KindRebaseFailed, lanerec.KindWake} {
		if _, err := c.jr.Append("acme-widgets", "PVTI_ahead01", kind, map[string]any{"failure_kind": "conflict", "files": "CHANGELOG.md"}); err != nil {
			t.Fatal(err)
		}
	}

	s := c.tick(t, "done\n")
	if s.Action != foreman.ActRebase {
		t.Fatalf("the first rebase finds the files: %+v", s)
	}
	if code, errs := c.runOps(t, s); code != rebaseFailedExit {
		t.Fatalf("rebase: code %d, %s", code, errs)
	}
	const want = "waits for lane 1 to resolve its conflict in CHANGELOG.md first"
	if s = c.tick(t, "done\n"); s.Action != foreman.ActWait || s.Reason != want || len(s.Ops) != 0 {
		t.Fatalf("behind lane 1: %+v (%s)", s, opNames(s))
	}
	if s = c.tick(t, "done\n"); s.Action != foreman.ActNone || s.Reason != want {
		t.Fatalf("said once: %+v", s)
	}
	code, out, errb := hyp("status", "-C", c.root, "--no-checks")
	if code != 0 || !strings.Contains(out, "claims wait: waiting for lane 1, which resolves a conflict") || !strings.Contains(out, want) {
		t.Fatalf("status %d:\n%s%s", code, out, errb)
	}

	// Once lane 1 is gone the base is fetched again before this lane is woken.
	if _, err := c.jr.Append("acme-widgets", "PVTI_ahead01", lanerec.KindClose, nil); err != nil {
		t.Fatal(err)
	}
	if s = c.tick(t, "done\n"); s.Action != foreman.ActRebase {
		t.Fatalf("its turn: %+v (%s)", s, opNames(s))
	}
}
