// Package sandbox builds the bwrap command a lane's turn runs in
// (docs/adr/0038-lanes-sandboxed-with-bubblewrap.md). The sandbox starts from an empty
// filesystem: only what a Spec names, and the system directories, is in it.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/home"
)

// Bubblewrap is the value of the host overlay's host.sandbox.
const Bubblewrap = "bubblewrap"

// Env is set to Bubblewrap inside every sandbox, so that a check which needs something a
// sandbox never shows (scripts/scrub.sh and the deny list) can tell where it runs.
const Env = "HYPERION_SANDBOX"

// Spec is what one sandbox shows. Every path is absolute; an empty one is left out. Each is
// refused when it would show a secret, and one that is not there is an error.
type Spec struct {
	// Read and write.
	LaneDir   string   // the working directory inside
	ConfigDir string   // the lane's CLAUDE_CONFIG_DIR
	Caches    []string // the lane's own build caches
	// Pins are directories inside LaneDir that are mounts of their own, so that the lane
	// cannot rename one away and put another in its place.
	Pins []string

	// Read only.
	Locked []string // files and directories inside LaneDir
	Socket string   // the directory of the runner's socket; a socket there can be connected to

	Claude, Hyp string   // the binaries
	Settings    string   // the lane's settings file
	Objects     string   // the main checkout's .git/objects
	Root        string   // the main checkout, only for a command that names {root}
	Extra       []string // the host overlay's host.sandbox_read_only

	// Env is set inside, over the variables kept from the host (envAllow).
	Env map[string]string

	// Limits is what the sandbox may use. Command has the kernel refuse processes past a
	// ceiling; whoever runs the command holds the limits with Watch.
	Limits Limits
}

// systemDirs are the system directories and toolchains every sandbox reads. One that the host
// does not have is left out.
var systemDirs = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32", "/etc", "/opt", "/nix/store"}

// envAllow are the variables kept from the host; nothing else of its environment is inside.
var envAllow = []string{"PATH", "LANG", "LANGUAGE", "LC_ALL", "LC_CTYPE", "TERM", "TZ", "USER", "LOGNAME", "SHELL"}

// ulimitScript sets the process limit $1, soft and hard, and runs the rest. A host whose own
// limit is lower keeps it. dash calls the limit -p, other shells -u.
const ulimitScript = `ulimit -u "$1" 2>/dev/null || ulimit -p "$1" 2>/dev/null; shift; exec "$@"`

// mount is one thing put at dest.
type mount struct {
	dest string
	args []string
}

type builder struct {
	mounts []mount
	// bound are the directories and files of the host that are bound, as named inside.
	bound []string
	// links are second names for bound paths, added where no bind already shows them.
	links []mount
}

func (b *builder) bind(flag, src, dest string) {
	b.mounts = append(b.mounts, mount{dest, []string{flag, src, dest}})
	b.bound = append(b.bound, dest)
}

func (b *builder) link(target, dest string) {
	b.links = append(b.links, mount{dest, []string{"--symlink", target, dest}})
}

// Args is bwrap's arguments for s on h, up to the command to run.
func Args(h home.Host, s Spec) ([]string, error) {
	all, err := secrets(h)
	if err != nil {
		return nil, err
	}
	user, err := h.UserHome()
	if err != nil {
		return nil, err
	}
	if s.LaneDir == "" {
		return nil, errors.New("sandbox: no lane directory")
	}
	var writable []string
	for _, p := range slices.Concat([]string{s.LaneDir, s.ConfigDir}, s.Caches, s.Pins) {
		if p != "" {
			writable = append(writable, filepath.Clean(p))
		}
	}

	b := &builder{}
	b.mounts = append(b.mounts,
		mount{"/proc", []string{"--proc", "/proc"}},
		mount{"/dev", []string{"--dev", "/dev"}},
		mount{"/tmp", []string{"--tmpfs", "/tmp"}},
		mount{resolved(user), []string{"--tmpfs", resolved(user)}},
	)
	if resolved(user) != filepath.Clean(user) {
		b.link(resolved(user), filepath.Clean(user))
	}
	if err := b.system(all); err != nil {
		return nil, err
	}

	// add binds one path of the Spec: the file or directory it resolves to, at that place,
	// with the path as named linked to it.
	add := func(flag, path string, own bool) error {
		if path == "" {
			return nil
		}
		if err := check(all, path, own); err != nil {
			return fmt.Errorf("sandbox: %w", err)
		}
		path = filepath.Clean(path)
		fi, err := os.Lstat(path)
		if err != nil {
			return fmt.Errorf("sandbox: %w", err)
		}
		if flag == "--bind" && fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("sandbox: %q is a symlink, and a writable path must not be one", path)
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return fmt.Errorf("sandbox: %w", err)
		}
		// Inside a directory the lane writes, a link is the lane's to choose: following it
		// would show whatever the lane pointed it at.
		for _, w := range writable {
			if w == path || !within(w, path) {
				continue
			}
			rel, err := filepath.Rel(w, path)
			if err != nil || filepath.Join(resolved(w), rel) != real {
				return fmt.Errorf("sandbox: %q goes through a symlink inside %q, which the lane writes", path, w)
			}
		}
		b.bind(flag, real, real)
		if real != path {
			b.link(real, path)
		}
		return nil
	}
	// Read only comes last, so that it wins over a writable bind of the same path.
	for _, p := range writable {
		if err := add("--bind", p, true); err != nil {
			return nil, err
		}
	}
	for _, p := range append([]string{s.Claude, s.Hyp, s.Settings, s.Objects, s.Socket}, s.Locked...) {
		if err := add("--ro-bind", p, true); err != nil {
			return nil, err
		}
	}
	for _, p := range append([]string{s.Root}, s.Extra...) {
		if err := add("--ro-bind", p, false); err != nil {
			return nil, err
		}
	}

	for _, l := range b.links {
		// A bind over the name's parent already shows the host's own link.
		if !slices.ContainsFunc(b.bound, func(d string) bool { return within(d, l.dest) }) &&
			!slices.ContainsFunc(b.mounts, func(m mount) bool { return m.dest == l.dest }) {
			b.mounts = append(b.mounts, l)
		}
	}
	// A parent is mounted before what is inside it, so that no mount hides an earlier one.
	sort.SliceStable(b.mounts, func(i, j int) bool { return depth(b.mounts[i].dest) < depth(b.mounts[j].dest) })

	// The user namespace is what the kernel counts a sandbox's processes by (ADR 0042).
	args := []string{"--unshare-user", "--unshare-pid", "--unshare-ipc", "--new-session", "--die-with-parent", "--cap-drop", "ALL"}
	for _, m := range b.mounts {
		args = append(args, m.args...)
	}
	return append(args, "--chdir", resolved(s.LaneDir)), nil
}

