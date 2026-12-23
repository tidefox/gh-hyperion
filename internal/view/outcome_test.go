package view

import (
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
)

func TestTestedSaysOnlyWhatTheAnswerShows(t *testing.T) {
	const errored = true
	for _, c := range []struct {
		command, answer string
		failed          bool
		want            Result
	}{
		// The exit code is the test's own.
		{"go test ./...", "ok  \tacme/cart\t0.2s", false, Passed},
		{"cd cart && go vet ./... && go test ./... 2>&1", "", false, Passed},
		{"(cd cart && go test ./...)", "", false, Passed},
		{"npm test", "handled 3 errors\n12 passed", false, Passed},
		{"go test ./...", "Exit code 1\npanic", errored, Failed},
		// gofmt ends well whatever it finds.
		{"gofmt -l .", "", false, Passed},
		{"gofmt -l .", "cart/total.go", false, Failed},
		{"gofmt -d cart", "diff cart/total.go.orig cart/total.go\n--- cart/total.go.orig", false, Failed},
		{"gofmt -l . && go test ./...", "cart/total.go\nok  \tacme/cart\t0.2s", false, Failed},
		{"gofmt -l -w .", "cart/total.go", false, Passed},
		{"git diff --name-only; gofmt -l .", "cart/total.go", false, Unknown},
		{"gofmt -l . | wc -l", "3", false, Unknown},
		// A pipe or a later command hides it, and the words name a failure...
		{"go test ./... | tail -3", "FAIL\tacme/cart\t0.2s\nFAIL", false, Failed},
		{"pytest -q 2>&1 | tail -3", "1 failed, 12 passed in 0.31s", false, Failed},
		{"cargo test 2>&1 | tail -4", "error: test failed, to rerun pass `--lib`", false, Failed},
		{"cargo test | tail -4", "test result: FAILED. 3 passed; 1 failed; 0 ignored", false, Failed},
		{"tsc --noEmit | head -5", "src/cart.ts(3,7): error TS2322: Type 'x'", false, Failed},
		{"go build ./... 2>&1 | head", "# acme/cart\ncart/total.go:3:5: undefined: total", false, Failed},
		{"npm run lint; git status --short", "✖ 2 problems (2 errors, 0 warnings)", false, Failed},
		{`go test ./... > /tmp/o 2>&1; echo "exit=$?"`, "exit=1", false, Failed},
		{"go vet ./...; echo $?", "2", false, Failed},
		// ...or a pass...
		{"go test ./... 2>&1 | tail -3", "ok  \tacme/cart\t0.2s", false, Passed},
		{"go vet ./... | tail -3; go test ./... | tail -3", "ok  \tacme/cart\t0.2s\n?   \tacme/web\t[no test files]", false, Passed},
		{"pytest -q | tail -1", "12 passed in 0.31s", false, Passed},
		{"cargo test | tail -2", "test result: ok. 12 passed; 0 failed; 0 ignored", false, Passed},
		{"go build ./... 2>&1 | head", "", false, Passed},
		{`go test ./... > /tmp/o 2>&1; echo "exit=$?"`, "exit=0", false, Passed},
		// ...or neither.
		{"go test ./... | head -2", "ok  \tacme/cart\t0.2s", false, Unknown},
		{"go test ./... 2>&1 | grep -v '^ok'", "?   \tacme/web\t[no test files]", false, Unknown},
		{"go test ./... 2>&1 | grep FAIL", "Exit code 1", errored, Unknown},
		{"go test ./... > /tmp/o 2>&1; git status --short", "", false, Unknown},
		{"go build ./... 2>/dev/null; true", "", false, Unknown},
		{"go vet ./...; ls cart", "total.go", false, Unknown},
		{"go test ./... | tail -1; echo $?", "0", false, Unknown}, // tail's
		{"go test ./... || true", "no required module provides acme/tax", false, Unknown},
		{"go test ./... &", "", false, Unknown},
		{"go test ./...", "ok  \tacme\nCommand did not complete within its 120s timeout and was moved to the background (ID: b1)", false, Unknown},
	} {
		if got := ParseCommand(c.command).Tested(Answer(c.answer), c.failed); got != c.want {
			t.Errorf("%s answers %q: %d, want %d", c.command, c.answer, got, c.want)
		}
	}
}

