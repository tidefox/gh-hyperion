package hook

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// withHead makes the hook see a fixed head commit and tree state for the test.
func withHead(t *testing.T, sha string, dirty bool) {
	t.Helper()
	old := headState
	headState = func(context.Context, string) (string, bool) { return sha, dirty }
	t.Cleanup(func() { headState = old })
}

func lastVerdict(t *testing.T, jr *journal.Journal, rec lanerec.Info) journal.Entry {
	t.Helper()
	es, err := jr.Read(rec.Project, rec.Item)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(es) - 1; i >= 0; i-- {
		if _, ok := es[i].Fields["state"]; ok {
			return es[i]
		}
	}
	t.Fatalf("no verdict in the journal: %+v", es)
	return journal.Entry{}
}

func TestVerifyJournalsPassWithTheHeadSHA(t *testing.T) {
	jr, rec, _ := lane(t)
	withHead(t, "aaa111", false)
	Verify(context.Background(), jr, rec, "s", (&fakeRun{outputs: []string{"ok"}, codes: []int{0}}).run)
	e := lastVerdict(t, jr, rec)
	if e.Kind != lanerec.KindVerifyPassed || e.Fields["state"] != "pass" || e.Fields["sha"] != "aaa111" {
		t.Errorf("entry = %+v", e)
	}
	if got := lanerec.VerdictAt(mustRead(t, jr, rec), "aaa111"); got != lanerec.VerdictPass {
		t.Errorf("VerdictAt = %q, want pass", got)
	}
}

func TestVerifyNonZeroExitIsFail(t *testing.T) {
	jr, rec, _ := lane(t)
	withHead(t, "bbb222", false)
	Verify(context.Background(), jr, rec, "s", (&fakeRun{outputs: []string{"boom"}, codes: []int{2}}).run)
	e := lastVerdict(t, jr, rec)
	if e.Kind != lanerec.KindVerifyFailed || e.Fields["state"] != "fail" || e.Fields["sha"] != "bbb222" {
		t.Errorf("entry = %+v", e)
	}
	if got := lanerec.VerdictAt(mustRead(t, jr, rec), "bbb222"); got != lanerec.VerdictFail {
		t.Errorf("VerdictAt = %q, want fail", got)
	}
}

// A command that could not run to an exit says nothing about the code: it is blocked, not
// failed.
func TestVerifyThatCannotRunIsBlocked(t *testing.T) {
	cases := map[string]Runner{
		"timeout": func(context.Context, string, string, time.Duration) (string, int, bool) { return "slow", -1, true },
		"no exit": func(context.Context, string, string, time.Duration) (string, int, bool) { return "no sh", -1, false },
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			jr, rec, _ := lane(t)
			withHead(t, "ccc333", false)
			Verify(context.Background(), jr, rec, "s", run)
			e := lastVerdict(t, jr, rec)
			if e.Kind != lanerec.KindVerifyFailed || e.Fields["state"] != "blocked" {
				t.Errorf("entry = %+v", e)
			}
		})
	}
	t.Run("broken adapter", func(t *testing.T) {
		jr, rec, _ := lane(t)
		withHead(t, "ccc333", false)
		rec.Root = ""
		Verify(context.Background(), jr, rec, "s", (&fakeRun{}).run)
		if e := lastVerdict(t, jr, rec); e.Fields["state"] != "blocked" {
			t.Errorf("entry = %+v", e)
		}
	})
}

func TestVerdictAtIsNotVerifiedWithoutARunAtThatSHA(t *testing.T) {
	jr, rec, _ := lane(t)
	withHead(t, "aaa111", false)
	Verify(context.Background(), jr, rec, "s", (&fakeRun{outputs: []string{"ok"}, codes: []int{0}}).run)
	es := mustRead(t, jr, rec)
	for _, sha := range []string{"other", ""} {
		if got := lanerec.VerdictAt(es, sha); got != lanerec.VerdictNotVerified {
			t.Errorf("VerdictAt(%q) = %q, want not_verified", sha, got)
		}
	}
	if got := lanerec.VerdictAt(nil, "aaa111"); got != lanerec.VerdictNotVerified {
		t.Errorf("empty journal: %q", got)
	}
}

// A run over a dirty tree checked something other than the commit, so the commit stays
// not verified.
func TestVerdictAtIgnoresADirtyTree(t *testing.T) {
	jr, rec, _ := lane(t)
	withHead(t, "ddd444", true)
	Verify(context.Background(), jr, rec, "s", (&fakeRun{outputs: []string{"ok"}, codes: []int{0}}).run)
	if got := lanerec.VerdictAt(mustRead(t, jr, rec), "ddd444"); got != lanerec.VerdictNotVerified {
		t.Errorf("VerdictAt = %q, want not_verified", got)
	}
}

// The latest run at a SHA is the verdict: a fail then a pass at the same commit is a pass.
func TestVerdictAtTakesTheLatestRun(t *testing.T) {
	jr, rec, _ := lane(t)
	withHead(t, "eee555", false)
	f := &fakeRun{outputs: []string{"bad", "ok"}, codes: []int{1, 0}}
	Verify(context.Background(), jr, rec, "s", f.run)
	if got := lanerec.VerdictAt(mustRead(t, jr, rec), "eee555"); got != lanerec.VerdictFail {
		t.Errorf("after fail: %q", got)
	}
	Verify(context.Background(), jr, rec, "s", f.run)
	if got := lanerec.VerdictAt(mustRead(t, jr, rec), "eee555"); got != lanerec.VerdictPass {
		t.Errorf("after pass: %q", got)
	}
}

// If the head moved while verify ran, the run did not check one commit.
func TestVerifyTreeThatMovesDuringTheRunIsDirty(t *testing.T) {
	jr, rec, _ := lane(t)
	shas := []string{"fff666", "fff777"}
	old := headState
	headState = func(context.Context, string) (string, bool) { s := shas[0]; shas = shas[1:]; return s, false }
	t.Cleanup(func() { headState = old })
	Verify(context.Background(), jr, rec, "s", (&fakeRun{outputs: []string{"ok"}, codes: []int{0}}).run)
	es := mustRead(t, jr, rec)
	for _, sha := range []string{"fff666", "fff777"} {
		if got := lanerec.VerdictAt(es, sha); got != lanerec.VerdictNotVerified {
			t.Errorf("VerdictAt(%s) = %q, want not_verified", sha, got)
		}
	}
}

func TestGitHeadStateReadsARealWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(cleanGitEnv(os.Environ()), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "a")
	git("commit", "-q", "-m", "one")
	want := git("rev-parse", "HEAD")

	sha, dirty := gitHeadState(context.Background(), dir)
	if sha != want || dirty {
		t.Errorf("clean tree: sha %q dirty %v, want %q false", sha, dirty, want)
	}
	if err := os.WriteFile(filepath.Join(dir, "b"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if sha, dirty = gitHeadState(context.Background(), dir); sha != want || !dirty {
		t.Errorf("untracked file: sha %q dirty %v, want %q true", sha, dirty, want)
	}
	if sha, _ = gitHeadState(context.Background(), t.TempDir()); sha != "" {
		t.Errorf("not a repository: sha %q, want empty", sha)
	}
}

func mustRead(t *testing.T, jr *journal.Journal, rec lanerec.Info) []journal.Entry {
	t.Helper()
	es, err := jr.Read(rec.Project, rec.Item)
	if err != nil {
		t.Fatal(err)
	}
	return es
}
