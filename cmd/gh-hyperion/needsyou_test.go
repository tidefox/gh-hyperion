package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/journal"
)

// foremanEnv is a project whose board holds a running lane (acme/widgets#31 in lane 2), a fake
// GitHub for the issue line, and a private state directory.
func foremanEnv(t *testing.T) (s *boardtest.Server, gh *fakeGitHub, sub string, jr *journal.Journal) {
	t.Helper()
	gh = newFakeGitHub(t)
	s = boardtest.New(t).On("Project", "project.json").On("Items", "claim-items-running.json").On("SetStatus", "set-status-needs-you.json")
	oldAPI := boardAPI
	boardAPI = s.URL
	t.Cleanup(func() { boardAPI = oldAPI })
	_, sub = project(t, goodAdapter)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, _ = journal.New("")
	return
}

func TestWakeDecision(t *testing.T) {
	_, _, sub, jr := foremanEnv(t)
	run1 := func(args ...string) (int, string, string) {
		return hyp(append([]string{"wake-decision", "-C", sub}, args...)...)
	}
	jr.Append("acme-widgets", "PVTI_x", "claim", nil)
	for i := 0; i < 3; i++ { // asking never uses the budget
		if code, out, _ := run1("PVTI_x", "ci_failed"); code != 0 || out != "wake\n" {
			t.Fatalf("ask %d: code %d, out %q", i, code, out)
		}
	}
	for i := 1; i <= 2; i++ {
		code, out, errb := run1("--record", "--reason", "build failed", "PVTI_x", "ci_failed")
		if code != 0 || out != "wake\n" {
			t.Fatalf("record %d: code %d, out %q, err %q", i, code, out, errb)
		}
	}
	code, out, _ := run1("PVTI_x", "ci_failed")
	if code != 0 || out != "needs-you\n" {
		t.Fatalf("after two wakes: code %d, out %q", code, out)
	}
	code, _, errb := run1("--record", "PVTI_x", "ci_failed")
	if code != 1 || !strings.Contains(errb, "2 of 2 wakes") {
		t.Fatalf("a third wake: code %d, err %q", code, errb)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_x")
	if len(es) != 3 {
		t.Fatalf("journal %+v", es)
	}
	code, out, _ = run1("--json", "PVTI_x", "permission_prompt")
	var d struct{ Decision, Kind string }
	if json.Unmarshal([]byte(out), &d) != nil || code != 0 || d.Decision != "needs-you" || d.Kind != "permission_prompt" {
		t.Fatalf("json: code %d, out %q", code, out)
	}
	for _, args := range [][]string{{}, {"PVTI_x"}, {"PVTI_x", "Bad Kind"}, {"a", "b", "c"}} {
		if code, _, _ := run1(args...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
}

func TestNeedsYouMovesAndPostsOneLine(t *testing.T) {
	s, gh, sub, jr := foremanEnv(t)
	screen := strings.Repeat("old line\n", 150) + "the last line\n"
	var out, errb bytes.Buffer
	code := runWith([]string{"needs-you", "-C", sub, "--kind", "ci_failed", "--reason", "2 checks failed:\n@dana build `x` <b>", "--screen", "-", "PVTI_claim0102"},
		strings.NewReader(screen), &out, &errb)
	if code != 0 {
		t.Fatalf("code %d, err %q", code, &errb)
	}
	if set, _ := s.Last("SetStatus"); set.Vars["option"] != "opt_needs_you" || set.Vars["item"] != "PVTI_claim0102" {
		t.Errorf("SetStatus %v", set.Vars)
	}
	want := "/repos/acme/widgets/issues/31/comments hyperion: needs you (lane 2): ci_failed: 2 checks failed: dana build 'x' b"
	if len(gh.comments) != 1 || gh.comments[0] != want {
		t.Fatalf("comments %q, want %q", gh.comments, want)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_claim0102")
	if len(es) != 1 || es[0].Kind != "needs_you" || es[0].Fields["failure_kind"] != "ci_failed" || es[0].Fields["commented"] != true || es[0].Fields["screen"] != "PVTI_claim0102.screen.txt" {
		t.Fatalf("journal %+v", es)
	}
	p, _ := jr.File("acme-widgets", "PVTI_claim0102", ".screen.txt")
	b, err := os.ReadFile(p)
	if err != nil || strings.Count(string(b), "\n") != 100 || !strings.HasSuffix(string(b), "the last line\n") {
		t.Fatalf("screen %d lines, %v", strings.Count(string(b), "\n"), err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Errorf("screen mode %v", st.Mode())
	}

	// The next tick finds it in Needs you with its line posted: nothing is repeated.
	s.On("Items", "foreman-items-needsyou.json")
	moves := len(s.Ops())
	out.Reset()
	if code := runWith([]string{"needs-you", "-C", sub, "--kind", "ci_failed", "--reason", "again", "PVTI_claim0102"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("second: code %d, err %q", code, &errb)
	}
	if len(gh.comments) != 1 || !strings.Contains(out.String(), "already in Needs you") {
		t.Errorf("second call: comments %q, out %q", gh.comments, &out)
	}
	for _, op := range s.Ops()[moves:] {
		if op == "SetStatus" {
			t.Error("moved a second time")
		}
	}
}

func TestNeedsYouLinePostFailureIsRetried(t *testing.T) {
	s, gh, sub, jr := foremanEnv(t)
	gh.failComment = true
	code, _, errb := hyp("needs-you", "-C", sub, "--kind", "choked", "--reason", "frozen", "PVTI_claim0102")
	if code != 1 || !strings.Contains(errb, "is in Needs you, but its line was not posted") {
		t.Fatalf("code %d, err %q", code, errb)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_claim0102")
	if len(es) != 1 || es[0].Fields["commented"] != false {
		t.Fatalf("journal %+v", es)
	}
	// Now in Needs you with no line: the next call posts it and does not move again.
	s.On("Items", "foreman-items-needsyou.json")
	gh.failComment = false
	if code, _, errb = hyp("needs-you", "-C", sub, "--kind", "choked", "--reason", "frozen", "PVTI_claim0102"); code != 0 {
		t.Fatalf("retry: code %d, err %q", code, errb)
	}
	if len(gh.comments) != 1 {
		t.Errorf("comments %q", gh.comments)
	}
}

func TestNeedsYouUsageAndRefusals(t *testing.T) {
	_, gh, sub, _ := foremanEnv(t)
	for _, args := range [][]string{
		{}, {"--kind", "x", "--reason", "r"}, {"--kind", "x", "PVTI_claim0102"}, {"--kind", "Bad", "--reason", "r", "PVTI_claim0102"},
	} {
		if code, _, _ := hyp(append([]string{"needs-you", "-C", sub}, args...)...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
	if code, _, errb := hyp("needs-you", "-C", sub, "--kind", "x", "--reason", "r", "PVTI_nosuchitem"); code != 1 || !strings.Contains(errb, "no item") {
		t.Errorf("unknown item: code %d, err %q", code, errb)
	}
	if len(gh.comments) != 0 {
		t.Errorf("comments %q", gh.comments)
	}
	_ = time.Now
}