func TestVerifiedReadsTheVerifyAsOneCommand(t *testing.T) {
	const verify = "scripts/check.sh --all"
	for _, c := range []struct {
		command, answer string
		want            Result
	}{
		{verify, "", Passed},
		{verify + " 2>&1 | tail -3", "ok  \tacme/cart\t0.2s", Passed},
		{verify + " 2>&1 | tail -3", "all done", Unknown},
		{verify + "; git log -1", "2 failed", Failed},
	} {
		if got := ParseCommand(c.command).Verified(verify, c.answer, false); got != c.want {
			t.Errorf("%s answers %q: %d, want %d", c.command, c.answer, got, c.want)
		}
	}
}

func TestCommittedNeedsGitsWordWhereTheExitCodeIsHidden(t *testing.T) {
	const refused = "commit-msg: refused: subject is not a conventional one"
	for _, c := range []struct {
		command, answer string
		want            bool
	}{
		{`git commit -qm "fix(cart): round once"`, "", true},
		{`git add -A && git commit -qm "fix(cart): round once" && git status --short`, "", true},
		{`git commit -m "fix(cart): round once"; git status --short`, refused, false},
		{`git commit -m "fix(cart): round once" | tail -2`, "no changes added to commit", false},
		{`git commit -qm x && git status --short; git log --oneline -3`, "0f58c4d docs: the cart", false},
		{`git diff --quiet || git commit -qm x`, "", false},
		{`git commit -m "fix(cart): round once"; git status --short`, "[fix/cart 1a2b3c4] fix(cart): round once\n 1 file changed", true},
		{`git commit -m x; echo done`, "[detached HEAD 1a2b3c4] x\ndone", true},
		{"git status", "[main 1a2b3c4] x", false},
	} {
		if got := ParseCommand(c.command).Committed(c.answer, false); got != c.want {
			t.Errorf("%s answers %q: %v", c.command, c.answer, got)
		}
	}
	if ParseCommand("git commit -qm x").Committed("Exit code 1", true) {
		t.Error("a commit that failed")
	}
}

func TestAnAnswerTooLargeIsItsStartAndSaysSo(t *testing.T) {
	got := Answer("<persisted-output>\nOutput too large (58.7KB). Full output saved to: /state/acme/x.txt\n\nPreview (first 2KB):\nok  \tacme/cart\nok  \tacme/tax\n...\n</persisted-output>")
	if want := "ok  \tacme/cart\nok  \tacme/tax\noutput too large, 58.7KB"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	// What failed may be in the part that was cut.
	if r := ParseCommand("go test ./... 2>&1 | tail -900").Tested(got, false); r != Unknown {
		t.Errorf("the start of an answer is %d", r)
	}
}

// What just happened and the time of the full verify come from the same rules.
func TestTheStreamsFactsFollowTheAnswers(t *testing.T) {
	answer := func(clock, id, text string) string {
		return `{"type":"user","timestamp":"` + at(clock) + `","message":{"content":[{"type":"tool_result","tool_use_id":"` + id +
			`","content":[{"type":"text","text":"` + text + `"}]}]},"tool_use_result":"x"}`
	}
	l := newVerifyLane(t, board.InProgress, verifyBlock)
	l.stream(
		bashCall("01:00", "c1", "git commit -m 'feat: a row'; git status --short"), answer("01:01", "c1", "commit-msg: refused"),
		bashCall("02:00", "v1", verifyCmd), callResult("03:30", "v1", false),
		bashCall("04:00", "v2", verifyCmd+" 2>&1 | tail -3"), answer("04:10", "v2", "FAIL"),
		bashCall("05:00", "v3", verifyCmd), answer("07:00", "v3", "Command did not complete within its 120s timeout and was moved to the background (ID: b1)"),
	)
	v := l.view()
	for _, e := range v.Events {
		if e.Kind == EventCommitted {
			t.Errorf("a refused commit is an event: %+v", e)
		}
	}
	if v.VerifyTook != 90*time.Second {
		t.Errorf("the verify took %s, want that of the one that passed, 1m30s", v.VerifyTook)
	}
}
