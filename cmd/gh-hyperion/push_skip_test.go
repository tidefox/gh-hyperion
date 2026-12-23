package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// hyp push skips commands.pre_pr only when the journal holds a clean pass for the identical
// expanded command, at the exact head, in the current claim, and the tree is clean.
func TestPushSkipsPrePRThatPassed(t *testing.T) {
	type entry struct {
		kind   string
		fields map[string]any
	}
	claim := entry{kind: lanerec.KindClaim}
	const other = "0000000000000000000000000000000000000000"
	cases := []struct {
		name string
		// entries builds the journal from the pass of the adapter's command at HEAD.
		entries func(pass map[string]any) []entry
		dirty   bool // leave an untracked file in the worktree
		skips   bool
	}{
		{name: "pass in this claim", skips: true, entries: func(p map[string]any) []entry {
			return []entry{claim, {lanerec.KindVerifyPassed, p}}
		}},
		{name: "another command", entries: func(p map[string]any) []entry {
			p["command"] = p["command"].(string) + " --fast"
			return []entry{claim, {lanerec.KindVerifyPassed, p}}
		}},
		{name: "unexpanded command", entries: func(p map[string]any) []entry {
			p["command"] = `touch "$RAN" # {root}`
			return []entry{claim, {lanerec.KindVerifyPassed, p}}
		}},
		{name: "another commit", entries: func(p map[string]any) []entry {
			p["sha"] = other
			return []entry{claim, {lanerec.KindVerifyPassed, p}}
		}},
		{name: "an earlier claim", entries: func(p map[string]any) []entry {
			return []entry{claim, {lanerec.KindVerifyPassed, p}, claim}
		}},
		{name: "no claim", entries: func(p map[string]any) []entry {
			return []entry{{lanerec.KindVerifyPassed, p}}
		}},
		{name: "dirty run", entries: func(p map[string]any) []entry {
			p["dirty"] = true
			return []entry{claim, {lanerec.KindVerifyPassed, p}}
		}},
		{name: "dirty not recorded", entries: func(p map[string]any) []entry {
			delete(p, "dirty")
			return []entry{claim, {lanerec.KindVerifyPassed, p}}
		}},
		{name: "dirty tree now", dirty: true, entries: func(p map[string]any) []entry {
			return []entry{claim, {lanerec.KindVerifyPassed, p}}
		}},
		{name: "pre_pr failed since", entries: func(p map[string]any) []entry {
			return []entry{claim, {lanerec.KindVerifyPassed, p}, {lanerec.KindPrePRFailed, maps.Clone(p)}}
		}},
		{name: "another command failed since", entries: func(p map[string]any) []entry {
			f := maps.Clone(p)
			f["command"], f["state"] = "make other", lanerec.VerdictFail
			return []entry{claim, {lanerec.KindVerifyPassed, p}, {lanerec.KindVerifyFailed, f}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ran := filepath.Join(t.TempDir(), "ran")
			t.Setenv("RAN", ran)
			laneDir, jr, _ := prePRLane(t, `touch "$RAN" # {root}`)
			rec, err := lanerec.FindState(jr, laneDir)
			if err != nil {
				t.Fatal(err)
			}
			head := gitIn(t, laneDir, "rev-parse", "HEAD")
			pass := map[string]any{
				"state": lanerec.VerdictPass, "sha": head, "dirty": false,
				"command": `touch "$RAN" # ` + rec.Root,
			}
			for _, e := range tc.entries(pass) {
				if _, err := jr.Append(rec.Project, rec.Item, e.kind, e.fields); err != nil {
					t.Fatal(err)
				}
			}
			if tc.dirty {
				if err := os.WriteFile(filepath.Join(laneDir, "stray.txt"), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			var out, errb bytes.Buffer
			code := run([]string{"push", "-C", laneDir}, &out, &errb)
			// A dirty tree's own pre_pr run records a dirty pass, which the gate refuses.
			if (code != 0) != tc.dirty {
				t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
			}
			_, statErr := os.Stat(ran)
			if didRun := statErr == nil; didRun == tc.skips {
				t.Fatalf("pre_pr ran = %v, want %v\nout: %s", didRun, !tc.skips, &out)
			}
			es, err := jr.Read(rec.Project, rec.Item)
			if err != nil {
				t.Fatal(err)
			}
			var skipped []map[string]any
			for _, e := range es {
				if e.Kind == lanerec.KindPrePRSkipped {
					skipped = append(skipped, e.Fields)
				}
			}
			if !tc.skips {
				if len(skipped) != 0 || strings.Contains(out.String(), "skipping") {
					t.Fatalf("skip recorded: %+v\nout: %s", skipped, &out)
				}
				return
			}
			if n := strings.Count(out.String(), "skipping commands.pre_pr"); n != 1 {
				t.Errorf("%d skip lines: %s", n, &out)
			}
			if len(skipped) != 1 || skipped[0]["sha"] != head || skipped[0]["command"] != pass["command"] {
				t.Fatalf("skip entry %+v", skipped)
			}
			relied, _ := skipped[0]["relied_on"].(map[string]any)
			if relied["kind"] != lanerec.KindVerifyPassed || relied["time"] != es[1].Time.Format(time.RFC3339Nano) {
				t.Errorf("relied_on %+v, want the entry %+v", relied, es[1])
			}
		})
	}
}
