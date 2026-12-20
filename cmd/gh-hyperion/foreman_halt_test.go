package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
)

func TestForemanHaltStatusCanClaimAndResume(t *testing.T) {
	e := newLaneEnv(t)
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = time.Now })

	code, out, errb := hyp("foreman", "halt", "-C", e.root, "--reason", "release freeze")
	if code != 0 || !strings.Contains(out, "halted") || !strings.Contains(out, "release freeze") {
		t.Fatalf("foreman halt: code %d, out %q, err %q", code, out, errb)
	}
	haltFile := filepath.Join(e.jr.Root, "acme-widgets", "foreman.halt")
	if _, err := os.Stat(haltFile); err != nil {
		t.Fatalf("halt file not in the project's state dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.jr.Root, "acme-widgets", "foreman.pause")); err == nil {
		t.Fatal("a halt must not write the pause file")
	}

	clock = func() time.Time { return now.Add(3 * time.Minute) }
	code, out, errb = hyp("status", "-C", e.root, "--no-checks")
	if code != 0 || !strings.Contains(out, "halted") || !strings.Contains(out, "release freeze") || !strings.Contains(out, "3m ago") {
		t.Fatalf("status while halted: code %d, out %q, err %q", code, out, errb)
	}

	var d foreman.ClaimDecision
	code, out, errb = hyp("foreman", "can-claim", "-C", e.root, "--json")
	if code != 0 {
		t.Fatalf("can-claim halted: code %d, err %q", code, errb)
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil || d.Allow || d.StoppedBy != foreman.StopHalted || d.Halted == nil {
		t.Fatalf("can-claim halted: %+v (%v) in %q", d, err, out)
	}
	if code, out, _ := hyp("foreman", "can-claim", "-C", e.root); code != 0 || !strings.HasPrefix(out, "stop: halted") {
		t.Fatalf("can-claim halted plain: code %d, out %q", code, out)
	}

	if es, _ := e.jr.Read("acme-widgets", foreman.ForemanItem); countKind(es, foreman.KindHalt) != 1 || es[len(es)-1].Fields["reason"] != "release freeze" {
		t.Errorf("the halt is not journaled with its reason: %+v", es)
	}

	// A pause beside the halt: resume clears both, as one act.
	if code, _, errb := hyp("foreman", "pause", "-C", e.root); code != 0 {
		t.Fatalf("pause: code %d, err %q", code, errb)
	}
	code, out, errb = hyp("foreman", "resume", "-C", e.root)
	if code != 0 || !strings.Contains(out, "resumed") {
		t.Fatalf("resume: code %d, out %q, err %q", code, out, errb)
	}
	if es, _ := e.jr.Read("acme-widgets", foreman.ForemanItem); countKind(es, foreman.KindResume) != 1 {
		t.Errorf("the clear is not journaled: %+v", es)
	}
	if code, out, _ := hyp("status", "-C", e.root, "--no-checks"); code != 0 || strings.Contains(out, "halted") || strings.Contains(out, "paused") {
		t.Fatalf("status after resume: code %d, out %q", code, out)
	}
	if code, out, _ := hyp("foreman", "can-claim", "-C", e.root); code != 0 || out != "allow\n" {
		t.Fatalf("can-claim after resume: code %d, out %q", code, out)
	}
	if code, out, _ := hyp("foreman", "resume", "-C", e.root); code != 0 || !strings.Contains(out, "not paused") {
		t.Fatalf("second resume: code %d, out %q", code, out)
	}

	// Resume on its own clears a halt, and a damaged halt file fails closed until it does.
	if err := os.WriteFile(haltFile, []byte("{broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := hyp("foreman", "can-claim", "-C", e.root); code != 1 {
		t.Fatalf("damaged halt file can-claim: code %d, want 1", code)
	}
	if code, _, _ := hyp("status", "-C", e.root, "--no-checks"); code != 1 {
		t.Fatalf("damaged halt file status: code %d, want 1", code)
	}
	if code, out, _ := hyp("foreman", "resume", "-C", e.root); code != 0 || !strings.Contains(out, "resumed") {
		t.Fatalf("resume damaged halt file: code %d, out %q", code, out)
	}
	for _, args := range [][]string{{"foreman", "halt", "extra"}, {"foreman", "halt", "--bogus"}} {
		if code, _, _ := hyp(args...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
}

// The risk: a halt that lets one lane through. Every lane that would be woken, pushed or sent
// to a human is left alone, and no op kills a pane; a merge still closes its lane, with no claim.
func TestTickDoesNothingToALaneWhileHalted(t *testing.T) {
	e := newLaneEnv(t)
	now := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = time.Now })

	head := e.commit(t)
	e.pushed(t, head, 7)
	e.beat(t, hook.Beat{Event: "Stop", Time: now})

	// Without a halt this lane (red CI, turn ended) is woken.
	if s := e.tick(t, "alive", "done\n"); s.Action != foreman.ActWake {
		t.Fatalf("setup: the lane should wake without a halt: %+v", s)
	}

	if code, _, errb := hyp("foreman", "halt", "-C", e.root, "--reason", "freeze"); code != 0 {
		t.Fatalf("halt: code %d, err %q", code, errb)
	}
	for _, pane := range []string{"alive", "exited", "missing"} {
		s := e.tick(t, pane, "done\n")
		if s.Action != foreman.ActNone || len(s.Ops) != 0 || s.Record != nil || !strings.Contains(s.Reason, "halted") {
			t.Fatalf("pane %s while halted: %+v", pane, s)
		}
	}

	redPR := e.gh.pr
	e.gh.pr = "pr_merged.json"
	var out, errb bytes.Buffer
	args := []string{"tick", "-C", e.root, "--pane", "alive", "--screen", "-", "--claims", "0", "PVTI_claim0102"}
	if code := runWith(args, strings.NewReader("done\n"), &out, &errb); code != 0 {
		t.Fatalf("tick merged: code %d, stderr %q", code, &errb)
	}
	var s foreman.Step
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Action != foreman.ActClose || s.ClaimNext || s.ClaimBlocked != foreman.StopHalted {
		t.Fatalf("merged while halted: %+v", s)
	}

	if code, _, errb := hyp("foreman", "resume", "-C", e.root); code != 0 {
		t.Fatalf("resume: code %d, err %q", code, errb)
	}
	e.gh.pr = redPR
	if s := e.tick(t, "alive", "done\n"); s.Action != foreman.ActWake {
		t.Fatalf("after resume the lane wakes again: %+v", s)
	}
}

func TestBriefAndNextShowAHalt(t *testing.T) {
	e := newNextEnv(t)
	if _, b := e.brief("--json", "--peek"); b.Foreman.Halted != nil {
		t.Fatalf("no halt yet: %+v", b.Foreman)
	}
	if code, _, errb := hyp("foreman", "halt", "-C", e.root, "--reason", "owner away"); code != 0 {
		t.Fatalf("halt: code %d, err %q", code, errb)
	}
	text, b := e.brief("--json", "--peek")
	if b.Foreman.Halted == nil || b.Foreman.Halted.Reason != "owner away" {
		t.Fatalf("brief --json lacks the halt: %q", text)
	}
	if line, _ := e.brief("--peek"); !strings.Contains(line, "halted since") || !strings.Contains(line, "owner away") {
		t.Errorf("brief text lacks the halt:\n%s", line)
	}
	if out := e.runText(); !strings.Contains(out, "Halt: halted since") {
		t.Errorf("hyp next lacks the halt:\n%s", out)
	}
	if rep := e.runJSON(); rep.Foreman.Halted == nil {
		t.Errorf("hyp next --json lacks the halt: %+v", rep.Foreman)
	}
	if code, _, _ := hyp("foreman", "resume", "-C", e.root); code != 0 {
		t.Fatal("resume failed")
	}
	if out := e.runText(); strings.Contains(out, "Halt:") {
		t.Errorf("hyp next shows a cleared halt:\n%s", out)
	}
}

// rex/foreman.lua must carry the halt through its claim gate, or it would log nothing and drop
// the claim it still owes once the halt ends.
func TestForemanScriptKnowsTheHalt(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "rex", "foreman.lua"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if n := strings.Count(src, `"halted"`); n < 3 {
		t.Fatalf(`rex/foreman.lua names "halted" %d times; the claim gate, the tick's claim_blocked and the start gate each need it`, n)
	}
}
