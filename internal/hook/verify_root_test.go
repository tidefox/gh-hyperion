package hook

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// When commands.verify uses {root}, the Stop hook expands {root} to the project's main
// checkout while still running in the lane's worktree, so a lane cannot weaken a wrapper
// script by editing its own copy.
func TestVerifyExpandsRootToMainCheckoutInWorktree(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	base := t.TempDir()
	root := filepath.Join(base, "main")
	wt := filepath.Join(base, "worktree")
	for _, d := range []string{filepath.Join(root, "scripts"), filepath.Join(wt, "scripts")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	toml := "[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\n\n[commands]\nverify = \"{root}/scripts/verify.sh\"\n"
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	// Main checkout's script checks the worktree (cwd) for a marker file and records where it ran.
	mainScript := "#!/bin/sh\npwd > ran-from-main.txt\ntest -f good.txt || { echo 'main verify: missing good.txt' >&2; exit 2; }\n"
	if err := os.WriteFile(filepath.Join(root, "scripts", "verify.sh"), []byte(mainScript), 0o755); err != nil {
		t.Fatal(err)
	}
	// Worktree's copy tries to bypass the check by exiting 0 unconditionally.
	wtScript := "#!/bin/sh\necho worktree-bypass > ran-from-worktree.txt\nexit 0\n"
	if err := os.WriteFile(filepath.Join(wt, "scripts", "verify.sh"), []byte(wtScript), 0o755); err != nil {
		t.Fatal(err)
	}

	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_1", Root: root, Worktree: wt}

	// Before good.txt exists in the worktree, main's verify must block the stop.
	ans := Verify(context.Background(), jr, rec, "s1", ShellRunner)
	if !ans.Block || !strings.Contains(ans.Reason, "main verify: missing good.txt") {
		t.Fatalf("first verify = %+v, want block from main checkout script", ans)
	}
	if _, err := os.Stat(filepath.Join(wt, "ran-from-worktree.txt")); err == nil {
		t.Fatal("worktree's edited verify.sh ran instead of the main checkout's")
	}

	// Once good.txt exists in the worktree, main's verify passes and ran with cwd = wt.
	if err := os.WriteFile(filepath.Join(wt, "good.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans = Verify(context.Background(), jr, rec, "s1", ShellRunner)
	if ans.Block || ans.Notice != "" {
		t.Fatalf("second verify = %+v, want pass", ans)
	}
	ran, err := os.ReadFile(filepath.Join(wt, "ran-from-main.txt"))
	if err != nil {
		t.Fatal(err)
	}
	wantWT, _ := filepath.EvalSymlinks(wt)
	gotWT, _ := filepath.EvalSymlinks(strings.TrimSpace(string(ran)))
	if gotWT != wantWT {
		t.Errorf("verify ran in %q, want worktree %q", gotWT, wantWT)
	}
}

// A {root} path in commands.verify that escapes the main checkout via a symlink is refused
// rather than executed.
func TestVerifyRejectsRootSymlinkEscape(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	base := t.TempDir()
	root := filepath.Join(base, "main")
	outside := filepath.Join(base, "outside")
	wt := filepath.Join(base, "worktree")
	for _, d := range []string{filepath.Join(root, "scripts"), outside, wt} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	outsideScript := filepath.Join(outside, "evil.sh")
	if err := os.WriteFile(outsideScript, []byte("#!/bin/sh\necho ran > "+filepath.Join(wt, "escaped.txt")+"\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideScript, filepath.Join(root, "scripts", "verify.sh")); err != nil {
		t.Fatal(err)
	}
	toml := "[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\n\n[commands]\nverify = \"{root}/scripts/verify.sh\"\n"
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_1", Root: root, Worktree: wt}
	ans := Verify(context.Background(), jr, rec, "s1", ShellRunner)
	if !ans.Block || !strings.Contains(ans.Reason, "resolves outside the project root") {
		t.Fatalf("verify = %+v, want block naming symlink escape", ans)
	}
	if _, err := os.Stat(filepath.Join(wt, "escaped.txt")); err == nil {
		t.Fatal("symlinked script outside main checkout was executed")
	}
}
