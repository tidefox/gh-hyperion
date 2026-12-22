package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// laneEnvT is a claimed lane (PVTI_claim0102 in lane 2, real worktree), the board as the
// claim left it, a fake GitHub, and the helpers a foreman test needs.
type laneEnvT struct {
	*claimEnv
	gh   *fakeGitHub
	info lane.Info
}

func newLaneEnv(t *testing.T) *laneEnvT {
	t.Helper()
	return newLaneEnvWith(t, claimAdapter)
}

func newLaneEnvWith(t *testing.T, adapter string) *laneEnvT {
	t.Helper()
	e := newClaimEnv(t, adapter, "claim-items.json", writeOps)
	gh := newFakeGitHub(t)
	info := claimed(t, e)
	e.s.On("Items", "claim-items-running.json").On("SetStatus", "set-status-needs-you.json")
	return &laneEnvT{claimEnv: e, gh: gh, info: info}
}

func (e *laneEnvT) beat(t *testing.T, b hook.Beat) {
	t.Helper()
	if err := hook.WriteBeat(e.jr, lanerec.Info{Project: "acme-widgets", Item: "PVTI_claim0102"}, b); err != nil {
		t.Fatal(err)
	}
}

// replay writes the heartbeats a recorded lane left, in order, the way the hooks wrote them:
// "heartbeat" lines go through `hyp hook heartbeat`'s code, "verify" lines are the beats the
// verify hook writes itself.
func (e *laneEnvT) replay(t *testing.T, file string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "heartbeat", file))
	if err != nil {
		t.Fatal(err)
	}
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_claim0102"}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var l struct {
			By    string
			Input hook.Input
			Beat  hook.Beat
		}
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatalf("%s: %v in %q", file, err, line)
		}
		switch l.By {
		case "heartbeat":
			err = hook.Heartbeat(e.jr, rec, l.Input)
		case "verify":
			err = hook.WriteBeat(e.jr, rec, l.Beat)
		default:
			t.Fatalf("%s: unknown writer %q", file, l.By)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func (e *laneEnvT) commit(t *testing.T) string {
	t.Helper()
	if _, err := lane.Git(context.Background(), e.info.Worktree, "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-q", "--allow-empty", "-m", "feat: work"); err != nil {
		t.Fatal(err)
	}
	head, _ := lane.Git(context.Background(), e.info.Worktree, "rev-parse", "HEAD")
	return head
}

func (e *laneEnvT) pushed(t *testing.T, head string, pr int) {
	t.Helper()
	e.gh.head = head // what GitHub reports as the pull request's head
	e.jr.Append("acme-widgets", "PVTI_claim0102", "push", map[string]any{"sha": head, "branch": e.info.Branch, "pr": pr})
}

func (e *laneEnvT) tick(t *testing.T, pane, screen string) foreman.Step {
	t.Helper()
	var out, errb bytes.Buffer
	args := []string{"tick", "-C", e.root, "--pane", pane, "--screen", "-", "PVTI_claim0102"}
	if code := runWith(args, strings.NewReader(screen), &out, &errb); code != 0 {
		t.Fatalf("tick: code %d, stderr %q", code, &errb)
	}
	var s foreman.Step
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatalf("%v in %q", err, &out)
	}
	return s
}

func opNames(s foreman.Step) string {
	var parts []string
	for _, o := range s.Ops {
		switch o.Op {
		case "hyp":
			parts = append(parts, "hyp:"+o.Argv[0])
		case "key":
			parts = append(parts, "key:"+o.Key)
		default:
			parts = append(parts, o.Op)
		}
	}
	return strings.Join(parts, " ")
}

