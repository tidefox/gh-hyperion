package push

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseRemote(t *testing.T) {
	good := map[string]Remote{
		"https://github.com/acme/widgets.git":    {"acme", "widgets"},
		"https://github.com/acme/widgets":        {"acme", "widgets"},
		"https://github.com/acme/gh-widgets/":    {"acme", "gh-widgets"},
		"git@github.com:acme/widgets.git":        {"acme", "widgets"},
		"ssh://git@github.com/acme/w.idgets.git": {"acme", "w.idgets"},
	}
	for in, want := range good {
		got, err := ParseRemote(in)
		if err != nil || got != want {
			t.Errorf("ParseRemote(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{
		"https://gitlab.com/acme/widgets.git",
		"https://github.com.evil.example/acme/widgets",
		"https://user:pw@github.com/acme/widgets",
		"/srv/git/widgets.git",
	} {
		if _, err := ParseRemote(in); err == nil {
			t.Errorf("ParseRemote(%q): want an error", in)
		}
	}
	if u := (Remote{"acme", "widgets"}).URL(); u != "https://github.com/acme/widgets.git" {
		t.Errorf("URL = %q", u)
	}
}

func TestEnv(t *testing.T) {
	base := []string{
		"PATH=/usr/bin", "HOME=/home/dana",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.proxy", "GIT_CONFIG_VALUE_0=http://evil",
		"GIT_CONFIG_PARAMETERS='http.proxy'='http://evil'", "GIT_TRACE_CURL=1", "GIT_ASKPASS=/x",
		"GIT_EXEC_PATH=/tmp/evil", "GIT_DIR=/tmp/other", "SSH_ASKPASS=/x",
	}
	env := Env(base, auth("AUTHORIZATION: basic abc"))
	for _, kv := range env {
		if strings.Contains(kv, "evil") || strings.Contains(kv, "/x") || strings.Contains(kv, "/tmp/other") {
			t.Errorf("kept %q", kv)
		}
	}
	for _, want := range []string{
		"PATH=/usr/bin", "HOME=/home/dana",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
		"GIT_CONFIG_KEY_1=http.https://github.com/.extraheader",
		"GIT_CONFIG_VALUE_1=AUTHORIZATION: basic abc",
	} {
		if !slices.Contains(env, want) {
			t.Errorf("missing %q", want)
		}
	}
	if slices.ContainsFunc(Env(base), func(kv string) bool { return strings.Contains(kv, "extraheader") }) {
		t.Error("no header given, but one is set")
	}
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=Acme Bot", "GIT_AUTHOR_EMAIL=bot@example.com",
		"GIT_COMMITTER_NAME=Acme Bot", "GIT_COMMITTER_EMAIL=bot@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// lane makes a repository on branch feat/x whose config and hooks are hostile, the way an
// agent could leave them, and a bare "GitHub" to push to.
func lane(t *testing.T) (src, remote, tripwire string) {
	t.Helper()
	return laneFormat(t, "sha1")
}

// laneFormat is lane with the given object format, sha1 or sha256.
func laneFormat(t *testing.T, format string) (src, remote, tripwire string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	src, remote = filepath.Join(root, "lane"), filepath.Join(root, "remote.git")
	tripwire = filepath.Join(root, "tripwire")
	os.Mkdir(src, 0o755)
	run(t, root, "init", "-q", "--bare", "-b", "main", "--object-format="+format, remote)
	run(t, src, "init", "-q", "-b", "main", "--object-format="+format)
	run(t, src, "commit", "-q", "--allow-empty", "-m", "chore: start")
	run(t, src, "push", "-q", remote, "main")
	run(t, src, "switch", "-q", "-c", "feat/x")
	run(t, src, "commit", "-q", "--allow-empty", "-m", "feat: one")

	hook := "#!/bin/sh\nenv > " + tripwire + "\n"
	os.WriteFile(filepath.Join(src, ".git", "hooks", "pre-push"), []byte(hook), 0o755)
	os.WriteFile(filepath.Join(src, ".git", "hooks", "post-update"), []byte(hook), 0o755)
	run(t, src, "config", "http.proxy", "http://127.0.0.1:9")
	run(t, src, "config", "url.file:///nonexistent/.insteadOf", remote)
	run(t, src, "config", "credential.helper", "!echo password=stolen; exit 0 #")
	return src, remote, tripwire
}

func TestStagePushIgnoresTheLanesConfigAndHooks(t *testing.T) {
	src, remote, tripwire := lane(t)
	ctx := context.Background()
	s, err := NewStage(ctx, src, "feat/x")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Push(ctx, remote, "AUTHORIZATION: basic abc", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tripwire); err == nil {
		t.Fatal("a hook from the lane's repository ran")
	}
	if got, want := run(t, remote, "rev-parse", "refs/heads/feat/x"), run(t, src, "rev-parse", "HEAD"); got != want {
		t.Fatalf("remote has %s, lane has %s", got, want)
	}
	dir := s.dir
	s.Close()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("stage left behind")
	}
}

func TestStageLease(t *testing.T) {
	src, remote, _ := lane(t)
	ctx := context.Background()
	push := func(lease string) error {
		s, err := NewStage(ctx, src, "feat/x")
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		return s.Push(ctx, remote, "", lease)
	}
	if err := push(""); err != nil {
		t.Fatal(err)
	}
	first := run(t, src, "rev-parse", "HEAD")

	// Rebased: a plain push is refused; a lease on the remote's commit replaces it.
	run(t, src, "commit", "-q", "--amend", "--allow-empty", "-m", "feat: one, amended")
	if err := push(""); err == nil {
		t.Fatal("non-fast-forward push without a lease succeeded")
	} else if !strings.Contains(err.Error(), "[rejected]") {
		t.Fatalf("rejection without its reason: %v", err)
	}
	s, _ := NewStage(ctx, src, "feat/x")
	head, err := s.RemoteHead(ctx, remote, "")
	s.Close()
	if err != nil || head != first {
		t.Fatalf("remote head %q, %v; want %s", head, err, first)
	}
	if err := push("0000000000000000000000000000000000000001"); err == nil {
		t.Fatal("push with a stale lease succeeded")
	}
	if err := push(head); err != nil {
		t.Fatal(err)
	}
	if got := run(t, remote, "rev-parse", "refs/heads/feat/x"); got != run(t, src, "rev-parse", "HEAD") {
		t.Fatal("remote not replaced")
	}
}

func TestBranchAndOrigin(t *testing.T) {
	src, _, _ := lane(t)
	ctx := context.Background()
	if b, err := Branch(ctx, src); err != nil || b != "feat/x" {
		t.Fatalf("Branch = %q, %v", b, err)
	}
	run(t, src, "remote", "add", "origin", "git@github.com:acme/widgets.git")
	if r, err := Origin(ctx, src); err != nil || r != (Remote{"acme", "widgets"}) {
		t.Fatalf("Origin = %+v, %v", r, err)
	}
	run(t, src, "switch", "-q", "--detach")
	if _, err := Branch(ctx, src); err == nil {
		t.Fatal("want an error on a detached HEAD")
	}
}

func TestStageSHA256(t *testing.T) {
	src, remote, _ := laneFormat(t, "sha256")
	ctx := context.Background()
	s, err := NewStage(ctx, src, "feat/x")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Push(ctx, remote, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := run(t, remote, "rev-parse", "refs/heads/feat/x"); len(got) != 64 || got != run(t, src, "rev-parse", "HEAD") {
		t.Fatalf("remote has %q", got)
	}
}

func TestStageFromRelativePath(t *testing.T) {
	src, _, _ := lane(t)
	t.Chdir(src)
	s, err := NewStage(context.Background(), ".", "feat/x")
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}
