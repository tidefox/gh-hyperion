package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func inboxIssue(id, title, priority, created string, number int) map[string]any {
	n := boardIssue(id, "Inbox", title, "", priority, "", number)
	n["createdAt"] = created
	return n
}

func (e *nextEnv) brief(args ...string) (string, operatorBrief) {
	e.t.Helper()
	full := append([]string{"brief", "--me", "-C", e.root}, args...)
	code, out, errb := hyp(full...)
	if code != 0 {
		e.t.Fatalf("hyp %v: code %d, stderr %q", full, code, errb)
	}
	var b operatorBrief
	for _, a := range args {
		if a == "--json" {
			if err := json.Unmarshal([]byte(out), &b); err != nil {
				e.t.Fatalf("unmarshal %v in %q", err, out)
			}
		}
	}
	return out, b
}

func TestBriefMeSinceLastBrief(t *testing.T) {
	e := newNextEnv(t)
	t0 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	cur := t0
	clock = func() time.Time { return cur }
	e.jr.Now = func() time.Time { return cur }

	e.setItems(
		boardIssue("PVTI_ready", "Ready", "feat: first thing", "", "P0", "", 1),
		boardIssue("PVTI_gated", "Ready", "feat: gated thing", "", "P1", "", 2, "needs:human"),
		inboxIssue("PVTI_old", "chore: old idea", "P2", "2026-12-10T09:00:00Z", 3),
	)

	// First brief: nothing to compare with, and it says so.
	out, b := e.brief("--json")
	if !b.Since.First || len(b.Since.Events) != 0 || len(b.Since.NewInbox) != 0 {
		t.Fatalf("first brief since = %+v, want first and empty", b.Since)
	}
	if !b.Saved {
		t.Fatal("first brief did not keep its time")
	}
	if len(b.Attention) != 2 ||
		b.Attention[0].Kind != "gate" || b.Attention[0].Item != "PVTI_gated" ||
		b.Attention[1].Kind != "inbox-incomplete" || b.Attention[1].Item != "PVTI_old" {
		t.Errorf("needs you = %+v, want the human gate and incomplete inbox item", b.Attention)
	}
	if b.ReadyTotal != 2 || len(b.Inbox) != 1 || len(b.Next) == 0 || len(b.Next) > 3 {
		t.Errorf("ready=%d inbox=%d next=%d", b.ReadyTotal, len(b.Inbox), len(b.Next))
	}
	if strings.Contains(out, "\x1b[") {
		t.Error("output has colour codes")
	}

	// Time passes: a lane finishes and fails, a new item lands in Inbox.
	cur = t0.Add(2 * time.Hour)
	if _, err := e.jr.Append("acme-widgets", "PVTI_done", lanerec.KindClose, map[string]any{"forced": false}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.jr.Append("acme-widgets", "PVTI_bad", lanerec.KindFailure, map[string]any{"reason": "verify kept failing"}); err != nil {
		t.Fatal(err)
	}
	e.setItems(
		boardIssue("PVTI_ready", "Ready", "feat: first thing", "", "P0", "", 1),
		boardIssue("PVTI_gated", "Ready", "feat: gated thing", "", "P1", "", 2, "needs:human"),
		inboxIssue("PVTI_old", "chore: old idea", "P2", "2026-12-10T09:00:00Z", 3),
		inboxIssue("PVTI_new", "fix: fresh report", "P0", "2026-12-12T11:00:00Z", 4),
	)
	cur = t0.Add(3 * time.Hour)
	_, b = e.brief("--json")
	if b.Since.First || len(b.Since.Events) != 2 {
		t.Fatalf("second brief since = %+v, want the close and the failure", b.Since)
	}
	if got := b.Since.NewInbox; len(got) != 1 || got[0].Item != "PVTI_new" {
		t.Errorf("new inbox = %+v, want only the item created since the first brief", got)
	}
	if b.InboxTotal != 2 || b.Inbox[0].Item != "PVTI_new" {
		t.Errorf("inbox = %+v, want both, the P0 first", b.Inbox)
	}

	// A third brief straight after: nothing changed, and it says that.
	cur = t0.Add(4 * time.Hour)
	_, b = e.brief("--json")
	if len(b.Since.Events) != 0 || len(b.Since.NewInbox) != 0 {
		t.Errorf("third brief since = %+v, want nothing", b.Since)
	}
	out, _ = e.brief("--peek")
	if !strings.Contains(out, "Nothing changed.") {
		t.Errorf("text brief lacks 'Nothing changed.':\n%s", out)
	}
}

func TestBriefMePeekDoesNotMoveTheMark(t *testing.T) {
	e := newNextEnv(t)
	t0 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	cur := t0
	clock = func() time.Time { return cur }
	e.jr.Now = func() time.Time { return cur }

	if _, b := e.brief("--json", "--peek"); b.Saved {
		t.Fatal("--peek kept the time")
	}
	cur = t0.Add(time.Hour)
	if _, b := e.brief("--json"); !b.Since.First {
		t.Fatalf("after a peek the next brief is still the first: %+v", b.Since)
	}
}

func TestBriefMeFromInsideALaneDoesNotMoveTheMark(t *testing.T) {
	e := newNextEnv(t)
	// A lane's worktree is below the project here, so -C reaches the adapter from it.
	wt := filepath.Join(e.root, "lane-wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := lanerec.WriteState(e.jr, lanerec.Info{Project: "acme-widgets", Item: "PVTI_lane", Worktree: wt, Root: e.root}); err != nil {
		t.Fatal(err)
	}
	code, out, errb := hyp("brief", "--me", "-C", wt, "--json")
	if code != 0 {
		t.Fatalf("code %d: %s", code, errb)
	}
	var b operatorBrief
	if err := json.Unmarshal([]byte(out), &b); err != nil {
		t.Fatal(err)
	}
	if b.Saved {
		t.Error("a brief taken inside a lane kept its time")
	}
	// The next brief from the project itself is still the first.
	if _, b := e.brief("--json"); !b.Since.First {
		t.Errorf("the lane's brief moved the mark: %+v", b.Since)
	}
}

func TestBriefMeMarkdownAndUsage(t *testing.T) {
	e := newNextEnv(t)
	e.setItems(boardIssue("PVTI_ready", "Ready", "feat: first thing", "", "P0", "", 1))
	out, _ := e.brief("--markdown", "--peek")
	for _, want := range []string{"# Brief: acme-widgets", "## Needs you", "## In flight", "## Since last brief", "## Ready", "## Inbox", "## Next"} {
		if !strings.Contains(out, want) {
			t.Errorf("markdown lacks %q:\n%s", want, out)
		}
	}
	for _, args := range [][]string{
		{"brief", "--me", "-C", e.root, "PVTI_ready"},
		{"brief", "--me", "-C", e.root, "--json", "--markdown"},
		{"brief", "--me", "-C", e.root, "--stdout"},
	} {
		if code, _, _ := hyp(args...); code != 2 {
			t.Errorf("hyp %v: code %d, want 2", args, code)
		}
	}
}
