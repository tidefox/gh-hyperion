package main

import (
	"context"
	"encoding/json"
	"errors"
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

func setTestPanes(t *testing.T, panes map[string]string) {
	t.Helper()
	old := probePanes
	probePanes = func(context.Context, []string) map[string]string { return panes }
	t.Cleanup(func() { probePanes = old })
}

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

func TestStatusAndBriefGonePaneIsStale(t *testing.T) {
	e := newNextEnv(t)
	wt := makeWorktreeWithCommits(t, e.root, "fix/gone-pane", 2)
	e.setItems(
		boardIssue("PVTI_gone01", board.InProgress, "fix: gone pane", "```hyperion\npaths = [\"internal/foreman\"]\n```\n", "P1", "1", 99),
	)
	// Claimed only 4 minutes ago (inside the 10m frozen window), but its pane is gone.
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
	setTestPanes(t, map[string]string{"PVTI_gone01": foreman.PaneMissing})

	code, out, errb := hyp("status", "-C", e.root, "--no-checks")
	if code != 0 {
		t.Fatalf("status: code %d, err %q", code, errb)
	}
	if !strings.Contains(out, "\tstale\t4m\t") {
		t.Fatalf("status with missing pane:\n%s", out)
	}

	_, b := e.brief("--peek", "--json")
	if len(b.Lanes) != 1 || b.Lanes[0].Activity != foreman.StateStale || b.Lanes[0].UnpushedCommits != 2 {
		t.Fatalf("brief lanes = %+v, want stale with 2 unpushed", b.Lanes)
	}
	if len(b.Next) == 0 || !strings.Contains(b.Next[0].Summary, "push or resume lane 1") {
		t.Fatalf("brief next = %+v, want push or resume lane 1", b.Next)
	}

	// hyp choke --pane missing also reports stale without requiring a screen.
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
	t.Run("recent beat with live pane stays working", func(t *testing.T) {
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
		setTestPanes(t, map[string]string{"PVTI_live01": foreman.PaneAlive})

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
		setTestPanes(t, map[string]string{"PVTI_live02": foreman.PaneAlive})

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

	p, err := e.jr.File("acme-widgets", "PVTI_claim0102", ".choke")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := foreman.ObserveScreen(p, "oldhash", start.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}

	// Alive pane with empty capture (no fresh screen sample) and old .choke -> stale -> wake/choked.
	s := e.tick(t, foreman.PaneAlive, "")
	if s.Action != foreman.ActWake || s.Kind != foreman.KindChoked {
		t.Fatalf("tick on stale lane: got %+v, want wake/choked", s)
	}
}

func TestDetectRexPanesWith(t *testing.T) {
	fake := func(_ context.Context, args ...string) ([]byte, error) {
		key := strings.Join(args, " ")
		switch key {
		case "session ls --json":
			return []byte(`{"sessions":[{"session_id":"s1"},{"session_id":"s2"}]}`), nil
		case "block ls -s s1 --json":
			return []byte(`{"blocks":[{"block_id":"b1","label":"hyp:PVTI_alive"},{"block_id":"b2","label":"other"}]}`), nil
		case "block ls -s s2 --json":
			return []byte(`{"blocks":[{"block_id":"b3","label":"hyp:PVTI_exited"}]}`), nil
		case "block call -b b1 process":
			return []byte(`{"child":{"pid":1234,"name":"agy"}}`), nil
		case "block call -b b3 process":
			return []byte(`{"child":null}`), nil
		default:
			return nil, fmt.Errorf("unexpected rex %s", key)
		}
	}
	got := detectRexPanesWith(context.Background(), []string{"PVTI_alive", "PVTI_exited", "PVTI_missing"}, fake)
	if got["PVTI_alive"] != foreman.PaneAlive || got["PVTI_exited"] != foreman.PaneExited || got["PVTI_missing"] != foreman.PaneMissing {
		t.Fatalf("detectRexPanesWith = %v", got)
	}

	// Any listing failure returns nil so panes are never reported missing by mistake.
	failBlockLs := func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] == "session" {
			return []byte(`{"sessions":[{"session_id":"s1"}]}`), nil
		}
		return nil, errors.New("rex daemon gone")
	}
	if got := detectRexPanesWith(context.Background(), []string{"PVTI_alive"}, failBlockLs); got != nil {
		t.Fatalf("failed listing returned %v, want nil", got)
	}
}
