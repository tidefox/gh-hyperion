package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// passHead journals a clean passing verify verdict at the current HEAD of worktree.
func passHead(t *testing.T, jr *journal.Journal, project, item, worktree string) string {
	t.Helper()
	sha := gitIn(t, worktree, "rev-parse", "HEAD")
	if _, err := jr.Append(project, item, lanerec.KindVerifyPassed, map[string]any{
		"state": lanerec.VerdictPass,
		"sha":   sha,
		"dirty": false,
	}); err != nil {
		t.Fatal(err)
	}
	return sha
}

// passLaneHead journals a clean passing verify verdict at the current HEAD of the lane at dir.
func passLaneHead(t *testing.T, dir string) string {
	t.Helper()
	jr, err := journal.New("")
	if err != nil {
		t.Fatal(err)
	}
	rec, err := lanerec.FindState(jr, dir)
	if err != nil {
		t.Fatal(err)
	}
	return passHead(t, jr, rec.Project, rec.Item, rec.Worktree)
}

// nonVerifyEntries returns es without verify_passed entries, for tests that assert the push
// entries produced on top of a seeded or pre_pr pass verdict.
func nonVerifyEntries(es []journal.Entry) []journal.Entry {
	var out []journal.Entry
	for _, e := range es {
		if e.Kind != lanerec.KindVerifyPassed {
			out = append(out, e)
		}
	}
	return out
}

// In a lane, hyp push refuses when the verdict for HEAD is fail, blocked or not_verified
// (no run, stale SHA, or dirty run), naming the state and the SHA, minting no token, and
// journaling pre_pr_failed so the foreman wakes the lane for it.
func TestPushRefusesNonPassingVerdictInLane(t *testing.T) {
	cases := []struct {
		name      string
		seed      func(t *testing.T, jr *journal.Journal, sha string)
		wantState string
	}{
		{
			name:      "not_verified with empty journal",
			seed:      func(*testing.T, *journal.Journal, string) {},
			wantState: lanerec.VerdictNotVerified,
		},
		{
			name: "not_verified with pass at an older SHA",
			seed: func(t *testing.T, jr *journal.Journal, _ string) {
				if _, err := jr.Append("acme-widgets", "PVTI_x", lanerec.KindVerifyPassed, map[string]any{
					"state": lanerec.VerdictPass, "sha": "0000000000000000000000000000000000000000", "dirty": false,
				}); err != nil {
					t.Fatal(err)
				}
			},
			wantState: lanerec.VerdictNotVerified,
		},
		{
			name: "not_verified with dirty pass at HEAD",
			seed: func(t *testing.T, jr *journal.Journal, sha string) {
				if _, err := jr.Append("acme-widgets", "PVTI_x", lanerec.KindVerifyPassed, map[string]any{
					"state": lanerec.VerdictPass, "sha": sha, "dirty": true,
				}); err != nil {
					t.Fatal(err)
				}
			},
			wantState: lanerec.VerdictNotVerified,
		},
		{
			name: "fail at HEAD",
			seed: func(t *testing.T, jr *journal.Journal, sha string) {
				if _, err := jr.Append("acme-widgets", "PVTI_x", lanerec.KindVerifyFailed, map[string]any{
					"state": lanerec.VerdictFail, "sha": sha, "dirty": false,
				}); err != nil {
					t.Fatal(err)
				}
			},
			wantState: lanerec.VerdictFail,
		},
		{
			name: "blocked at HEAD",
			seed: func(t *testing.T, jr *journal.Journal, sha string) {
				if _, err := jr.Append("acme-widgets", "PVTI_x", lanerec.KindVerifyFailed, map[string]any{
					"state": lanerec.VerdictBlocked, "sha": sha, "dirty": false,
				}); err != nil {
					t.Fatal(err)
				}
			},
			wantState: lanerec.VerdictBlocked,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			laneDir, jr, api := prePRLane(t, "")
			head := gitIn(t, laneDir, "rev-parse", "HEAD")
			tc.seed(t, jr, head)

			var out, errb bytes.Buffer
			if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 1 {
				t.Fatalf("code = %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
			}
			errStr := errb.String()
			if !strings.Contains(errStr, tc.wantState) || !strings.Contains(errStr, head) {
				t.Errorf("stderr = %q, want state %q and sha %q", errStr, tc.wantState, head)
			}
			if len(api.perms) != 0 || api.created != nil {
				t.Errorf("minted tokens %v or opened PR %v on refused verdict", api.perms, api.created)
			}
			es, err := jr.Read("acme-widgets", "PVTI_x")
			if err != nil || len(es) == 0 {
				t.Fatalf("journal = %+v, err = %v", es, err)
			}
			last := es[len(es)-1]
			if last.Kind != lanerec.KindPrePRFailed {
				t.Fatalf("last entry kind = %q, want %q", last.Kind, lanerec.KindPrePRFailed)
			}
			if last.Fields["sha"] != head || last.Fields["branch"] != "feat/x" || last.Fields["verdict"] != tc.wantState {
				t.Errorf("last entry fields = %+v, want sha=%s branch=feat/x verdict=%s", last.Fields, head, tc.wantState)
			}
			reason, _ := last.Fields["reason"].(string)
			if !strings.Contains(reason, tc.wantState) || !strings.Contains(reason, head) {
				t.Errorf("journal reason = %q, want state %q and sha %q", reason, tc.wantState, head)
			}

			// The foreman already knows how to wake the lane for this journaled refusal.
			step := foreman.Plan(foreman.Facts{
				Item:     board.Item{ID: "PVTI_x", Status: board.InProgress},
				Local:    true,
				Worktree: laneDir,
				Branch:   "feat/x",
				Pane:     foreman.PaneAlive,
				Choke:    foreman.Choke{State: foreman.StateTurnEnded},
				Ahead:    1,
				Head:     head,
				Entries:  es,
			})
			if step.Action != foreman.ActWake || step.Kind != foreman.KindPrePRFailed {
				t.Errorf("foreman.Plan = %s (%s), want %s (%s)", step.Action, step.Kind, foreman.ActWake, foreman.KindPrePRFailed)
			}
		})
	}
}