// system adds the system directories, and the file resolv.conf links to when that is outside
// them.
func (b *builder) system(all []secret) error {
	for _, d := range systemDirs {
		fi, err := os.Lstat(d)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("sandbox: %w", err)
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(d)
			if err != nil {
				return fmt.Errorf("sandbox: %w", err)
			}
			b.mounts = append(b.mounts, mount{d, []string{"--symlink", target, d}})
			continue
		}
		if err := check(all, d, false); err != nil {
			return fmt.Errorf("sandbox: the system directory %w", err)
		}
		b.bind("--ro-bind", d, d)
	}
	// The one file of /run a sandbox may see: without it no name resolves on a host whose
	// resolver keeps it there.
	const conf = "/etc/resolv.conf"
	if real, err := filepath.EvalSymlinks(conf); err == nil && within("/run", real) {
		if fi, err := os.Stat(real); err == nil && fi.Mode().IsRegular() {
			b.mounts = append(b.mounts, mount{real, []string{"--ro-bind", real, real}})
		}
	}
	return nil
}

func depth(path string) int { return strings.Count(filepath.Clean(path), string(filepath.Separator)) }

// environ is the environment inside.
func environ(h home.Host, s Spec) ([]string, error) {
	user, err := h.UserHome()
	if err != nil {
		return nil, err
	}
	env := map[string]string{"HOME": user}
	for _, k := range envAllow {
		if v := h.Getenv(k); v != "" {
			env[k] = v
		}
	}
	if s.ConfigDir != "" {
		env["CLAUDE_CONFIG_DIR"] = s.ConfigDir
	}
	for k, v := range s.Env {
		env[k] = v
	}
	// Last, so that a Spec cannot unsay it.
	env[Env] = Bubblewrap
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out, nil
}

// Command is argv run in the sandbox s describes. The environment is given to bwrap itself,
// never on its command line, which other users of the host can read. It is an error where
// there is no bwrap: nothing runs unsandboxed instead.
func Command(ctx context.Context, s Spec, argv ...string) (*exec.Cmd, error) {
	if len(argv) == 0 {
		return nil, errors.New("sandbox: no command")
	}
	bwrap, err := find()
	if err != nil {
		return nil, err
	}
	h := home.This()
	args, err := Args(h, s)
	if err != nil {
		return nil, err
	}
	env, err := environ(h, s)
	if err != nil {
		return nil, err
	}
	if countsPerNamespace() {
		// Set inside, where the count is this sandbox's alone.
		argv = append([]string{"/bin/sh", "-c", ulimitScript, "hyp-limits", strconv.Itoa(s.Limits.Resolve().ceiling())}, argv...)
	}
	cmd := exec.CommandContext(ctx, bwrap, append(append(args, "--"), argv...)...)
	cmd.Env = env
	cmd.WaitDelay = 10 * time.Second
	return cmd, nil
}

func find() (string, error) {
	if runtime.GOOS != "linux" {
		return "", fmt.Errorf("sandbox: bubblewrap runs on Linux only, not %s", runtime.GOOS)
	}
	p, err := exec.LookPath("bwrap")
	if err != nil {
		return "", errors.New("sandbox: bwrap is not on PATH")
	}
	return p, nil
}

// Trial runs a command that does nothing in the sandbox s describes, and returns the version
// bwrap names itself by.
func Trial(ctx context.Context, s Spec) (string, error) {
	bwrap, err := find()
	if err != nil {
		return "", err
	}
	v, err := exec.CommandContext(ctx, bwrap, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("sandbox: bwrap --version: %w", err)
	}
	cmd, err := Command(ctx, s, "true")
	if err != nil {
		return "", err
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("sandbox: the trial run failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(v)), nil
}
