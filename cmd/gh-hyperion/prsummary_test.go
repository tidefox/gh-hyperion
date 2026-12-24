package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func TestSafeSummary(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"plain markdown is kept", "## What changed\n\nAdds *CSV*, see `a.go`.\n", "## What changed\n\nAdds *CSV*, see `a.go`."},
		{"a closing keyword closes nothing", "Fixes #12 and closes: acme/widgets#9", "Fixes `#12` and closes: `acme/widgets#9`"},
		{"nor by URL", "resolves https://github.com/acme/widgets/issues/9", "resolves `https://github.com/acme/widgets/issues/9`"},
		{"a plain reference is kept", "Follows #12", "Follows #12"},
		{"nobody is mentioned", "Ask @dana or (@acme/team)", "Ask `@dana` or (`@acme/team`)"},
		{"an address is no mention", "a@b.example", "a@b.example"},
		{"code is kept", "`fixes #12 @dana <b>`", "`fixes #12 @dana <b>`"},
		{"a lone backtick opens no code", "a ` b @dana", "a ` b `@dana`"},
		{"HTML is shown, not hidden", "<!-- hidden --> <details>", "&lt;!-- hidden --> &lt;details>"},
		{"less than is kept", "a < b", "a < b"},
		{"fenced code is kept", "```go\n@dana <b>\n```\n@dana", "```go\n@dana <b>\n```\n`@dana`"},
		{"an open fence is closed", "~~~~\ncode", "~~~~\ncode\n~~~~"},
		{"a forged proof line is dropped", "a\nhyperion: proof: tier S, verify pass\n> `Hyperion: Proof: tier S`\nb", "a\nb"},
	} {
		if got := safeSummary(c.in); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func writeSummaryFile(t *testing.T, laneDir, text string) string {
	t.Helper()
	p := filepath.Join(laneDir, lanerec.Dir, lanerec.FilePRSummary)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPushOpensWithTheSummaryAndKeepsItUpToDate(t *testing.T) {
	laneDir, jr, api := reviewLane(t, "")
	writeSummaryFile(t, laneDir, "## What changed\n\nRows export as CSV. Fixes #99\n")
	pushOK(t, "-C", laneDir)
	body, _ := api.created["body"].(string)
	if !strings.HasPrefix(body, "## What changed\n\nRows export as CSV. Fixes `#99`") || strings.Contains(body, "left no summary") {
		t.Fatalf("body %q", body)
	}

	// The same summary again writes nothing; a new one replaces the body.
	pushOK(t, "-C", laneDir)
	if len(api.edited) != 0 {
		t.Fatalf("an unchanged body was written again: %q", api.edited)
	}
	for i, text := range []string{"Second account", "Third account"} {
		writeSummaryFile(t, laneDir, text)
		out, _ := pushOK(t, "-C", laneDir)
		if len(api.edited) != i+1 || !strings.HasPrefix(api.edited[i], text) || !strings.Contains(out, "updated the description of #5") {
			t.Fatalf("out %q, edited %q", out, api.edited)
		}
	}

	// Without the file the body stays, and so does one a person edited.
	p := writeSummaryFile(t, laneDir, "")
	pushOK(t, "-C", laneDir)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	pushOK(t, "-C", laneDir)
	api.edited = append(api.edited, "The owner's words")
	writeSummaryFile(t, laneDir, "Fourth account")
	out, _ := pushOK(t, "-C", laneDir)
	if len(api.edited) != 3 || !strings.Contains(out, "was edited on GitHub") {
		t.Fatalf("out %q, edited %q", out, api.edited)
	}
	if es, _ := jr.Read("acme-widgets", "PVTI_x"); len(nonVerifyEntries(es)) == 0 {
		t.Fatal("no push journaled")
	}
}

func TestPushWithoutASummaryListsTheCommits(t *testing.T) {
	laneDir, _, api := reviewLane(t, "")
	gitIn(t, laneDir, "update-ref", "refs/remotes/origin/main", "main")
	pushOK(t, "-C", laneDir)
	body, _ := api.created["body"].(string)
	if !strings.HasPrefix(body, "The lane left no summary. Its commits:\n\n- feat: add a widget\n\n") || !strings.Contains(body, "Lane ") {
		t.Fatalf("body %q", body)
	}
	// A summary that comes on a later turn replaces it.
	writeSummaryFile(t, laneDir, "Now there is one")
	pushOK(t, "-C", laneDir)
	if len(api.edited) != 1 || !strings.HasPrefix(api.edited[0], "Now there is one") {
		t.Fatalf("edited %q", api.edited)
	}
}

func TestPushNeverRewritesABodyFile(t *testing.T) {
	laneDir, _, api := reviewLane(t, "")
	writeSummaryFile(t, laneDir, "The lane's account")
	f := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(f, []byte("My own words\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pushOK(t, "-C", laneDir, "--body-file", f)
	pushOK(t, "-C", laneDir)
	if body, _ := api.created["body"].(string); !strings.HasPrefix(body, "My own words") || strings.Contains(body, "account") || len(api.edited) != 0 {
		t.Fatalf("body %q, edited %q", body, api.edited)
	}
}

// What goes wrong with the summary is a warning, and a symlink's target is never posted.
func TestASummaryNeverStopsAPush(t *testing.T) {
	laneDir, _, api := reviewLane(t, "")
	p := writeSummaryFile(t, laneDir, "First")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("super-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, p); err != nil {
		t.Skip("symlinks unsupported:", err)
	}
	_, errb := pushOK(t, "-C", laneDir)
	if body, _ := api.created["body"].(string); strings.Contains(body, "super-secret") || !strings.Contains(errb, "summary is left out") {
		t.Fatalf("body %q, err %q", body, errb)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	writeSummaryFile(t, laneDir, strings.Repeat("a long line\n", maxSummaryBytes/12+5))
	api.failEdit = true
	if _, errb = pushOK(t, "-C", laneDir); !strings.Contains(errb, "was not updated") {
		t.Fatalf("err %q", errb)
	}
	api.failEdit = false
	pushOK(t, "-C", laneDir)
	if len(api.edited) != 1 || !strings.Contains(api.edited[0], "is cut here") || len(api.edited[0]) > maxSummaryBytes+1000 {
		t.Fatalf("edited %d bodies", len(api.edited))
	}
}

func TestPushScansTheSummaryBeforeAnyToken(t *testing.T) {
	laneDir, _, api := scanLane(t, `grep -q FORBIDDEN && exit 1; exit 0`)
	writeSummaryFile(t, laneDir, "A FORBIDDEN word")
	if code, _, errb := pushRun("-C", laneDir); code != 1 || !strings.Contains(errb, "commands.scan stopped") || len(api.perms) != 0 {
		t.Fatalf("code %d, err %q, tokens %v", code, errb, api.perms)
	}
}
