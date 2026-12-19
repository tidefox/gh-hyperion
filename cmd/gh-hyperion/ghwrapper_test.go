package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// wrapperHost is a PATH with the gh wrapper first, a fake real gh after it, and a fake hyp
// that records how it was called. run executes the wrapper as `gh args...`.
type wrapperHost struct {
	t               *testing.T
	bin, real, logs string
	env             []string
}

func newWrapperHost(t *testing.T) *wrapperHost {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	root := t.TempDir()
	h := &wrapperHost{t: t, bin: filepath.Join(root, "bin"), real: filepath.Join(root, "real"), logs: filepath.Join(root, "logs")}
	for _, d := range []string{h.bin, h.real, h.logs} {
		os.Mkdir(d, 0o755)
	}
	src, err := os.ReadFile(filepath.Join("..", "..", "scripts", "gh-wrapper"))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(h.bin, "gh"), src, 0o755)
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(h.real, "gh"), "#!/bin/sh\necho \"real gh: token=${GH_TOKEN:-none} args=$*\" >>"+h.logs+"/gh\n")
	write(filepath.Join(h.real, "hyp"), "#!/bin/sh\necho \"hyp $*\" >>"+h.logs+"/hyp\n"+
		"[ -z \"$FAKE_HYP_FAIL\" ] || { echo 'token: no App' >&2; exit 1; }\necho ghs_wrapper_token\n")
	// No system directories on PATH: a host's own gh (CI runners have one) must not be found.
	// The fake scripts use shell builtins only.
	h.env = []string{"PATH=" + h.bin + ":" + h.real, "HOME=" + root}
	return h
}

func (h *wrapperHost) run(extraEnv []string, args ...string) (code int, stderr string) {
	h.t.Helper()
	os.Remove(filepath.Join(h.logs, "gh"))
	os.Remove(filepath.Join(h.logs, "hyp"))
	cmd := exec.Command(filepath.Join(h.bin, "gh"), args...)
	cmd.Env = append(append([]string{}, h.env...), extraEnv...)
	var e strings.Builder
	cmd.Stderr = &e
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), e.String()
	} else if err != nil {
		h.t.Fatal(err)
	}
	return 0, e.String()
}

func (h *wrapperHost) log(name string) string {
	b, _ := os.ReadFile(filepath.Join(h.logs, name))
	return strings.TrimSpace(string(b))
}

func TestGhWrapperRunsTheRealGhWithAToken(t *testing.T) {
	h := newWrapperHost(t)
	if code, errb := h.run(nil, "pr", "list"); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if got := h.log("gh"); got != "real gh: token=ghs_wrapper_token args=pr list" {
		t.Fatalf("gh ran as %q", got)
	}
	if got := h.log("hyp"); got != "hyp token" {
		t.Fatalf("hyp ran as %q", got)
	}
}

func TestGhWrapperNamesTheRepositoryItWasGiven(t *testing.T) {
	h := newWrapperHost(t)
	for name, c := range map[string]struct {
		env  []string
		args []string
	}{
		"-R":          {nil, []string{"pr", "list", "-R", "acme/widgets"}},
		"-R joined":   {nil, []string{"pr", "list", "-Racme/widgets"}},
		"--repo":      {nil, []string{"pr", "list", "--repo", "acme/widgets"}},
		"--repo=":     {nil, []string{"pr", "list", "--repo=acme/widgets"}},
		"host prefix": {nil, []string{"pr", "list", "-R", "github.com/acme/widgets"}},
		"GH_REPO":     {[]string{"GH_REPO=acme/widgets"}, []string{"pr", "list"}},
	} {
		if code, errb := h.run(c.env, c.args...); code != 0 {
			t.Fatalf("%s: code %d, stderr %q", name, code, errb)
		}
		if got := h.log("hyp"); got != "hyp token -R acme/widgets" {
			t.Errorf("%s: hyp ran as %q", name, got)
		}
	}
}

func TestGhWrapperLeavesAnAlreadyTokenedRunAlone(t *testing.T) {
	h := newWrapperHost(t)
	for _, env := range [][]string{{"GH_TOKEN=theirs"}, {"GITHUB_TOKEN=theirs"}} {
		if code, errb := h.run(env, "pr", "list"); code != 0 {
			t.Fatalf("%v: code %d, stderr %q", env, code, errb)
		}
		if h.log("hyp") != "" {
			t.Fatalf("%v: hyp was asked for a token", env)
		}
		if !strings.HasSuffix(h.log("gh"), "args=pr list") {
			t.Fatalf("%v: gh ran as %q", env, h.log("gh"))
		}
	}
}

func TestGhWrapperLeavesCommandsThatNeedNoTokenAlone(t *testing.T) {
	h := newWrapperHost(t)
	for _, args := range [][]string{{"auth", "token"}, {"--version"}, {"help"}, {"config", "get", "editor"}, {}} {
		if code, errb := h.run(nil, args...); code != 0 {
			t.Fatalf("%v: code %d, stderr %q", args, code, errb)
		}
		if h.log("hyp") != "" {
			t.Errorf("%v: hyp was asked for a token", args)
		}
		if strings.Contains(h.log("gh"), "token=ghs_") {
			t.Errorf("%v: gh got a token: %q", args, h.log("gh"))
		}
	}
}

func TestGhWrapperDoesNotRunGhWithoutAToken(t *testing.T) {
	h := newWrapperHost(t)
	code, errb := h.run([]string{"FAKE_HYP_FAIL=1"}, "pr", "list")
	if code != 1 || !strings.Contains(errb, "no App") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if h.log("gh") != "" {
		t.Fatalf("gh ran without a token: %q", h.log("gh"))
	}
}