// A clean pass verdict at HEAD allows a lane push even with no commands.pre_pr, and a new
// commit makes the old verdict stale until verified again.
func TestPushAllowsPassVerdictAndInvalidatesAfterNewCommit(t *testing.T) {
	laneDir, jr, api := prePRLane(t, "")
	head1 := passHead(t, jr, "acme-widgets", "PVTI_x", laneDir)

	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("first push: code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	if !strings.Contains(out.String(), "opened #5") || len(api.perms) != 2 {
		t.Fatalf("out = %q, tokens = %v", &out, api.perms)
	}

	// A new commit has no verdict yet, so pushing it without verifying is refused.
	gitIn(t, laneDir, "commit", "-q", "--allow-empty", "-m", "fix: follow-up")
	head2 := gitIn(t, laneDir, "rev-parse", "HEAD")
	if head2 == head1 {
		t.Fatal("new commit did not move HEAD")
	}
	out.Reset()
	errb.Reset()
	minted := len(api.perms)
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 1 {
		t.Fatalf("second push without verdict: code %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
	}
	if !strings.Contains(errb.String(), lanerec.VerdictNotVerified) || !strings.Contains(errb.String(), head2) {
		t.Errorf("stderr = %q, want not_verified and %s", &errb, head2)
	}
	if len(api.perms) != minted {
		t.Errorf("minted tokens on stale verdict: %v", api.perms[minted:])
	}
}

// When commands.pre_pr runs in hyp push and passes cleanly at HEAD, push journals a pass
// verdict for that SHA so an operator-run lane (or harness without a Stop hook) can push.
func TestPushPrePRPassJournalsVerdictAtHead(t *testing.T) {
	laneDir, jr, api := prePRLane(t, "true")
	head := gitIn(t, laneDir, "rev-parse", "HEAD")

	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	if !strings.Contains(out.String(), "opened #5") || len(api.perms) != 2 {
		t.Fatalf("out = %q, tokens = %v", &out, api.perms)
	}
	es, err := jr.Read("acme-widgets", "PVTI_x")
	if err != nil {
		t.Fatal(err)
	}
	if got := lanerec.VerdictAt(es, head); got != lanerec.VerdictPass {
		t.Fatalf("VerdictAt(%s) = %q, want pass (journal: %+v)", head, got, es)
	}
	var found bool
	for _, e := range es {
		if e.Kind == lanerec.KindVerifyPassed && e.Fields["sha"] == head && e.Fields["state"] == lanerec.VerdictPass && e.Fields["dirty"] == false && e.Fields["source"] == "pre_pr" {
			found = true
		}
	}
	if !found {
		t.Errorf("journal lacks verify_passed entry from pre_pr at %s: %+v", head, es)
	}
}

// A commands.pre_pr that passes over a dirty worktree (uncommitted file before or left
// behind) or while HEAD moves does not produce a clean pass verdict, so the push is refused.
func TestPushPrePRPassOverDirtyTreeOrMovedHeadIsRefused(t *testing.T) {
	t.Run("dirty before pre_pr", func(t *testing.T) {
		laneDir, jr, api := prePRLane(t, "true")
		head := gitIn(t, laneDir, "rev-parse", "HEAD")
		if err := os.WriteFile(filepath.Join(laneDir, "uncommitted.txt"), []byte("wip\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, errb bytes.Buffer
		if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 1 {
			t.Fatalf("code %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
		}
		if !strings.Contains(errb.String(), lanerec.VerdictNotVerified) || !strings.Contains(errb.String(), head) {
			t.Errorf("stderr = %q, want not_verified and %s", &errb, head)
		}
		if len(api.perms) != 0 {
			t.Errorf("minted tokens %v on dirty tree", api.perms)
		}
		es, _ := jr.Read("acme-widgets", "PVTI_x")
		if got := lanerec.VerdictAt(es, head); got != lanerec.VerdictNotVerified {
			t.Errorf("VerdictAt = %q, want not_verified", got)
		}
		if len(es) == 0 || es[len(es)-1].Kind != lanerec.KindPrePRFailed {
			t.Errorf("journal = %+v, want trailing pre_pr_failed", es)
		}
	})

	t.Run("head moves during pre_pr", func(t *testing.T) {
		laneDir, jr, api := prePRLane(t, `git -c user.name=t -c user.email=t@example.com -c commit.gpgsign=false commit -q --allow-empty -m "chore: side effect"`)
		var out, errb bytes.Buffer
		if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 1 {
			t.Fatalf("code %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
		}
		newHead := gitIn(t, laneDir, "rev-parse", "HEAD")
		if !strings.Contains(errb.String(), lanerec.VerdictNotVerified) || !strings.Contains(errb.String(), newHead) {
			t.Errorf("stderr = %q, want not_verified and %s", &errb, newHead)
		}
		if len(api.perms) != 0 {
			t.Errorf("minted tokens %v when HEAD moved", api.perms)
		}
		es, _ := jr.Read("acme-widgets", "PVTI_x")
		if len(es) == 0 || es[len(es)-1].Kind != lanerec.KindPrePRFailed {
			t.Errorf("journal = %+v, want trailing pre_pr_failed", es)
		}
	})
}

// Even in a lane with --no-pr (which skips commands.pre_pr), hyp push still requires a
// passing verdict at HEAD.
func TestPushNoPRInLaneStillRequiresVerdict(t *testing.T) {
	laneDir, jr, api := prePRLane(t, "exit 1")
	head := gitIn(t, laneDir, "rev-parse", "HEAD")

	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir, "--no-pr"}, &out, &errb); code != 1 {
		t.Fatalf("without verdict: code %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
	}
	if !strings.Contains(errb.String(), lanerec.VerdictNotVerified) || !strings.Contains(errb.String(), head) {
		t.Errorf("stderr = %q, want not_verified and %s", &errb, head)
	}
	if len(api.perms) != 0 {
		t.Errorf("minted tokens %v without verdict", api.perms)
	}

	passHead(t, jr, "acme-widgets", "PVTI_x", laneDir)
	out.Reset()
	errb.Reset()
	if code := run([]string{"push", "-C", laneDir, "--no-pr"}, &out, &errb); code != 0 {
		t.Fatalf("with verdict: code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
}

// Outside a lane, hyp push does not check for a verdict and works as before.
func TestPushOutsideLaneNeedsNoVerdict(t *testing.T) {
	dir, _, api := setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", dir}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	if !strings.Contains(out.String(), "opened #5") || len(api.perms) != 2 {
		t.Fatalf("out = %q, tokens = %v", &out, api.perms)
	}
}