func TestTickFollowsALaneThroughItsTurns(t *testing.T) {
	e := newLaneEnv(t)
	jr := e.jr

	// Just claimed: working, nothing to do.
	if s := e.tick(t, "alive", "claude is thinking\n"); s.Action != "none" || !strings.Contains(s.Reason, "working") {
		t.Fatalf("fresh lane: %+v", s)
	}
	// The turn ends with nothing committed: a human is needed.
	e.beat(t, hook.Beat{Event: "Stop"})
	if s := e.tick(t, "alive", "done\n"); s.Action != "needs-you" || s.Kind != "no_commits" {
		t.Fatalf("no commits: %+v", s)
	}
	// With a commit, Hyperion pushes: the lane has no credential.
	if err := os.WriteFile(filepath.Join(e.info.Worktree, "widget.txt"), []byte("widget\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(context.Background(), e.info.Worktree, "add", "widget.txt"); err != nil {
		t.Fatal(err)
	}
	head := e.commit(t)
	s := tickPast(t, e, "alive", "done\n")
	if s.Action != "push" || len(s.Ops) != 1 || strings.Join(s.Ops[0].Argv, " ") != "push -C "+e.info.Worktree {
		t.Fatalf("push: %+v", s)
	}
	if e.gh.queries != 0 {
		t.Error("GitHub was read before anything was pushed")
	}

	// Pushed: CI is red, so the lane is woken. The failure is journaled for the brief.
	e.pushed(t, head, 7)
	s = e.tick(t, "alive", "done\n")
	if s.Action != "wake" || s.Kind != "ci_failed" || opNames(s) != "hyp:brief hyp:wake-decision hyp:lane close_pane reopen" || s.PR != 7 {
		t.Fatalf("red: %+v (%s)", s, opNames(s))
	}
	// The fresh session is told the diff stat and the end of the log this tick fetched.
	if p := s.Ops[len(s.Ops)-1].Prompt; !strings.Contains(p, "widget.txt") || !strings.Contains(p, "--- FAIL: TestWidgetExport") {
		t.Errorf("failure note:\n%s", p)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_claim0102")
	last := es[len(es)-1]
	if last.Kind != "failure" || last.Fields["failure_kind"] != "ci_failed" || !strings.Contains(last.Fields["output"].(string), "gh run view --job 9001 --log-failed -R acme/widgets") {
		t.Fatalf("journal tail %+v", last)
	}
	// A second tick before the wake lands does not journal the same failure again.
	e.tick(t, "alive", "done\n")
	if es2, _ := jr.Read("acme-widgets", "PVTI_claim0102"); countKind(es2, "failure") != 1 {
		t.Errorf("failure journaled %d times", countKind(es2, "failure"))
	}

	// The wake is recorded by the op `hyp wake-decision --record`; run it as the script would.
	var argv []string
	for _, o := range s.Ops {
		if o.Op == "hyp" && o.Argv[0] == "wake-decision" {
			argv = o.Argv
		}
	}
	if code, out, errb := hyp(argv...); code != 0 || out != "wake\n" {
		t.Fatalf("wake-decision: code %d, out %q, err %q", code, out, errb)
	}
	// The lane works again (the Stop it was woken from no longer counts), then is green.
	if s := e.tick(t, "alive", "fixing\n"); s.Action != "none" {
		t.Fatalf("after the wake: %+v", s)
	}
	e.beat(t, hook.Beat{Event: "Stop"})
	e.gh.pr = "pr_green.json"
	if s := e.tick(t, "alive", "done\n"); s.Action != "review" || opNames(s) != "hyp:in-review" {
		t.Fatalf("green: %+v", s)
	}
	// Merged by the human: the lane is finished, then the next item is claimed.
	e.gh.pr = "pr_merged.json"
	s = e.tick(t, "alive", "done\n")
	if s.Action != "close" || !s.ClaimNext || opNames(s) != "hyp:board hyp:lane close_pane" {
		t.Fatalf("merged: %+v", s)
	}
	for _, o := range s.Ops {
		if strings.Contains(strings.Join(o.Argv, " "), "merge") {
			t.Errorf("an op merges: %v", o.Argv)
		}
	}
}

func countKind(es []journal.Entry, kind string) int {
	n := 0
	for _, e := range es {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

// A tick between a claim and its pane's label sees no pane. The first harness is starting, so
// the lane is not judged missing, no wake is journaled, and a later tick, past the grace, is
// not short of budget.
func TestTickGivesANewClaimGraceBeforeJudgingItsPaneMissing(t *testing.T) {
	e := newLaneEnv(t)
	for _, pane := range []string{"missing", "exited"} {
		if s := e.tick(t, pane, ""); s.Action != "none" || len(s.Ops) != 0 || !strings.Contains(s.Reason, "waiting for its pane") {
			t.Fatalf("pane %s just after the claim: %+v", pane, s)
		}
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if d, _ := foreman.Decide(es, foreman.KindChoked); d.Wakes != 0 {
		t.Fatalf("wakes spent: %+v", d)
	}
	now := time.Now()
	clock = func() time.Time { return now.Add(foreman.ClaimGrace + time.Minute) }
	t.Cleanup(func() { clock = time.Now })
	if s := e.tick(t, "missing", ""); s.Action != "wake" || opNames(s) != "hyp:brief hyp:wake-decision reopen" {
		t.Fatalf("past the grace: %+v (%s)", s, opNames(s))
	}
}

func TestTickChokeAndPrompt(t *testing.T) {
	e := newLaneEnv(t)
	// Half an hour on: a screen unchanged for twenty minutes, and a heartbeat as old: choked.
	start := time.Now()
	clock = func() time.Time { return start.Add(30 * time.Minute) }
	t.Cleanup(func() { clock = time.Now })
	e.beat(t, hook.Beat{Time: start.Add(time.Minute), Event: "PostToolUse"})
	p, _ := e.jr.File("acme-widgets", "PVTI_claim0102", ".choke")
	foreman.ObserveScreen(p, foreman.HashScreen("stuck\n"), start.Add(10*time.Minute))
	s := e.tick(t, "alive", "stuck\n")
	if s.Action != "wake" || s.Kind != "choked" || opNames(s) != "hyp:brief hyp:wake-decision key:escape send key:enter" {
		t.Fatalf("choked: %+v (%s)", s, opNames(s))
	}
	// The pane is gone: the session is resumed, not typed into.
	s = e.tick(t, "missing", "")
	if s.Action != "wake" || opNames(s) != "hyp:brief hyp:wake-decision reopen" {
		t.Fatalf("missing pane: %+v (%s)", s, opNames(s))
	}
	// A permission prompt is the human's at once.
	e.beat(t, hook.Beat{Time: start.Add(29 * time.Minute), Event: "Notification", NotificationType: "permission_prompt"})
	if s := e.tick(t, "alive", "Allow?\n"); s.Action != "needs-you" || s.Kind != "permission_prompt" || s.Ops[0].Stdin != "screen" {
		t.Fatalf("prompt: %+v", s)
	}
	// An item in Needs you is left alone.
	e.s.On("Items", "foreman-items-needsyou.json")
	if s := e.tick(t, "alive", ""); s.Action != "none" || !strings.Contains(s.Reason, "Needs you") {
		t.Fatalf("needs you: %+v", s)
	}
}

func TestTickUsageAndStrangers(t *testing.T) {
	e := newLaneEnv(t)
	for _, args := range [][]string{{}, {"PVTI_claim0102"}, {"--pane", "alive"}, {"--pane", "gone", "PVTI_claim0102"}} {
		if code, _, _ := hyp(append([]string{"tick", "-C", e.root}, args...)...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
	// An item in a lane this host did not claim is not touched.
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var out, errb bytes.Buffer
	if code := run([]string{"tick", "-C", e.root, "--pane", "missing", "PVTI_claim0102"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "held by another host") {
		t.Fatalf("code %d, out %q, err %q", code, &out, &errb)
	}
}

func TestStatus(t *testing.T) {
	e := newLaneEnv(t)
	e.beat(t, hook.Beat{Time: time.Now().Add(-3 * time.Minute), Event: "PostToolUse"})
	code, out, errb := hyp("status", "-C", e.root, "--no-checks")
	if code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 {
		t.Fatalf("lines %q", lines)
	}
	// Leading line shows lanes running and width in force; then lane 1 (other host) and lane 2 (ours).
	want0 := "lanes: 2/2"
	want1 := "PVTI_claim0104\tacme/widgets#12\tIn progress\t1\tother-host\t-\t-\t-\t-\tRunning board work"
	want2 := "PVTI_claim0102\tacme/widgets#31\tIn progress\t2\tworking\t3m\t-\t-\t" + e.info.Branch + "\tfeat(export): Add widget export"
	if lines[0] != want0 || lines[1] != want1 || lines[2] != want2 {
		t.Fatalf("got\n%s\nwant\n%s\n%s\n%s", out, want0, want1, want2)
	}
	if e.gh.queries != 0 {
		t.Error("--no-checks read GitHub")
	}

	// With checks: the pull request of a pushed lane and its verdict.
	head := e.commit(t)
	e.pushed(t, head, 7)
	code, out, errb = hyp("status", "-C", e.root, "--json")
	var rows []statusRow
	if code != 0 || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 2 {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	if r := rows[1]; r.Item != "PVTI_claim0102" || r.PR != 7 || r.Verdict != "red" || r.Host != "local" || r.Activity != "working" {
		t.Errorf("row %+v", r)
	}
	if r := rows[0]; r.Host != "other" || r.PR != 0 {
		t.Errorf("other host's row %+v", r)
	}
}

func TestInReview(t *testing.T) {
	e := newLaneEnv(t)
	e.s.On("SetStatus", "set-status-in-progress.json")
	code, out, errb := hyp("in-review", "-C", e.root, "--pr", "https://github.com/acme/widgets/pull/7", "PVTI_claim0102")
	if code != 0 || !strings.Contains(out, "moved to In review") {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	if set, _ := e.s.Last("SetStatus"); set.Vars["option"] != "opt_in_review" {
		t.Errorf("SetStatus %v", set.Vars)
	}
	if len(e.gh.comments) != 1 || !strings.HasSuffix(e.gh.comments[0], "hyperion: ready for review: https://github.com/acme/widgets/pull/7 (CI is green)") {
		t.Fatalf("comments %q", e.gh.comments)
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if last := es[len(es)-1]; last.Kind != "review_requested" || last.Fields["commented"] != true {
		t.Fatalf("journal %+v", last)
	}
	// The board now shows it In review: repeating changes nothing.
	e.s.On("Items", "foreman-items-inreview.json")
	if code, out, _ = hyp("in-review", "-C", e.root, "PVTI_claim0102"); code != 0 || !strings.Contains(out, "already in review") || len(e.gh.comments) != 1 {
		t.Fatalf("again: code %d, out %q, comments %q", code, out, e.gh.comments)
	}
}

// A lane claimed again must not read the push of the run before: a merged pull request from
// an earlier claim of the same item cannot close the new lane.
func TestTickIgnoresAnEarlierRunsPullRequest(t *testing.T) {
	e := newLaneEnv(t)
	head := e.commit(t)
	e.pushed(t, head, 3)
	e.jr.Append("acme-widgets", "PVTI_claim0102", "close", nil)
	e.jr.Append("acme-widgets", "PVTI_claim0102", "claim", map[string]any{"worktree": e.info.Worktree, "branch": e.info.Branch, "lane": "2"})
	e.gh.pr = "pr_merged.json" // pull request 3 is merged: the old run's
	e.beat(t, hook.Beat{Event: "Stop"})
	queries := e.gh.queries
	s := tickPast(t, e, "alive", "done\n")
	if s.Action != "push" || s.PR != 0 || e.gh.queries != queries {
		t.Fatalf("a new run read the old run's pull request: %+v (queries %d to %d)", s, queries, e.gh.queries)
	}
	for _, o := range s.Ops {
		if len(o.Argv) > 0 && (o.Argv[0] == "board" || o.Argv[0] == "lane") {
			t.Errorf("closing op %v", o.Argv)
		}
	}
}

// A harness sends an idle_prompt Notification after the turn has ended. It is not work, and it
// must not hide the Stop before it: the lane's pull request is still looked at.
func TestTickAfterALateIdlePrompt(t *testing.T) {
	e := newLaneEnvWith(t, strings.Replace(claimAdapter, `cleanup = "make clean"`, `cleanup = "true"`, 1))
	head := e.commit(t)
	e.pushed(t, head, 7)
	e.replay(t, "late-idle.jsonl")

	// Green: the lane goes to In review, not left as working.
	e.gh.pr = "pr_green.json"
	if s := e.tick(t, "alive", "waiting for your input\n"); s.Action != "review" || opNames(s) != "hyp:in-review" {
		t.Fatalf("green after an idle prompt: %+v (%s)", s, opNames(s))
	}
	if code, out, _ := hyp("status", "-C", e.root, "--no-checks", "--json"); code != 0 || !strings.Contains(out, `"activity": "turn-ended"`) {
		t.Errorf("status after an idle prompt (code %d): %s", code, out)
	}

	// Merged: the lane closes, the item reaches Done, and the lane is freed.
	e.gh.pr = "pr_merged.json"
	s := e.tick(t, "alive", "waiting for your input\n")
	if s.Action != "close" || !s.ClaimNext || opNames(s) != "hyp:board hyp:lane close_pane" {
		t.Fatalf("merged after an idle prompt: %+v (%s)", s, opNames(s))
	}
	e.s.On("SetStatus", "set-status-in-progress.json")
	for _, o := range s.Ops {
		if o.Op != "hyp" {
			continue
		}
		if code, out, errb := hyp(o.Argv...); code != 0 {
			t.Fatalf("%v: code %d, out %q, err %q", o.Argv, code, out, errb)
		}
	}
	if set, ok := e.s.Last("SetStatus"); !ok || set.Vars["option"] != "opt_done" || set.Vars["item"] != "PVTI_claim0102" {
		t.Errorf("the item did not reach Done: %+v, %v", set, ok)
	}
	if clr, ok := e.s.Last("ClearField"); !ok || clr.Vars["item"] != "PVTI_claim0102" {
		t.Errorf("the lane was not freed: %+v, %v", clr, ok)
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if last := es[len(es)-1]; last.Kind != "close" {
		t.Errorf("the close is not journaled: %+v", last)
	}
}

// A lane whose heartbeat file an idle_prompt already replaced (the Stop is lost) is closed all
// the same once its pull request merged, whatever the activity says.
func TestTickClosesAMergedLaneWhateverItsActivity(t *testing.T) {
	for name, b := range map[string]hook.Beat{
		"idle prompt": {Event: "Notification", NotificationType: "idle_prompt"},
		"tool use":    {Event: "PostToolUse", Tool: "Bash"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newLaneEnv(t)
			head := e.commit(t)
			e.pushed(t, head, 7)
			e.beat(t, b)
			e.gh.pr = "pr_merged.json"
			if s := e.tick(t, "alive", "waiting for your input\n"); s.Action != "close" || opNames(s) != "hyp:board hyp:lane close_pane" {
				t.Fatalf("%+v (%s)", s, opNames(s))
			}
		})
	}
}

func TestForemanPauseResumeStatusAndCanClaim(t *testing.T) {
	e := newLaneEnv(t)
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = time.Now })

	// Initially not paused: can-claim allows, status does not mention paused.
	code, out, errb := hyp("foreman", "can-claim", "-C", e.root, "--json")
	if code != 0 {
		t.Fatalf("can-claim initial: code %d, err %q", code, errb)
	}
	var d foreman.ClaimDecision
	if err := json.Unmarshal([]byte(out), &d); err != nil || !d.Allow {
		t.Fatalf("can-claim initial: %+v (%v) in %q", d, err, out)
	}
	if code, out, _ := hyp("status", "-C", e.root, "--no-checks"); code != 0 || strings.Contains(out, "paused") {
		t.Fatalf("status unpaused: code %d, out %q", code, out)
	}

	// Pause from the command line: stored in the project's state directory.
	code, out, errb = hyp("foreman", "pause", "-C", e.root, "--reason", "deploying release")
	if code != 0 || !strings.Contains(out, "paused") || !strings.Contains(out, "deploying release") {
		t.Fatalf("foreman pause: code %d, out %q, err %q", code, out, errb)
	}
	pauseFile := filepath.Join(e.jr.Root, "acme-widgets", "foreman.pause")
	if _, err := os.Stat(pauseFile); err != nil {
		t.Fatalf("pause file not in project state dir %s: %v", pauseFile, err)
	}

	// While paused: hyp status shows it (and keeps --json as an array of lanes).
	clock = func() time.Time { return now.Add(4 * time.Minute) }
	code, out, errb = hyp("status", "-C", e.root, "--no-checks")
	if code != 0 || !strings.Contains(out, "paused") || !strings.Contains(out, "deploying release") || !strings.Contains(out, "4m ago") {
		t.Fatalf("status while paused: code %d, out %q, err %q", code, out, errb)
	}
	if code, jout, jerr := hyp("status", "-C", e.root, "--no-checks", "--json"); code != 0 {
		t.Fatalf("status --json while paused: code %d, err %q", code, jerr)
	} else {
		var rows []statusRow
		if err := json.Unmarshal([]byte(jout), &rows); err != nil || len(rows) != 2 {
			t.Fatalf("status --json must stay a lane array: err=%v out=%q", err, jout)
		}
	}

	// While paused: can-claim stops claiming (both --json and plain text).
	code, out, errb = hyp("foreman", "can-claim", "-C", e.root, "--json")
	if code != 0 {
		t.Fatalf("can-claim paused: code %d, err %q", code, errb)
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil || d.Allow || d.StoppedBy != foreman.StopPaused {
		t.Fatalf("can-claim paused: %+v (%v) in %q", d, err, out)
	}
	if code, out, errb := hyp("foreman", "can-claim", "-C", e.root); code != 0 || !strings.HasPrefix(out, "stop: paused") {
		t.Fatalf("can-claim paused plain: code %d, out %q, err %q", code, out, errb)
	}

	// Clear the pause: status stops showing it, and can-claim allows again.
	code, out, errb = hyp("foreman", "resume", "-C", e.root)
	if code != 0 || !strings.Contains(out, "resumed") {
		t.Fatalf("foreman resume: code %d, out %q, err %q", code, out, errb)
	}
	if code, out, _ := hyp("status", "-C", e.root, "--no-checks"); code != 0 || strings.Contains(out, "paused") {
		t.Fatalf("status after resume: code %d, out %q", code, out)
	}
	if code, out, errb := hyp("foreman", "can-claim", "-C", e.root); code != 0 || out != "allow\n" {
		t.Fatalf("can-claim after resume plain: code %d, out %q, err %q", code, out, errb)
	}
	code, out, errb = hyp("foreman", "can-claim", "-C", e.root, "--json")
	if code != 0 {
		t.Fatalf("can-claim after resume: code %d, err %q", code, errb)
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil || !d.Allow {
		t.Fatalf("can-claim after resume: %+v (%v) in %q", d, err, out)
	}
	// Repeating resume is clean.
	if code, out, errb := hyp("foreman", "resume", "-C", e.root); code != 0 || !strings.Contains(out, "not paused") {
		t.Fatalf("second resume: code %d, out %q, err %q", code, out, errb)
	}

	// A corrupt pause file fails closed in can-claim and status, and resume clears it.
	if err := os.WriteFile(pauseFile, []byte("{broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := hyp("foreman", "can-claim", "-C", e.root); code != 1 {
		t.Fatalf("corrupt pause file can-claim: code %d, want 1", code)
	}
	if code, _, _ := hyp("status", "-C", e.root, "--no-checks"); code != 1 {
		t.Fatalf("corrupt pause file status: code %d, want 1", code)
	}
	if code, out, errb := hyp("foreman", "resume", "-C", e.root); code != 0 || !strings.Contains(out, "resumed") {
		t.Fatalf("resume corrupt pause file: code %d, out %q, err %q", code, out, errb)
	}
}

func TestForemanBudgetAndTickObeyPauseAndLimits(t *testing.T) {
	e := newLaneEnv(t)
	now := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = time.Now })

	head := e.commit(t)
	e.pushed(t, head, 7)

	tickArgs := func(extra ...string) foreman.Step {
		t.Helper()
		var out, errb bytes.Buffer
		args := append([]string{"tick", "-C", e.root, "--pane", "alive", "--screen", "-"}, extra...)
		args = append(args, "PVTI_claim0102")
		if code := runWith(args, strings.NewReader("done\n"), &out, &errb); code != 0 {
			t.Fatalf("tick %v: code %d, stderr %q", extra, code, &errb)
		}
		var s foreman.Step
		if err := json.Unmarshal(out.Bytes(), &s); err != nil {
			t.Fatalf("%v in %q", err, &out)
		}
		return s
	}

	// Pause: a running lane with red CI still wakes and is never killed.
	if code, _, errb := hyp("foreman", "pause", "-C", e.root, "--reason", "hold"); code != 0 {
		t.Fatalf("pause: code %d, err %q", code, errb)
	}
	e.beat(t, hook.Beat{Event: "Stop", Time: now})
	s := tickArgs("--claims", "2", "--max-claims", "2", "--until", now.Add(-time.Minute).Format(time.RFC3339))
	if s.Action != "wake" || s.Kind != "ci_failed" {
		t.Fatalf("running lane while paused/over-budget should still wake: %+v", s)
	}
	if last := s.Ops[len(s.Ops)-1]; last.Op != "reopen" || !last.Fresh {
		t.Fatalf("running lane session was killed: %+v", s.Ops)
	}

	// Merged while paused: lane closes, but claim_next is false.
	e.gh.pr = "pr_merged.json"
	s = tickArgs("--claims", "0", "--max-claims", "2", "--until", now.Add(time.Hour).Format(time.RFC3339))
	if s.Action != "close" || s.ClaimNext || s.ClaimBlocked != foreman.StopPaused {
		t.Fatalf("merged while paused: %+v", s)
	}

	// Resume: now within budget, so claim_next is true again.
	if code, _, errb := hyp("foreman", "resume", "-C", e.root); code != 0 {
		t.Fatalf("resume: code %d, err %q", code, errb)
	}
	s = tickArgs("--claims", "1", "--max-claims", "2", "--until", now.Add(time.Hour).Format(time.RFC3339))
	if s.Action != "close" || !s.ClaimNext || s.ClaimBlocked != "" {
		t.Fatalf("merged after resume within budget: %+v", s)
	}

	// Past claim-count budget: no claim.
	s = tickArgs("--claims", "2", "--max-claims", "2", "--until", now.Add(time.Hour).Format(time.RFC3339))
	if s.Action != "close" || s.ClaimNext || s.ClaimBlocked != foreman.StopMaxClaims {
		t.Fatalf("merged past max-claims: %+v", s)
	}

	// Past end time budget: no claim.
	s = tickArgs("--claims", "0", "--max-claims", "2", "--until", now.Format(time.RFC3339))
	if s.Action != "close" || s.ClaimNext || s.ClaimBlocked != foreman.StopUntil {
		t.Fatalf("merged past until: %+v", s)
	}

	// can-claim --for resolves an end time and blocks once the clock reaches it.
	code, out, errb := hyp("foreman", "can-claim", "-C", e.root, "--for", "2h", "--max-claims", "3", "--claims", "1", "--json")
	if code != 0 {
		t.Fatalf("can-claim --for: code %d, err %q", code, errb)
	}
	var d foreman.ClaimDecision
	if err := json.Unmarshal([]byte(out), &d); err != nil || !d.Allow || d.Remaining != 2 || !d.Until.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("can-claim --for: %+v (%v) in %q", d, err, out)
	}
	clock = func() time.Time { return now.Add(2 * time.Hour) }
	code, out, errb = hyp("foreman", "can-claim", "-C", e.root, "--until", d.Until.Format(time.RFC3339), "--max-claims", "3", "--claims", "1", "--json")
	if code != 0 {
		t.Fatalf("can-claim past until: code %d, err %q", code, errb)
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil || d.Allow || d.StoppedBy != foreman.StopUntil {
		t.Fatalf("can-claim past until: %+v (%v) in %q", d, err, out)
	}

	// Bad usage exits 2.
	for _, args := range [][]string{
		{"foreman"},
		{"foreman", "bogus"},
		{"foreman", "pause", "extra"},
		{"foreman", "resume", "extra"},
		{"foreman", "can-claim", "--claims", "-1"},
		{"foreman", "can-claim", "--max-claims", "-1"},
		{"foreman", "can-claim", "--until", "2026-12-14T00:00:00Z", "--for", "1h"},
		{"foreman", "can-claim", "--for", "0s"},
		{"foreman", "can-claim", "--until", "not-a-time"},
	} {
		if code, _, _ := hyp(args...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
}

// rex/foreman.lua must ask Go (`foreman can-claim`) before every claim, prior to fetching or
// launching lane.lua.
func TestForemanScriptChecksGateBeforeClaim(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "rex", "foreman.lua"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if !strings.Contains(src, `"foreman", "can-claim"`) {
		t.Fatal("rex/foreman.lua must call `hyp foreman can-claim`")
	}
	start := strings.Index(src, "local function claim_one()")
	if start < 0 {
		t.Fatal("no claim_one in rex/foreman.lua")
	}
	body := src[start:]
	gate, fetch, launch := strings.Index(body, "check_claim_gate("), strings.Index(body, "fetch_base()"), strings.Index(body, `"rex", "do", lane_script`)
	if gate < 0 || fetch < 0 || launch < 0 || gate > fetch || fetch > launch {
		t.Fatalf("claim_one must check_claim_gate before fetch_base and lane launch (gate=%d fetch=%d launch=%d)", gate, fetch, launch)
	}
}

func TestTickRebaseOptInConflictAndLeasedForcePush(t *testing.T) {
	// Without rebase.auto, an out-of-date green PR moves to In review and does not rebase.
	t.Run("default off", func(t *testing.T) {
		e := newLaneEnv(t)
		head := e.commit(t)
		e.pushed(t, head, 7)
		e.beat(t, hook.Beat{Event: "Stop"})
		e.gh.pr = "pr_behind.json"
		s := e.tick(t, "alive", "done\n")
		if s.Action != foreman.ActReview || opNames(s) != "hyp:in-review" {
			t.Fatalf("rebase.auto off: %+v (%s)", s, opNames(s))
		}
	})

	// With rebase.auto = true: working lane is not rebased; idle green behind PR gets one
	// hyp rebase; a conflict wakes the lane with files in its brief; once the lane rebases
	// itself, tick pushes with --force (leased).
	t.Run("auto rebase and conflict recovery", func(t *testing.T) {
		e := newLaneEnvWith(t, claimAdapter+"\n[rebase]\nauto = true\n")
		head := e.commit(t)
		e.pushed(t, head, 7)
		e.gh.pr = "pr_behind.json"

		// Working lane: tick refuses to rebase.
		e.beat(t, hook.Beat{Event: "PostToolUse", Tool: "Bash"})
		if s := e.tick(t, "alive", "working\n"); s.Action != foreman.ActNone || !strings.Contains(s.Reason, "working") {
			t.Fatalf("working lane: %+v", s)
		}

		// Turn ended + green + behind: tick schedules hyp rebase on the worktree.
		e.beat(t, hook.Beat{Event: "Stop"})
		s := e.tick(t, "alive", "done\n")
		if s.Action != foreman.ActRebase || len(s.Ops) != 1 || strings.Join(s.Ops[0].Argv, " ") != "rebase -C "+e.info.Worktree {
			t.Fatalf("behind green: %+v (%s)", s, opNames(s))
		}

		// Already in review + behind: still schedules hyp rebase.
		e.s.On("Items", "foreman-items-inreview.json")
		s = e.tick(t, "alive", "done\n")
		if s.Action != foreman.ActRebase || strings.Join(s.Ops[0].Argv, " ") != "rebase -C "+e.info.Worktree {
			t.Fatalf("behind in-review: %+v", s)
		}

		// Simulate hyp rebase failing with a conflict in a.txt: next tick wakes the lane
		// within its 2-wake budget and hyp brief lists the conflicting file.
		e.jr.Append("acme-widgets", "PVTI_claim0102", lanerec.KindRebaseFailed, map[string]any{
			"failure_kind": "conflict",
			"from":         head,
			"files":        "a.txt,b.go",
			"reason":       "rebasing onto origin/main conflicts in a.txt, b.go",
			"output":       "CONFLICT (content): Merge conflict in a.txt",
		})
		s = e.tick(t, "alive", "done\n")
		if s.Action != foreman.ActWake || s.Kind != "conflict" || opNames(s) != "hyp:brief hyp:wake-decision hyp:lane close_pane reopen" {
			t.Fatalf("after conflict: %+v (%s)", s, opNames(s))
		}
		for _, o := range s.Ops {
			if o.Op == "hyp" {
				if code, out, errb := hyp(o.Argv...); code != 0 {
					t.Fatalf("%v: code %d, out %q, err %q", o.Argv, code, out, errb)
				}
			}
		}
		brief, err := os.ReadFile(e.info.Brief)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"a.txt", "b.go", "CONFLICT (content): Merge conflict in a.txt"} {
			if !strings.Contains(string(brief), want) {
				t.Errorf("brief missing %q:\n%s", want, brief)
			}
		}

		// Lane adds a fast-forward commit on top of pushed head: plain hyp push (no --force).
		e.commit(t)
		e.beat(t, hook.Beat{Event: "Stop"})
		s = tickPast(t, e, "alive", "done\n")
		if s.Action != foreman.ActPush || strings.Join(s.Ops[0].Argv, " ") != "push -C "+e.info.Worktree {
			t.Fatalf("fast-forward commit: %+v", s)
		}

		// Lane rewrites history (rebases/amends so pushed head is no longer an ancestor):
		// tick emits hyp push -C <worktree> --force.
		ctx := context.Background()
		if _, err := lane.Git(ctx, e.info.Worktree, "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "reset", "-q", "--hard", "origin/main"); err != nil {
			t.Fatal(err)
		}
		if _, err := lane.Git(ctx, e.info.Worktree, "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-q", "--allow-empty", "-m", "feat: rebased work"); err != nil {
			t.Fatal(err)
		}
		e.beat(t, hook.Beat{Event: "Stop"})
		s = tickPast(t, e, "alive", "done\n")
		if s.Action != foreman.ActPush || len(s.Ops) != 1 || strings.Join(s.Ops[0].Argv, " ") != "push -C "+e.info.Worktree+" --force" {
			t.Fatalf("rebased lane push: %+v", s)
		}
	})
}

// newOperatorLaneEnv is newLaneEnv for a lane claimed with --self.
func newOperatorLaneEnv(t *testing.T) *laneEnvT {
	t.Helper()
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	gh := newFakeGitHub(t)
	code, out, errb := hyp("claim", "-C", e.root, "--self", "--harness", "claude-code")
	if code != 0 {
		t.Fatalf("claim --self: code %d, stderr %q", code, errb)
	}
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatal(err)
	}
	e.s.On("Items", "claim-items-running.json").On("SetStatus", "set-status-needs-you.json")
	return &laneEnvT{claimEnv: e, gh: gh, info: info}
}

// The foreman never acts on an operator-run lane's session: no pane, no heartbeat, a screen
// that looks like a prompt, red CI, none of it wakes, reopens, nudges or asks for a human.
// It still closes the lane when its pull request merges.
func TestTickLeavesAnOperatorLaneAlone(t *testing.T) {
	e := newOperatorLaneEnv(t)
	now := time.Now()
	clock = func() time.Time { return now.Add(time.Hour) } // long past the claim's grace
	t.Cleanup(func() { clock = time.Now })

	quiet := func(s foreman.Step, what string) {
		t.Helper()
		if s.Action != "none" || len(s.Ops) != 0 || s.Record != nil || !strings.Contains(s.Reason, "operator-run") && !strings.Contains(s.Reason, "pull request") {
			t.Fatalf("%s: %+v (%s)", what, s, opNames(s))
		}
	}
	quiet(e.tick(t, "missing", ""), "no pane, no heartbeat")
	quiet(e.tick(t, "exited", ""), "pane exited")
	quiet(e.tick(t, "alive", "Do you want to proceed?\n 1. Yes\n 2. No\n"), "a screen that asks a question")
	// Never judged: no choke observation was kept for it either.
	if p, _ := e.jr.File("acme-widgets", "PVTI_claim0102", ".choke"); fileExists(p) {
		t.Errorf("the foreman read a screen of an operator lane: %s", p)
	}

	head := e.commit(t)
	e.pushed(t, head, 7)
	e.gh.pr = "pr_mixed.json" // a failing check
	quiet(e.tick(t, "missing", ""), "red CI")
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	for _, kind := range []string{"wake", "failure", "needs_you"} {
		if n := countKind(es, kind); n != 0 {
			t.Errorf("%d %s entries for an operator lane", n, kind)
		}
	}

	// Commits the session has not pushed are the session's: the foreman does not push them.
	e.commit(t)
	e.gh.pr = "pr_green.json"
	if s := e.tick(t, "missing", ""); s.Action != "none" || len(s.Ops) != 0 {
		t.Errorf("unpushed commits on top of a green push: %+v", s)
	}

	e.gh.pr = "pr_merged.json"
	if s := e.tick(t, "missing", ""); s.Action != "close" || opNames(s) != "hyp:board hyp:lane" {
		t.Fatalf("merged: %+v (%s)", s, opNames(s))
	}
}

func TestTickMovesAnOperatorLaneToReviewOnGreenCI(t *testing.T) {
	e := newOperatorLaneEnv(t)
	head := e.commit(t)
	e.pushed(t, head, 7)
	e.gh.pr = "pr_green.json"
	if s := e.tick(t, "missing", ""); s.Action != "review" || opNames(s) != "hyp:in-review" {
		t.Fatalf("%+v (%s)", s, opNames(s))
	}
}

func TestStatusShowsAnOperatorLaneAsOperatorRun(t *testing.T) {
	e := newOperatorLaneEnv(t)
	code, out, errb := hyp("status", "-C", e.root, "--no-checks")
	if code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	want := "PVTI_claim0102\tacme/widgets#31\tIn progress\t2\toperator\t-\t-\t-\t" + e.info.Branch + "\tfeat(export): Add widget export"
	if len(lines) != 3 || lines[0] != "lanes: 2/2" || lines[2] != want {
		t.Fatalf("got\n%s\nwant header lanes: 2/2 and last line\n%s", out, want)
	}
	// choke says the same, instead of calling a lane with no pane or hooks stalled.
	for _, screen := range []string{"a", "a", "a"} {
		if code, out, errb := hyp("choke", "-C", e.root, "--screen-hash", screen, "PVTI_claim0102"); code != 0 || strings.TrimSpace(out) != "operator" {
			t.Fatalf("choke: code %d, %q, %q", code, out, errb)
		}
	}
}

func TestStatusShowsWidthInForce(t *testing.T) {
	e := newLaneEnv(t) // adapter has max_lanes = 2; 2 lanes running

	// Env narrows below the ceiling: header shows both width and ceiling.
	t.Setenv(lane.MaxLanesEnv, "1")
	code, out, errb := hyp("status", "-C", e.root, "--no-checks")
	if code != 0 {
		t.Fatalf("env=1: code %d, err %q", code, errb)
	}
	if first := strings.Split(out, "\n")[0]; first != "lanes: 2/1 (ceiling 2)" {
		t.Errorf("env=1 header = %q, want %q", first, "lanes: 2/1 (ceiling 2)")
	}

	// Flag overrides env: --max-lanes 2 over HYPERION_MAX_LANES=1.
	code, out, errb = hyp("status", "-C", e.root, "--no-checks", "--max-lanes", "2")
	if code != 0 {
		t.Fatalf("flag=2 over env=1: code %d, err %q", code, errb)
	}
	if first := strings.Split(out, "\n")[0]; first != "lanes: 2/2" {
		t.Errorf("flag=2 header = %q, want %q", first, "lanes: 2/2")
	}

	// --json stays a lane array even when width is narrowed.
	code, jout, jerr := hyp("status", "-C", e.root, "--no-checks", "--json")
	if code != 0 {
		t.Fatalf("json env=1: code %d, err %q", code, jerr)
	}
	var rows []statusRow
	if err := json.Unmarshal([]byte(jout), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("json env=1 must stay a lane array: err=%v out=%q", err, jout)
	}

	// Above ceiling is an error naming both numbers (both plain and --json, for foreman startup).
	for name, tc := range map[string]struct {
		env  string
		args []string
	}{
		"flag above ceiling": {"", []string{"--max-lanes", "4"}},
		"env above ceiling":  {"4", nil},
		"json above ceiling": {"", []string{"--max-lanes", "4", "--json"}},
	} {
		t.Setenv(lane.MaxLanesEnv, tc.env)
		args := append([]string{"status", "-C", e.root, "--no-checks"}, tc.args...)
		code, _, errb := hyp(args...)
		if code != 1 || !strings.Contains(errb, "4") || !strings.Contains(errb, "2") || !strings.Contains(errb, "project.max_lanes") {
			t.Errorf("%s: code %d, stderr %q", name, code, errb)
		}
	}
}

// A wake carries why CI failed: the bounded end of the failing job's log is journaled once,
// and the brief the wake rewrites shows it.
func TestTickJournalsTheFailedJobsLogTail(t *testing.T) {
	e := newLaneEnv(t)
	head := e.commit(t)
	e.pushed(t, head, 7)
	e.beat(t, hook.Beat{Event: "Stop"})
	if s := e.tick(t, "alive", "done\n"); s.Action != "wake" || s.Kind != "ci_failed" {
		t.Fatalf("red: %+v", s)
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	last := es[len(es)-1]
	log, _ := last.Fields["log"].(string)
	if last.Kind != "failure" || log == "" {
		t.Fatalf("journal tail %+v", last)
	}
	for _, want := range []string{"--- FAIL: TestWidgetExport", "export_test.go:41: exported 2 widgets, want 3", "##[error]Process completed with exit code 1."} {
		if !strings.Contains(log, want) {
			t.Errorf("the journaled log lacks %q:\n%s", want, log)
		}
	}
	for _, not := range []string{"FIRST-LINE-MARKER", "TestWidget001", "Post job cleanup", "2026-12-12T", "\x1b"} {
		if strings.Contains(log, not) {
			t.Errorf("the journaled log holds %q:\n%s", not, log)
		}
	}
	if len(log) > 4000 || strings.Count(log, "\n") > 70 {
		t.Errorf("the journaled log is %d bytes and %d lines, not bounded", len(log), strings.Count(log, "\n"))
	}
	if !strings.Contains(last.Fields["output"].(string), "gh run view --job 9001") {
		t.Errorf("the output no longer names the check: %v", last.Fields["output"])
	}

	// The brief shows the tail, fenced, apart from the check summary.
	brief := lane.Brief(lane.BriefInput{Item: board.Item{Title: "acme item"}, Lane: e.info, Journal: es})
	for _, want := range []string{"--- FAIL: TestWidgetExport", "build"} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief lacks %q:\n%s", want, brief)
		}
	}
	if strings.Contains(brief, "FIRST-LINE-MARKER") {
		t.Error("the brief holds the start of the log")
	}

	// Ticking again, before the wake lands, neither journals nor downloads the log again.
	e.tick(t, "alive", "done\n")
	if es2, _ := e.jr.Read("acme-widgets", "PVTI_claim0102"); countKind(es2, "failure") != 1 || e.gh.logFetches != 1 {
		t.Errorf("failure journaled %d times, log read %d times", countKind(es2, "failure"), e.gh.logFetches)
	}
}

// A log that cannot be read (expired, or no right to read it) never holds back a wake.
func TestTickWakesWhenTheLogIsGone(t *testing.T) {
	e := newLaneEnv(t)
	e.gh.noLogs = true
	head := e.commit(t)
	e.pushed(t, head, 7)
	e.beat(t, hook.Beat{Event: "Stop"})
	if s := e.tick(t, "alive", "done\n"); s.Action != "wake" || s.Kind != "ci_failed" {
		t.Fatalf("red: %+v", s)
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	last := es[len(es)-1]
	log, _ := last.Fields["log"].(string)
	if last.Kind != "failure" || !strings.Contains(log, "build") || !strings.Contains(log, "log unavailable") || !strings.Contains(log, "410") {
		t.Fatalf("journal tail %+v", last)
	}
}