func TestGhWrapperDoesNotCallItselfThroughALink(t *testing.T) {
	h := newWrapperHost(t)
	// Installed as a symlink to the script, with no other gh on PATH but the wrapper.
	target := filepath.Join(h.real, "gh-wrapper")
	os.Rename(filepath.Join(h.bin, "gh"), target)
	os.Symlink(target, filepath.Join(h.bin, "gh"))
	os.Remove(filepath.Join(h.real, "gh"))
	if code, errb := h.run(nil, "pr", "list"); code != 127 || !strings.Contains(errb, "no gh on PATH") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
}

func TestGhWrapperExplainsProjectCannotRunAsApp(t *testing.T) {
	h := newWrapperHost(t)
	code, errb := h.run(nil, "project", "view", "1", "--owner", "acme")
	if code != 1 {
		t.Fatalf("code %d, want 1; stderr %q", code, errb)
	}
	for _, want := range []string{
		"gh project",
		"GitHub App",
		"user-owned projects",
		"scope: project",
		"hyp board",
	} {
		if !strings.Contains(errb, want) {
			t.Errorf("stderr %q missing %q", errb, want)
		}
	}
	if strings.Contains(errb, "gh auth token") {
		t.Errorf("stderr %q points at a gh login", errb)
	}
	if h.log("hyp") != "" {
		t.Errorf("hyp was called: %q", h.log("hyp"))
	}
	if h.log("gh") != "" {
		t.Errorf("real gh was called: %q", h.log("gh"))
	}
}

func TestGhWrapperExplainsOtherUserOnlyCommandsCannotRunAsApp(t *testing.T) {
	h := newWrapperHost(t)
	for _, args := range [][]string{
		{"gist", "list"},
		{"codespace", "list"},
		{"ssh-key", "list"},
		{"gpg-key", "list"},
		{"org", "list"},
		{"status"},
	} {
		code, errb := h.run(nil, args...)
		if code != 1 {
			t.Errorf("%v: code %d, want 1; stderr %q", args, code, errb)
		}
		if !strings.Contains(errb, "GitHub App") || !strings.Contains(errb, "gh "+args[0]) {
			t.Errorf("%v: stderr %q missing the explanation", args, errb)
		}
		if strings.Contains(errb, "gh auth token") {
			t.Errorf("%v: stderr %q points at a gh login", args, errb)
		}
		if h.log("hyp") != "" {
			t.Errorf("%v: hyp was called: %q", args, h.log("hyp"))
		}
		if h.log("gh") != "" {
			t.Errorf("%v: real gh was called: %q", args, h.log("gh"))
		}
	}
}

func TestGhWrapperAllowsUserOnlyCommandsWithTokenOrHelp(t *testing.T) {
	h := newWrapperHost(t)
	for _, tc := range []struct {
		name string
		env  []string
		args []string
	}{
		{"GH_TOKEN project", []string{"GH_TOKEN=theirs"}, []string{"project", "view", "1"}},
		{"GITHUB_TOKEN project", []string{"GITHUB_TOKEN=theirs"}, []string{"project", "view", "1"}},
		{"GH_TOKEN gist", []string{"GH_TOKEN=theirs"}, []string{"gist", "list"}},
		{"project --help", nil, []string{"project", "--help"}},
		{"project view -h", nil, []string{"project", "view", "-h"}},
	} {
		code, errb := h.run(tc.env, tc.args...)
		if code != 0 {
			t.Fatalf("%s: code %d, stderr %q", tc.name, code, errb)
		}
		if h.log("hyp") != "" {
			t.Errorf("%s: hyp was called: %q", tc.name, h.log("hyp"))
		}
		want := "args=" + strings.Join(tc.args, " ")
		if !strings.HasSuffix(h.log("gh"), want) {
			t.Errorf("%s: real gh ran as %q, want suffix %q", tc.name, h.log("gh"), want)
		}
	}
}

// A pull request is opened and updated by `hyp push` and merged by the owner: the wrapper's
// token cannot do either, so it says what to run instead of letting GitHub answer 403, which
// tempts an agent to look for another credential.
func TestGhWrapperRefusesPullRequestWritesWithTheRightCommand(t *testing.T) {
	h := newWrapperHost(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"pr", "create", "--fill"}, "hyp push"},
		{[]string{"pr", "edit", "12", "--title", "x"}, "hyp push"},
		{[]string{"-R", "acme/widgets", "pr", "create"}, "hyp push"},
		{[]string{"pr", "merge", "12"}, "owner"},
	} {
		code, errb := h.run(nil, tc.args...)
		if code != 1 {
			t.Errorf("%v: code %d, want 1; stderr %q", tc.args, code, errb)
		}
		if !strings.Contains(errb, tc.want) {
			t.Errorf("%v: stderr %q missing %q", tc.args, errb, tc.want)
		}
		if strings.Contains(errb, "gh auth token") {
			t.Errorf("%v: stderr %q points at a gh login", tc.args, errb)
		}
		if h.log("hyp") != "" || h.log("gh") != "" {
			t.Errorf("%v: ran hyp %q or gh %q", tc.args, h.log("hyp"), h.log("gh"))
		}
	}
	// Reads, help, and a run with its own token still pass.
	for _, tc := range []struct {
		env  []string
		args []string
	}{
		{nil, []string{"pr", "view", "12"}},
		{nil, []string{"pr", "create", "--help"}},
		{[]string{"GH_TOKEN=theirs"}, []string{"pr", "create", "--fill"}},
	} {
		if code, errb := h.run(tc.env, tc.args...); code != 0 {
			t.Errorf("%v: code %d, stderr %q", tc.args, code, errb)
		}
	}
}
