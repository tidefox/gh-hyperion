package tui

import "testing"

// answered is a lane's conversation of one command and its answer.
func answered(t *testing.T, command, answer string) Model {
	t.Helper()
	return look{stream: []string{lineTurn, bash(20, "a", command), answerLine(18, "a", answer, false)}}.open(t, 120, 24)
}

// A tick says that a test passed: where the answer does not show it, there is none.
func TestATestIsDrawnAsItsAnswerSays(t *testing.T) {
	for command, c := range map[string][2]string{
		"gofmt -l .":                        {"cart/total.go", "FAIL gofmt -l .   cart/total.go"},
		"pytest -q 2>&1 | tail -3":          {"1 failed, 12 passed", "FAIL pytest -q 2>&1 | tail -3   1 failed, 12 passed"},
		"tsc --noEmit | head -5":            {"src/cart.ts(3,7): error TS2322", "FAIL tsc --noEmit | head -5   src/cart.ts(3,7): error TS2322"},
		"go test ./... | tail -3":           {"ok  \tacme/cart\t0.2s", "ok go test ./... | tail -3   ok acme/cart 0.2s"},
		"go test ./... | grep cart":         {"ok  \tacme/cart\t0.2s", "> go test ./... | grep cart   ok acme/cart 0.2s"},
		"go test ./...; git status --short": {"M cart.go", "> go test ./...; git status --short   M cart.go"},
		lookVerify + " 2>&1 | grep -c ok":   {"12", "> = Local verify   12"},
		lookVerify + " 2>&1 | tail -1":      {"ok  \tacme/tax\t0.2s", "ok = Local verify   ok acme/tax 0.2s"},
	} {
		has(t, plain(answered(t, command, c[0])), []string{c[1]}, nil)
	}
}

func TestARefusedCommitIsNotDrawnAsCommitted(t *testing.T) {
	const line = `git commit -m "fix(cart): round once"; git status --short`
	has(t, plain(answered(t, line, "commit-msg: refused: subject is not a conventional one")),
		[]string{"> git commit -m", "commit-msg: refused"}, []string{"Committed"})
	has(t, plain(answered(t, line, "[fix/cart 1a2b3c4] fix(cart): round once\n 1 file changed")),
		[]string{"ok Committed fix(cart): round once"}, nil)
	// The commit was made, and the line says what else came of it.
	has(t, plain(answered(t, `go test ./... | tail -1; git commit -qm "fix(cart): round once"`, "FAIL")),
		[]string{"FAIL Committed fix(cart): round once   a test failed"}, nil)
}

func TestSummaryKeepsWhatFailed(t *testing.T) {
	m := look{stream: []string{lineTurn,
		editCall(30, "a", "/w/list.go"), answerLine(29, "a", "<tool_use_error>String to replace not found in file.</tool_use_error>", true),
		callLine(28, "b", "Read", map[string]any{"file_path": "/w/gone.go"}), answerLine(27, "b", "File does not exist.", true),
		bash(26, "c", "grep -rn Size widgets"), answerLine(25, "c", "Exit code 1", true),
	}}.open(t, 100, 24)
	has(t, plain(press(m, "v", "v")), []string{
		"FAIL Edit /w/list.go   String to replace not found in file.", "FAIL Read /w/gone.go   File does not exist.", "> grep -rn Size widgets",
	}, []string{"failed"})
}

func TestALargeAnswerIsNotTheHarnesssWrapper(t *testing.T) {
	m := look{stream: []string{lineTurn, bash(20, "a", "scripts/seed.sh"),
		answerLine(18, "a", "<persisted-output>\nOutput too large (58.7KB). Full output saved to: /state/acme/x.txt\n\nPreview (first 2KB):\nseeding\n...\n</persisted-output>", false),
	}}.open(t, 100, 24)
	has(t, plain(m), []string{"> scripts/seed.sh   output too large, 58.7KB"}, []string{"persisted"})
	has(t, plain(press(m, "v")), []string{"  seeding"}, []string{"persisted", "/state/acme"})
}
