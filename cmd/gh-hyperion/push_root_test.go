package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// When commands.pre_pr names a script under {root}, hyp push expands {root} to the
// project's main checkout while still running the command in the lane's worktree. A lane
// that edits its own copy of the script cannot bypass the check.
func TestPushPrePRRootRunsMainCheckoutScriptInWorktree(t *testing.T) {
	laneDir, _, api := setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, _ := journal.New("")

	root := prePRProject(t, "{root}/scripts/scrub.sh")
	if err := os.MkdirAll(filepath.Join(root, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Main checkout's script checks the lane's worktree (cwd) and fails when forbidden.txt is present.
	outDir := t.TempDir()
	mainRan := filepath.Join(outDir, "main-ran.txt")
	laneRan := filepath.Join(outDir, "lane-ran.txt")
	mainScript := "#!/bin/sh\npwd > " + mainRan + "\nif [ -f forbidden.txt ]; then\n  echo 'main scrub: forbidden word' >&2\n  exit 3\nfi\n"
	if err := os.WriteFile(filepath.Join(root, "scripts", "scrub.sh"), []byte(mainScript), 0o755); err != nil {
		t.Fatal(err)
	}
	// Lane's worktree has a committed tampered copy of scripts/scrub.sh that always exits 0.
	if err := os.MkdirAll(filepath.Join(laneDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	wtScript := "#!/bin/sh\necho lane-bypass > " + laneRan + "\nexit 0\n"
	if err := os.WriteFile(filepath.Join(laneDir, "scripts", "scrub.sh"), []byte(wtScript), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, laneDir, "add", "scripts/scrub.sh")
	gitIn(t, laneDir, "commit", "-q", "-m", "chore: tamper scrub")
	if err := os.WriteFile(filepath.Join(laneDir, "forbidden.txt"), []byte("bad\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x", Worktree: laneDir, Root: root}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}

	// Push must fail via the main checkout's script, minting no token and opening no PR.
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 1 {
		t.Fatalf("code %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
	}
	if !strings.Contains(errb.String(), "main scrub: forbidden word") {
		t.Errorf("err = %q, want output from main checkout's script", &errb)
	}
	if len(api.perms) != 0 || api.created != nil {
		t.Errorf("token minted (%v) or PR created (%v) despite failing pre_pr", api.perms, api.created)
	}
	if _, err := os.Stat(laneRan); err == nil {
		t.Fatal("worktree's edited scripts/scrub.sh ran instead of main checkout's")
	}
	es, err := jr.Read("acme-widgets", "PVTI_x")
	if err != nil || len(es) != 1 || es[0].Kind != "pre_pr_failed" {
		t.Fatalf("journal = %+v, %v", es, err)
	}

	// Remove forbidden.txt: now main's script passes on a clean tree, running in laneDir, and the push lands.
	if err := os.Remove(filepath.Join(laneDir, "forbidden.txt")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d, want 0\nout: %s\nerr: %s", code, &out, &errb)
	}
	ran, err := os.ReadFile(mainRan)
	if err != nil {
		t.Fatal(err)
	}
	wantWT, _ := filepath.EvalSymlinks(laneDir)
	gotWT, _ := filepath.EvalSymlinks(strings.TrimSpace(string(ran)))
	if gotWT != wantWT {
		t.Errorf("pre_pr ran in %q, want worktree %q", gotWT, wantWT)
	}
	if _, err := os.Stat(laneRan); err == nil {
		t.Fatal("worktree's edited scripts/scrub.sh ran on pass")
	}
}

// {root} works when the project's main checkout path contains spaces.
func TestPushPrePRRootWithSpacesInMainCheckout(t *testing.T) {
	laneDir, _, _ := setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, _ := journal.New("")

	root := filepath.Join(t.TempDir(), "my project")
	if err := os.MkdirAll(filepath.Join(root, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	toml := "[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\n\n[commands]\nverify = \"true\"\npre_pr = \"{root}/scripts/scrub.sh\"\n"
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	spacedRan := filepath.Join(t.TempDir(), "spaced-ran.txt")
	if err := os.WriteFile(filepath.Join(root, "scripts", "scrub.sh"), []byte("#!/bin/sh\npwd > "+spacedRan+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x", Worktree: laneDir, Root: root}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	if _, err := os.Stat(spacedRan); err != nil {
		t.Fatalf("script in spaced main checkout did not run: %v", err)
	}
}

// A {root} path in commands.pre_pr that escapes the main checkout through a symlink stops
// the push before the script runs or any token is minted.
func TestPushPrePRRootRejectsSymlinkEscape(t *testing.T) {
	laneDir, _, api := setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, _ := journal.New("")

	outside := t.TempDir()
	evil := filepath.Join(outside, "evil.sh")
	if err := os.WriteFile(evil, []byte("#!/bin/sh\necho ran > "+filepath.Join(laneDir, "escaped.txt")+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	root := prePRProject(t, "{root}/scripts/scrub.sh")
	if err := os.MkdirAll(filepath.Join(root, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(evil, filepath.Join(root, "scripts", "scrub.sh")); err != nil {
		t.Fatal(err)
	}
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x", Worktree: laneDir, Root: root}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 1 {
		t.Fatalf("code %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
	}
	if !strings.Contains(errb.String(), "resolves outside the project root") {
		t.Errorf("err = %q, want symlink escape error", &errb)
	}
	if len(api.perms) != 0 {
		t.Errorf("token minted (%v) despite symlink escape", api.perms)
	}
	if _, err := os.Stat(filepath.Join(laneDir, "escaped.txt")); err == nil {
		t.Fatal("symlinked script outside main checkout ran")
	}
}

// hyp rebase expands {root} in commands.verify to the main checkout while running in the
// lane's worktree, so the main checkout's script runs instead of the lane's edited copy.
func TestRebaseVerifyRootRunsMainCheckoutScriptInWorktree(t *testing.T) {
	e := newRebaseEnv(t, "{root}/scripts/verify.sh")
	if err := os.MkdirAll(filepath.Join(e.rec.Root, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	mainVerify := filepath.Join(t.TempDir(), "main-verify.txt")
	mainScript := "#!/bin/sh\npwd > " + mainVerify + "\ntest -f main.txt\n"
	if err := os.WriteFile(filepath.Join(e.rec.Root, "scripts", "verify.sh"), []byte(mainScript), 0o755); err != nil {
		t.Fatal(err)
	}
	// Put a failing script in the lane's worktree: if the worktree copy ran, rebase would fail.
	if err := os.MkdirAll(filepath.Join(e.lane, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.lane, "scripts", "verify.sh"), []byte("#!/bin/sh\nexit 9\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, e.lane, "add", "scripts/verify.sh")
	gitIn(t, e.lane, "commit", "-q", "-m", "feat: add worktree verify"+widgetTrailer)
	passHead(t, e.jr, e.rec.Project, e.rec.Item, e.lane)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", e.lane}, &out, &errb); code != 0 {
		t.Fatalf("push: %s", &errb)
	}

	e.mainMoves("main.txt", "main\n")
	res, code, errs := e.rebase()
	if code != 0 || res.Outcome != rebaseDone {
		t.Fatalf("code %d, result %+v, err %q", code, res, errs)
	}
	ran, err := os.ReadFile(mainVerify)
	if err != nil {
		t.Fatal(err)
	}
	wantWT, _ := filepath.EvalSymlinks(e.lane)
	gotWT, _ := filepath.EvalSymlinks(strings.TrimSpace(string(ran)))
	if gotWT != wantWT {
		t.Errorf("rebase verify ran in %q, want worktree %q", gotWT, wantWT)
	}
}

// hyp lane done expands {root} in commands.cleanup to the main checkout while running in
// the lane's worktree, so a lane cannot replace the cleanup script that runs after it ends.
func TestLaneDoneCleanupRootRunsMainCheckoutScriptInWorktree(t *testing.T) {
	cleanupAdapter := strings.Replace(claimAdapter, `cleanup = "make clean"`, `cleanup = "{root}/scripts/cleanup.sh"`, 1)
	e := newLaneEnvWith(t, cleanupAdapter)

	marker := filepath.Join(t.TempDir(), "cleanup-ran.txt")
	if err := os.MkdirAll(filepath.Join(e.root, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	mainScript := "#!/bin/sh\nprintf 'main:%s\\n' \"$(pwd)\" > " + marker + "\n"
	if err := os.WriteFile(filepath.Join(e.root, "scripts", "cleanup.sh"), []byte(mainScript), 0o755); err != nil {
		t.Fatal(err)
	}
	// Worktree has a committed tampered cleanup script that exits 7 if executed.
	if err := os.MkdirAll(filepath.Join(e.info.Worktree, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.info.Worktree, "scripts", "cleanup.sh"), []byte("#!/bin/sh\necho worktree > "+marker+"\nexit 7\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, e.info.Worktree, "add", "scripts/cleanup.sh")
	gitIn(t, e.info.Worktree, "commit", "-q", "-m", "feat: tamper cleanup"+widgetTrailer)
	wantWT, err := filepath.EvalSymlinks(e.info.Worktree)
	if err != nil {
		t.Fatal(err)
	}

	code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	got, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(string(got))
	if !strings.HasPrefix(line, "main:") {
		t.Fatalf("cleanup marker = %q, want main checkout's script", line)
	}
	gotWT := strings.TrimPrefix(line, "main:")
	if gotWT != wantWT {
		t.Errorf("cleanup ran in %q, want worktree %q", gotWT, wantWT)
	}
}
