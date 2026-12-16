package attribution

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const dana = "Dana <dana@example.com>"

func laneEnv() []string {
	return append(append(as("Acme Bot", bot), noLane...), lane("HYPERION_HUMAN_COAUTHOR="+dana)...)
}

func TestHookAmendWithTrailerFlagKeepsEachLineOnce(t *testing.T) {
	cases := map[string]string{
		"existing co-author":    "Co-authored-by: " + dana,
		"existing tool":         "Assisted-by: claude-code:claude-opus-5-5",
		"co-author, other case": "co-authored-by: " + dana,
	}
	for name, flag := range cases {
		t.Run(name, func(t *testing.T) {
			dir := hookRepo(t)
			env := laneEnv()
			git(t, dir, env, "commit", "-q", "--allow-empty", "-m", "feat: add widget\n\nBody.")
			git(t, dir, env, "commit", "-q", "--amend", "--allow-empty", "--no-edit", "--trailer", flag)
			got := lastMessage(t, dir)
			want := "feat: add widget\n\nBody.\n\nAssisted-by: claude-code:claude-opus-5-5\nCo-authored-by: " + dana
			if got != want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestHookCollapsesARepeatedTrailer(t *testing.T) {
	// A repeat that a tool or template wrote, with another trailer between the two.
	dir := hookRepo(t)
	msg := "feat: add widget\n\nBody.\n\nAssisted-by: claude-code:claude-opus-5-5\nCo-authored-by: " + dana +
		"\nAssisted-by: claude-code:claude-opus-5-5\n"
	git(t, dir, laneEnv(), "commit", "-q", "--allow-empty", "-m", msg)
	got := lastMessage(t, dir)
	if n := strings.Count(got, "Assisted-by:"); n != 1 {
		t.Fatalf("%d Assisted-by lines, want 1:\n%s", n, got)
	}
	if n := strings.Count(got, "Co-authored-by:"); n != 1 {
		t.Fatalf("%d Co-authored-by lines, want 1:\n%s", n, got)
	}
	// Other trailers repeated stay: only the lines the hook owns are collapsed.
	msg = "feat: add widget\n\nAssisted-by: claude-code:claude-opus-5-5\nCo-authored-by: " + dana +
		"\nReviewed-by: Eve <eve@example.com>\nReviewed-by: Eve <eve@example.com>\n"
	git(t, dir, laneEnv(), "commit", "-q", "--allow-empty", "-m", msg)
	if n := strings.Count(lastMessage(t, dir), "Reviewed-by:"); n != 2 {
		t.Fatalf("hook touched a trailer that is not its own: %d Reviewed-by lines", n)
	}
}

func TestHookWithACommitTemplateCoauthor(t *testing.T) {
	dir := hookRepo(t)
	tmpl := filepath.Join(t.TempDir(), "template")
	if err := os.WriteFile(tmpl, []byte("\n\nCo-authored-by: "+dana+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, nil, "config", "commit.template", tmpl)
	env := laneEnv()
	git(t, dir, env, "commit", "-q", "--allow-empty", "--cleanup=strip", "-m", "feat: add widget")
	got := lastMessage(t, dir)
	if n := strings.Count(got, "Co-authored-by:"); n != 1 {
		t.Fatalf("%d Co-authored-by lines, want 1:\n%s", n, got)
	}
}
