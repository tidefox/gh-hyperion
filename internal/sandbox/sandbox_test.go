package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/sandbox/sandboxtest"
)

// fakeHost is a made-up user home with every secret in it, and a lane of acme-widgets.
type fakeHost struct {
	dir, user string
	secrets   []string
	spec      Spec
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
}

// newFakeHost builds it under /var/tmp, not /tmp: the sandbox has a /tmp of its own, which
// would hide the secrets whatever else it did.
func newFakeHost(t *testing.T) fakeHost {
	t.Helper()
	dir, err := os.MkdirTemp("/var/tmp", "hyp-sandbox-*")
	if err != nil {
		sandboxtest.Skipf(t, "no /var/tmp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	f := fakeHost{dir: dir, user: filepath.Join(dir, "home")}
	t.Setenv("HOME", f.user)
	for _, k := range []string{"HYPERION_HOME", "HYPERION_APP_KEY", "XDG_CONFIG_HOME", "XDG_STATE_HOME",
		"XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR", "SSH_AUTH_SOCK", "GH_CONFIG_DIR", "DOCKER_HOST"} {
		t.Setenv(k, "")
	}
	for _, p := range []string{
		".hyperion/app.pem", ".hyperion/board-token", ".hyperion/claude-oauth-token",
		".hyperion/state/acme-widgets/journal.jsonl", ".hyperion/lanes/acme-widgets/other.claude/x",
		".config/hyperion/app.pem", ".local/state/hyperion/acme-widgets/journal.jsonl",
		".ssh/id_ed25519", ".config/gh/hosts.yml", ".git-credentials", ".claude/.credentials.json",
		".local/share/keyrings/login.keyring",
	} {
		full := filepath.Join(f.user, filepath.FromSlash(p))
		write(t, full, "secret")
		f.secrets = append(f.secrets, full)
	}
	f.spec = Spec{
		LaneDir:   filepath.Join(dir, "acme-widgets-lane"),
		ConfigDir: filepath.Join(f.user, ".hyperion", "lanes", "acme-widgets", "one.claude"),
		Caches:    []string{filepath.Join(dir, "cache")},
		Objects:   filepath.Join(dir, "acme-widgets", ".git", "objects"),
		Extra:     []string{filepath.Join(f.user, "toolchain")},
	}
	write(t, filepath.Join(f.spec.LaneDir, "file"), "lane")
	write(t, filepath.Join(f.spec.ConfigDir, "file"), "config")
	write(t, filepath.Join(f.spec.Caches[0], "file"), "cache")
	write(t, filepath.Join(f.spec.Objects, "file"), "objects")
	write(t, filepath.Join(f.spec.Extra[0], "file"), "toolchain")
	return f
}

// triple is whether args hold flag src dest in a row.
func triple(args []string, flag, src, dest string) bool {
	for i := 0; i+2 < len(args); i++ {
		if args[i] == flag && args[i+1] == src && args[i+2] == dest {
			return true
		}
	}
	return false
}

func TestArgsBindTheListsAndNothingElse(t *testing.T) {
	f := newFakeHost(t)
	args, err := Args(home.This(), f.spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{f.spec.LaneDir, f.spec.ConfigDir, f.spec.Caches[0]} {
		if !triple(args, "--bind", p, p) {
			t.Errorf("%s is not writable: %q", p, args)
		}
	}
	for _, p := range []string{f.spec.Objects, f.spec.Extra[0]} {
		if !triple(args, "--ro-bind", p, p) {
			t.Errorf("%s is not read only: %q", p, args)
		}
	}
	for _, p := range []string{f.user, filepath.Join(f.user, ".hyperion"), "/run", filepath.Join(f.dir, "acme-widgets")} {
		if triple(args, "--bind", p, p) || triple(args, "--ro-bind", p, p) {
			t.Errorf("%s is bound", p)
		}
	}
	for _, want := range []string{"--unshare-pid", "--new-session", "--die-with-parent"} {
		if !slices.Contains(args, want) {
			t.Errorf("no %s", want)
		}
	}
	// The private home is mounted before what is bound inside it.
	home, tool := slices.Index(args, f.user), slices.Index(args, f.spec.Extra[0])
	if home < 1 || args[home-1] != "--tmpfs" || home > tool {
		t.Errorf("the private home does not come first: %q", args)
	}
}

func TestArgsRefuseAPathThatHoldsASecret(t *testing.T) {
	f := newFakeHost(t)
	link := filepath.Join(f.dir, "link")
	symlink(t, filepath.Join(f.user, ".ssh"), link)
	// A key linked from elsewhere takes its directory with it.
	write(t, filepath.Join(f.dir, "keys", "id"), "secret")
	symlink(t, filepath.Join(f.dir, "keys", "id"), filepath.Join(f.user, ".ssh", "id_linked"))

	bad := []string{
		"/", "/run", "/proc", "/tmp", "relative",
		f.dir, f.user, link, filepath.Join(f.dir, "keys"),
		filepath.Join(f.user, ".hyperion"), filepath.Join(f.user, ".hyperion", "lanes"), f.spec.ConfigDir,
		filepath.Join(f.user, ".config"), filepath.Join(f.user, ".local"),
	}
	bad = append(bad, f.secrets...)
	for _, p := range bad {
		if err := CheckPath(home.This(), p); err == nil {
			t.Errorf("%s is not refused", p)
		}
	}
	for _, p := range []string{f.spec.Extra[0], filepath.Join(f.user, ".local", "bin"), filepath.Join(f.user, "go")} {
		if err := CheckPath(home.This(), p); err != nil {
			t.Errorf("%s is refused: %v", p, err)
		}
	}
	for name, spec := range map[string]Spec{
		"extra":      {LaneDir: f.spec.LaneDir, Extra: []string{link}},
		"root":       {LaneDir: f.spec.LaneDir, Root: f.user},
		"lane dir":   {LaneDir: f.user},
		"cache":      {LaneDir: f.spec.LaneDir, Caches: []string{filepath.Join(f.user, ".ssh")}},
		"all lanes":  {LaneDir: f.spec.LaneDir, ConfigDir: filepath.Join(f.user, ".hyperion", "lanes", "acme-widgets")},
		"not there":  {LaneDir: f.spec.LaneDir, Extra: []string{filepath.Join(f.dir, "none")}},
		"no lanedir": {},
	} {
		if _, err := Args(home.This(), spec); err == nil {
			t.Errorf("%s: not refused", name)
		}
	}
}

func TestArgsRefuseALinkTheLaneMade(t *testing.T) {
	f := newFakeHost(t)
	link := filepath.Join(f.spec.LaneDir, "cache")
	symlink(t, f.dir+"/cache", link)
	spec := f.spec
	spec.Caches = []string{link}
	if _, err := Args(home.This(), spec); err == nil {
		t.Error("a writable symlink is not refused")
	}
	spec = f.spec
	spec.Settings = filepath.Join(link, "file")
	if _, err := Args(home.This(), spec); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("a path through the lane's link is not refused: %v", err)
	}
}

func TestEnvironIsBuiltFromTheAllowList(t *testing.T) {
	f := newFakeHost(t)
	t.Setenv("GH_TOKEN", "secret")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent")
	t.Setenv("LANG", "C.UTF-8")
	env, err := environ(home.This(), Spec{ConfigDir: "/c", Env: map[string]string{"GOCACHE": "/g"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"HOME=" + f.user, "LANG=C.UTF-8", "CLAUDE_CONFIG_DIR=/c", "GOCACHE=/g"} {
		if !slices.Contains(env, want) {
			t.Errorf("no %s in %q", want, env)
		}
	}
	for _, e := range env {
		if strings.HasPrefix(e, "GH_TOKEN=") || strings.HasPrefix(e, "SSH_AUTH_SOCK=") {
			t.Errorf("%s is kept", e)
		}
	}
}

// real skips a test on a host that cannot run bwrap, and says why.
func real(t *testing.T) fakeHost {
	t.Helper()
	f := newFakeHost(t)
	if _, err := Trial(context.Background(), f.spec); err != nil {
		sandboxtest.Skipf(t, "skipped, no working bwrap on this host, so the sandbox is NOT tested here: %v", err)
	}
	return f
}

func inside(t *testing.T, s Spec, script string, args ...string) (string, error) {
	t.Helper()
	cmd, err := Command(context.Background(), s, append([]string{"sh", "-c", script, "sh"}, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestBwrapCannotReadTheSecrets(t *testing.T) {
	f := real(t)
	// What the lane is given can be read, so a failure below is not the sandbox failing whole.
	for _, p := range []string{f.spec.LaneDir, f.spec.ConfigDir, f.spec.Caches[0], f.spec.Objects, f.spec.Extra[0]} {
		if out, err := inside(t, f.spec, `cat "$1"`, filepath.Join(p, "file")); err != nil {
			t.Fatalf("%s cannot be read: %v: %s", p, err, out)
		}
	}
	for _, p := range f.secrets {
		if out, err := inside(t, f.spec, `cat "$1"`, p); err == nil || strings.Contains(out, "secret\n") || out == "secret" {
			t.Errorf("%s was read: %q", p, out)
		}
	}
	link := filepath.Join(f.spec.LaneDir, "key")
	symlink(t, f.secrets[0], link)
	if out, err := inside(t, f.spec, `cat "$1"`, link); err == nil {
		t.Errorf("the App key was read through a link: %q", out)
	}
	if out, err := inside(t, f.spec, `ls -A /run`); err == nil && strings.TrimSpace(out) != "" {
		// Only the resolver's file may be there.
		if conf, e := filepath.EvalSymlinks("/etc/resolv.conf"); e != nil || !within("/run", conf) {
			t.Errorf("/run holds %q", out)
		}
	}
}

func TestBwrapWritesOnlyWhatTheLaneOwns(t *testing.T) {
	f := real(t)
	for _, p := range []string{f.spec.LaneDir, f.spec.ConfigDir, f.spec.Caches[0], "/tmp", f.user} {
		if out, err := inside(t, f.spec, `echo x > "$1"/new`, p); err != nil {
			t.Errorf("%s is not writable: %v: %s", p, err, out)
		}
	}
	for _, p := range []string{f.spec.Objects, f.spec.Extra[0], "/usr", "/etc"} {
		if _, err := inside(t, f.spec, `echo x > "$1"/new`, p); err == nil {
			t.Errorf("%s is writable", p)
		}
	}
	// The private home is thrown away.
	if _, err := os.Stat(filepath.Join(f.user, "new")); err == nil {
		t.Error("a write to the private home reached the host")
	}
}

func TestBwrapKeepsTheHostsEnvironmentAndProcessesOut(t *testing.T) {
	f := real(t)
	t.Setenv("GH_TOKEN", "leaked")
	// The test binary runs outside, so no process inside is named for it. The brackets keep
	// the pattern from matching the command lines that hold it.
	out, err := inside(t, f.spec, `env; cat /proc/[0-9]*/cmdline 2>/dev/null | grep -aq 'sandbox[.]test' && echo host-process`)
	if strings.Contains(out, "leaked") || strings.Contains(out, "host-process\n") {
		t.Errorf("%v: %q", err, out)
	}
	// A process left behind dies with the turn, so it never writes.
	if out, err := inside(t, f.spec, `(sleep 1; echo late > late) >/dev/null 2>&1 &`); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if out, err := inside(t, f.spec, `sleep 2; test ! -e late`); err != nil {
		t.Errorf("a process outlived its sandbox: %v: %s", err, out)
	}
}
