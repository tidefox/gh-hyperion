package lane

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
)

// A claim must see what a running lane has touched in every state git can hold it in, and
// must say so when it cannot look.
func TestPickComparesFilesRunningLanesChanged(t *testing.T) {
	ctx := context.Background()
	wt := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", wt, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = cleanEnv(os.Environ())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(wt, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	write("unstaged.go", "a")
	write("untouched.go", "a")
	git("add", ".")
	git("commit", "-q", "-m", "base")
	git("checkout", "-q", "-b", "work")
	write("committed/x.go", "a")
	git("add", ".")
	git("commit", "-q", "-m", "work")
	write("staged.go", "a")
	git("add", "staged.go")
	write("unstaged.go", "b")
	write("untracked.go", "a")
	write(Dir+"/brief.md", "a")

	ready := func(path string) board.Item {
		return board.Item{ID: "c", Kind: board.KindDraft, Status: board.Ready, Body: "```hyperion\npaths = [\"" + path + "\"]\n```\n"}
	}
	run := board.Item{ID: "r", Kind: board.KindDraft, Status: board.InProgress, Lane: "1", Body: "```hyperion\npaths = [\"predicted\"]\n```\n"}
	items := []board.Item{ready("a"), run}
	changed, warnings := RunningChanges(ctx, items, []Info{{Item: "r", Lane: "1", Worktree: wt}}, "main")
	if got, want := strings.Join(changed["r"], " "), "committed/x.go staged.go unstaged.go untracked.go"; got != want || len(warnings) != 0 {
		t.Fatalf("changed = %q, want %q (warnings %v)", got, want, warnings)
	}
	pick := func(path string, changed map[string][]string) error {
		_, err := Pick(PickInput{Items: []board.Item{ready(path), run}, Changed: changed, MaxLanes: 2})
		return err
	}
	for path, file := range map[string]string{"committed": "committed/x.go", "untracked.go": "untracked.go", "predicted/y.go": "predicted/y.go"} {
		if err := pick(path, changed); err == nil || !strings.Contains(err.Error(), "its paths overlap lane 1 at "+file) {
			t.Errorf("%s: %v, want an overlap at %s", path, err, file)
		}
	}
	if err := pick("untouched.go", changed); err != nil {
		t.Errorf("a file the lane did not change: %v", err)
	}

	// Unreadable: predicted paths alone, and a warning naming the lane.
	for name, local := range map[string][]Info{
		"another host":     nil,
		"missing worktree": {{Item: "r", Lane: "1", Worktree: filepath.Join(wt, "gone")}},
		"not a worktree":   {{Item: "r", Lane: "1", Worktree: filepath.Join(wt, "committed")}},
		"unknown base":     {{Item: "r", Lane: "1", Worktree: wt, Base: "no-such-ref"}},
	} {
		changed, warnings := RunningChanges(ctx, items, local, "main")
		if len(changed) != 0 || len(warnings) != 1 || !strings.Contains(warnings[0], "lane 1") {
			t.Errorf("%s: changed %v, warnings %q", name, changed, warnings)
		}
		if err := pick("untracked.go", changed); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
