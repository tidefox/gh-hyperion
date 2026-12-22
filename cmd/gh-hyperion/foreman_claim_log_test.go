package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The foreman's line for a "nothing to claim" answer is short and reads as a normal answer;
// a real failure is logged whole.
func TestForemanClaimLog(t *testing.T) {
	// rex puts "Error: " in front of a script's error, so the sample text has none.
	const notice = "waiting for another claim or plan (lock /tmp/acme/claim.lock)\n"
	for name, c := range map[string]struct{ stderr, want string }{
		"no item Ready": {
			notice + "claim: nothing to claim: no item is Ready",
			"nothing claimed: no item is Ready",
		},
		// Titles and reasons hold parentheses and colons of their own.
		"passed over": {
			notice + "claim: passed over acme/widgets#9 (nine): claimed on another host (host h2, 3s ago)\n" +
				"claim: nothing to claim; every Ready item was passed over:\n" +
				"  acme/widgets#1 (fix(a): one): it depends on acme/widgets#2 (feat(b): two), which is In progress\n" +
				"  PVTI_3 (smile :) more): its paths overlap lane 1 (acme/widgets#4 (four))\n" +
				"  acme/widgets#5 (five): Ready contract missing: paths, size\n" +
				"  acme/widgets#6 (six): a reason added later",
			"nothing claimed: 4 Ready items passed over: acme/widgets#1 waits on acme/widgets#2; " +
				"PVTI_3 waits on lane 1 (paths overlap); " +
				"acme/widgets#5 waits on its Ready contract (paths, size); acme/widgets#6 a reason added later",
		},
		"real failure": {
			notice + "claim: load adapter: unexpected end of file",
			"claim failed: Error: waiting for another claim or plan (lock /tmp/acme/claim.lock) claim: load adapter: unexpected end of file",
		},
	} {
		t.Run(name, func(t *testing.T) {
			tmp := t.TempDir()
			fakeHyp := slotsFakeHyp(t, tmp, filepath.Join(tmp, "events.log"), filepath.Join(tmp, "count"))
			answer := filepath.Join(tmp, "answer")
			if err := os.WriteFile(answer, []byte(c.stderr), 0o600); err != nil {
				t.Fatal(err)
			}
			laneScript := `
local f = assert(io.open('` + answer + `', 'r'))
local msg = f:read('*a'); f:close()
error(msg, 0)
`
			out := runSlotsForeman(t, tmp, fakeHyp, laneScript)
			if !strings.Contains(out, "foreman: "+c.want+"\n") {
				t.Errorf("want the line %q in:\n%s", c.want, out)
			}
		})
	}
}
