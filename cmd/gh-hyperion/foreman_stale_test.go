package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func makeWorktreeWithCommits(t *testing.T, root, branch string, commits int) string {
	t.Helper()
	wt := filepath.Join(t.TempDir(), "wt")
	if _, err := lane.Git(context.Background(), root, "worktree", "add", "-q", "-b", branch, wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= commits; i++ {
		if _, err := lane.Git(context.Background(), wt, "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null",
			"commit", "-q", "--allow-empty", "-m", fmt.Sprintf("feat: step %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	return wt
}

func TestStatusAndBriefStaleHooklessOldScreen(t *testing.T) {
	e := newNextEnv(t)
	wt := makeWorktreeWithCommits(t, e.root, "fix/stale-work", 4)
	e.setItems(
		boardIssue("PVTI_stale01", board.InProgress, "fix: finish work", "```hyperion\npaths = [\"internal/foreman\"]\n```\n", "P1", "2", 183),
	)
	e.jr.Now = func() time.Time { return e.now.Add(-3 * time.Hour) }
	if _, err := e.jr.Append("acme-widgets", "PVTI_stale01", lanerec.KindClaim, map[string]any{
		"worktree": wt,
		"branch":   "fix/stale-work",
		"base":     "origin/main",
		"harness":  "agy",
		"lane":     "2",
	}); err != nil {
		t.Fatal(err)
	}
	chokePath, err := e.jr.File("acme-widgets", "PVTI_stale01", ".choke")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := foreman.ObserveScreen(chokePath, "oldhash", e.now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}

	// hyp status (plain and JSON): stale with the age of the last screen sample (2h0m).
	code, out, errb := hyp("status", "-C", e.root, "--no-checks")
	if code != 0 {
		t.Fatalf("status: code %d, err %q", code, errb)
	}
	if !strings.Contains(out, "\tstale\t2h0m\t") {
		t.Fatalf("status plain lacks stale with age:\n%s", out)
	}
	code, jout, errb := hyp("status", "-C", e.root, "--no-checks", "--json")
	if code != 0 {
		t.Fatalf("status --json: code %d, err %q", code, errb)
	}
	var rows []statusRow
	if err := json.Unmarshal([]byte(jout), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("status --json: err=%v out=%q", err, jout)
	}
	if rows[0].Activity != foreman.StateStale || rows[0].LastSignAge == nil || *rows[0].LastSignAge != 2*3600 {
		t.Fatalf("status row = %+v, want stale with age 7200s", rows[0])
	}

	// hyp brief --me (JSON and text): stale with age, 4 unpushed commits, next act to push or resume.
	_, b := e.brief("--peek", "--json")
	if len(b.Lanes) != 1 {
		t.Fatalf("lanes = %+v", b.Lanes)
	}
	l := b.Lanes[0]
	if l.Activity != foreman.StateStale || l.LastEvent != "screen" || l.LastAgeSecs != 2*3600 || l.UnpushedCommits != 4 {
		t.Fatalf("brief lane = %+v, want stale screen 7200s 4 unpushed", l)
	}
	if len(b.Next) == 0 || !strings.Contains(b.Next[0].Summary, "push or resume lane 2") || b.Next[0].Command != "hyp push -C "+wt {
		t.Fatalf("brief next = %+v, want push or resume lane 2", b.Next)
	}

	text, _ := e.brief("--peek")
	for _, want := range []string{"stale (2h0m)", "4 unpushed", "push or resume lane 2"} {
		if !strings.Contains(text, want) {
			t.Errorf("brief text lacks %q:\n%s", want, text)
		}
	}
}

func TestChokeWithAMissingPaneIsStale(t *testing.T) {
	e := newNextEnv(t)
	wt := makeWorktreeWithCommits(t, e.root, "fix/gone-pane", 2)
	e.setItems(
		boardIssue("PVTI_gone01", board.InProgress, "fix: gone pane", "```hyperion\npaths = [\"internal/foreman\"]\n```\n", "P1", "1", 99),
	)
	// Claimed only 4 minutes ago (inside the 10m frozen window).
	e.jr.Now = func() time.Time { return e.now.Add(-4 * time.Minute) }
	if _, err := e.jr.Append("acme-widgets", "PVTI_gone01", lanerec.KindClaim, map[string]any{
		"worktree": wt,
		"branch":   "fix/gone-pane",
		"base":     "origin/main",
		"harness":  "agy",
		"lane":     "1",
	}); err != nil {
		t.Fatal(err)
	}

	// hyp choke --pane missing reports stale without requiring a screen.
	code, cout, cerr := hyp("choke", "-C", e.root, "--pane", "missing", "PVTI_gone01")
	if code != 0 || strings.TrimSpace(cout) != foreman.StateStale {
		t.Fatalf("choke --pane missing: code=%d out=%q err=%q", code, cout, cerr)
	}
}

func TestStaleLaneWithoutUnpushedCommitsHasNoPushAct(t *testing.T) {
	e := newNextEnv(t)
	wt := makeWorktreeWithCommits(t, e.root, "fix/no-commits", 0)
	e.setItems(
		boardIssue("PVTI_empty01", board.InProgress, "fix: nothing committed", "```hyperion\npaths = [\"internal/foreman\"]\n```\n", "P1", "1", 101),
	)
	e.jr.Now = func() time.Time { return e.now.Add(-2 * time.Hour) }
	if _, err := e.jr.Append("acme-widgets", "PVTI_empty01", lanerec.KindClaim, map[string]any{
		"worktree": wt,
		"branch":   "fix/no-commits",
		"base":     "origin/main",
		"harness":  "agy",
		"lane":     "1",
	}); err != nil {
		t.Fatal(err)
	}

	_, b := e.brief("--peek", "--json")
	if len(b.Lanes) != 1 || b.Lanes[0].Activity != foreman.StateStale || b.Lanes[0].UnpushedCommits != 0 {
		t.Fatalf("brief lanes = %+v, want stale with 0 unpushed", b.Lanes)
	}
	for _, act := range b.Next {
		if strings.Contains(act.Summary, "push or resume") {
			t.Errorf("unexpected push/resume act with 0 commits: %+v", act)
		}
	}
}

func TestLiveLaneStaysWorkingInStatusAndBrief(t *testing.T) {
	t.Run("recent beat stays working", func(t *testing.T) {
		e := newNextEnv(t)
		e.setItems(
			boardIssue("PVTI_live01", board.InProgress, "feat: live beat", "```hyperion\npaths = [\"internal/foreman\"]\n```\n", "P1", "1", 50),
		)
		e.jr.Now = func() time.Time { return e.now.Add(-2 * time.Hour) }
		if _, err := e.jr.Append("acme-widgets", "PVTI_live01", lanerec.KindClaim, map[string]any{
			"worktree": filepath.Join(e.root, "..", "wt-live"),
			"branch":   "feat/live-beat",
			"harness":  "claude",
			"lane":     "1",
		}); err != nil {
			t.Fatal(err)
		}
		if err := hook.WriteBeat(e.jr, lanerec.Info{Project: "acme-widgets", Item: "PVTI_live01"}, hook.Beat{
			Time:  e.now.Add(-2 * time.Minute),
			Event: "PostToolUse",
			Tool:  "Edit",
		}); err != nil {
			t.Fatal(err)
		}

		code, out, errb := hyp("status", "-C", e.root, "--no-checks")
		if code != 0 || !strings.Contains(out, "\tworking\t2m\t") {
			t.Fatalf("status: code=%d err=%q out:\n%s", code, errb, out)
		}
		_, b := e.brief("--peek", "--json")
		if len(b.Lanes) != 1 || b.Lanes[0].Activity != foreman.StateWorking {
			t.Fatalf("brief lanes = %+v, want working", b.Lanes)
		}
	})

	t.Run("hookless lane with recent changing screen stays working", func(t *testing.T) {
		e := newNextEnv(t)
		e.setItems(
			boardIssue("PVTI_live02", board.InProgress, "feat: live screen", "```hyperion\npaths = [\"internal/foreman\"]\n```\n", "P1", "2", 51),
		)
		e.jr.Now = func() time.Time { return e.now.Add(-2 * time.Hour) }
		if _, err := e.jr.Append("acme-widgets", "PVTI_live02", lanerec.KindClaim, map[string]any{
			"worktree": filepath.Join(e.root, "..", "wt-live2"),
			"branch":   "feat/live-screen",
			"harness":  "agy",
			"lane":     "2",
		}); err != nil {
			t.Fatal(err)
		}
		p, err := e.jr.File("acme-widgets", "PVTI_live02", ".choke")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := foreman.ObserveScreen(p, "changing-hash", e.now.Add(-1*time.Minute)); err != nil {
			t.Fatal(err)
		}

		code, out, errb := hyp("status", "-C", e.root, "--no-checks")
		if code != 0 || !strings.Contains(out, "\tworking\t1m\t") {
			t.Fatalf("status: code=%d err=%q out:\n%s", code, errb, out)
		}
		_, b := e.brief("--peek", "--json")
		if len(b.Lanes) != 1 || b.Lanes[0].Activity != foreman.StateWorking {
			t.Fatalf("brief lanes = %+v, want working", b.Lanes)
		}
	})
}

func TestTickTreatsStaleLaneAsChoked(t *testing.T) {
	e := newLaneEnv(t)
	start := time.Now()
	clock = func() time.Time { return start.Add(2 * time.Hour) }
	t.Cleanup(func() { clock = time.Now })

	// No turn began and the claim's grace is long past: stale -> wake/choked.
	s := e.tick(t, "")
	if s.Action != foreman.ActWake || s.Kind != foreman.KindChoked {
		t.Fatalf("tick on stale lane: got %+v, want wake/choked", s)
	}
}
