package lane

// What a sandbox shows of a lane (docs/adr/0038-lanes-sandboxed-with-bubblewrap.md): the turn
// runs in one, and each run of verify, pre_pr or cleanup in another of its own.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/sandbox"
)

// ErrNotClone is a lane that has no sandbox: its directory is a linked worktree, or a clone
// made before clones could be shown to a sandbox.
var ErrNotClone = errors.New("the lane was claimed before this host could sandbox it: stop it (hyp lane stop) and claim again")

// Box is what a host that sandboxes its lanes gives their turns and commands.
type Box struct {
	ReadOnly []string // the host overlay's host.sandbox_read_only
	Verify   string   // the adapter's commands.verify, as written
	Worktree string   // the worktree template in force, "" for none
	// Limits is what each sandbox of a lane may use: the host overlay's (ADR 0042).
	Limits sandbox.Limits
}

// CheckExtra refuses the host's extra paths when one would show the main checkout at root, a
// directory of a lane other than the one at own ("" for none), or the folder new lanes are put
// in: a mount of that shows lanes claimed after it was made.
func (b Box) CheckExtra(root, own string) error {
	if len(b.ReadOnly) == 0 {
		return nil
	}
	work := []sandbox.Work{{Path: root, What: "the project's main checkout"}}
	if b.Worktree != "" {
		// What comes before the template's first placeholder names no one lane.
		fixed, _, _ := strings.Cut(WorktreePath(root, b.Worktree, "{type}", "{slug}"), "{")
		work = append(work, sandbox.Work{Path: filepath.Dir(fixed), What: "the folder lanes are put in", HoldOnly: true})
	}
	lanes, err := laneDirs()
	if err != nil {
		return fmt.Errorf("sandbox: cannot tell where the other lanes are: %w", err)
	}
	for _, dir := range lanes {
		if own == "" || filepath.Clean(dir) != filepath.Clean(own) {
			work = append(work, sandbox.Work{Path: dir, What: "another lane's directory"})
		}
	}
	if err := sandbox.CheckApart(b.ReadOnly, work); err != nil {
		return fmt.Errorf("sandbox: host.sandbox_read_only: %w", err)
	}
	return nil
}

// laneDirs are the directories of the lanes of every project, as the records in the state
// directory have them. A record that cannot be read is an error: its lane would go unguarded.
func laneDirs() ([]string, error) {
	jr, err := journal.New("")
	if err != nil {
		return nil, err
	}
	projects, err := os.ReadDir(jr.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(jr.Root, p.Name()))
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			item, ok := strings.CutSuffix(f.Name(), lanerec.StateExt)
			if !ok || f.IsDir() {
				continue
			}
			rec, err := lanerec.ReadState(jr, p.Name(), item)
			if errors.Is(err, lanerec.ErrNoState) {
				continue // finished since the directory was listed
			}
			if err != nil {
				return nil, err
			}
			if filepath.IsAbs(rec.Worktree) {
				out = append(out, rec.Worktree)
			}
		}
	}
	return out, nil
}

// rootFor is the main checkout where the command, as the adapter writes it, names it, else "".
func rootFor(written, root string) string {
	if strings.Contains(written, "{root}") {
		return root
	}
	return ""
}

func objectsOf(ctx context.Context, root string) (string, error) {
	common, err := Repo{Dir: root}.commonDir(ctx)
	if err != nil {
		return "", err
	}
	return filepath.Join(common, "objects"), nil
}

// hypFor is hyp at path as a sandbox is to show it: under the name `hyp` when that is on PATH
// and is the same binary, so that the lane finds it by name and by path.
func hypFor(path string) string {
	named, err := exec.LookPath("hyp")
	if err != nil || !filepath.IsAbs(named) {
		return path
	}
	a, aerr := os.Stat(named)
	b, berr := os.Stat(path)
	if aerr != nil || berr != nil || !os.SameFile(a, b) {
		return path
	}
	return named
}

// lane is what all of rec's sandboxes show: its own repository, with what could point git or
// run a command elsewhere read only, and the objects it borrows.
func (b Box) lane(ctx context.Context, rec Info) (sandbox.Spec, error) {
	var none sandbox.Spec
	git := filepath.Join(rec.Worktree, ".git")
	if _, err := os.Lstat(filepath.Join(git, "commondir")); !IsClone(rec.Worktree) || err != nil {
		return none, ErrNotClone
	}
	if err := b.CheckExtra(rec.Root, rec.Worktree); err != nil {
		return none, err
	}
	objects, err := objectsOf(ctx, rec.Root)
	if err != nil {
		return none, err
	}
	s := sandbox.Spec{
		LaneDir: rec.Worktree,
		// Each directory above a locked file, or the lane could move it aside whole.
		Pins:    []string{git, filepath.Join(git, "objects"), filepath.Join(git, "objects", "info")},
		Locked:  []string{filepath.Join(git, "config"), filepath.Join(git, "hooks"), filepath.Join(git, "commondir"), filepath.Join(git, "objects", "info", "alternates")},
		Objects: objects,
		Extra:   b.ReadOnly,
		Limits:  b.Limits,
	}
	if len(rec.Launch.Argv) > 0 {
		s.Hyp = hypFor(rec.Launch.Argv[0])
	}
	return s, nil
}

// turnSpec is the sandbox of a turn of rec, which runs the binary claude.
func (b Box) turnSpec(ctx context.Context, rec Info, claude string) (sandbox.Spec, error) {
	s, err := b.lane(ctx, rec)
	if err != nil {
		return s, err
	}
	s.ConfigDir, s.Claude = rec.ConfigDir, claude
	return s, nil
}

// commandSpec is the sandbox of one of the project's commands, as the adapter writes it, with
// env set inside. It has no config directory, so nothing a turn wrote outside the lane's own
// directory is in it: its home and caches are new at every run.
func (b Box) commandSpec(ctx context.Context, rec Info, written string, env map[string]string) (sandbox.Spec, error) {
	s, err := b.lane(ctx, rec)
	s.Root, s.Env = rootFor(written, rec.Root), env
	return s, err
}

// TryCommand is why the command cannot run in a sandbox on rec's lane, or nil. It runs nothing
// of the lane, so that a sandbox that cannot be built is not taken for a failing command.
func (b Box) TryCommand(ctx context.Context, rec Info, written string, env map[string]string) error {
	s, err := b.commandSpec(ctx, rec, written, env)
	if err != nil {
		return err
	}
	_, err = sandbox.Trial(ctx, s)
	return err
}

// command is claude's turn of rec inside its sandbox. socket is the runner's, "" for none.
// cleanup removes what was written for the turn.
//
// The lane's settings are in the state directory, which no sandbox shows, so the turn gets a
// copy of its own beside the lane's config directory, where the lane cannot write.
func (b Box) command(ctx context.Context, rec Info, settings []byte, binary, socket, token, prompt string, resume bool) (*exec.Cmd, func(), error) {
	claude, err := exec.LookPath(binary)
	if err != nil {
		return nil, nil, err
	}
	spec, err := b.turnSpec(ctx, rec, claude)
	if err != nil {
		return nil, nil, err
	}
	rec.Settings = rec.ConfigDir + ".settings.json"
	if err := lanerec.WriteFilePrivate(rec.Settings, settings); err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.Remove(rec.Settings) }
	spec.Settings = rec.Settings
	spec.Env = map[string]string{}
	maps.Copy(spec.Env, rec.Launch.Env)
	spec.Env[ClaudeTokenEnv] = token
	// The private home is thrown away with the turn; this stays for the lane's next one.
	spec.Env["XDG_CACHE_HOME"] = filepath.Join(rec.ConfigDir, "cache")
	for _, name := range LaunchDrop() {
		delete(spec.Env, name)
	}
	if socket != "" {
		spec.Socket = filepath.Dir(socket)
		spec.Env[hook.SocketEnv] = socket
	}
	cmd, err := sandbox.Command(ctx, spec, append([]string{claude}, headlessArgs(rec, prompt, resume)...)...)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	return cmd, cleanup, nil
}

// Trial is why a turn of rec, or its verify, cannot run in a sandbox, or nil.
func (b Box) Trial(ctx context.Context, rec Info, claude string) error {
	turn, err := b.turnSpec(ctx, rec, claude)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(rec.ConfigDir, 0o700); err != nil {
		return err
	}
	verify, err := b.commandSpec(ctx, rec, b.Verify, nil)
	if err != nil {
		return err
	}
	for _, s := range []sandbox.Spec{turn, verify} {
		if _, err := sandbox.Trial(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

// TrialHost is why no lane of the project at root could run in a sandbox, or nil: what a claim
// asks before there is a lane. hyp and claude are the binaries, "" when not known.
func (b Box) TrialHost(ctx context.Context, root, hyp, claude string) error {
	// A lane's own files are kept from a sandbox anywhere else in Hyperion's state.
	lanes, err := home.LanesDir()
	if err != nil {
		return err
	}
	if lanes == "" {
		return errors.New("sandbox: a sandboxed lane needs Hyperion's home, which this host does not use yet: run hyp home move")
	}
	if err := b.CheckExtra(root, ""); err != nil {
		return err
	}
	objects, err := objectsOf(ctx, root)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "hyp-claim-sandbox-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	_, err = sandbox.Trial(ctx, sandbox.Spec{
		LaneDir: tmp, Objects: objects, Extra: b.ReadOnly, Root: rootFor(b.Verify, root), Hyp: hyp, Claude: claude,
	})
	return err
}

// Runner runs rec's verify command: CommandRunner for commands.verify.
func (b Box) Runner(rec Info) hook.Runner { return b.CommandRunner(rec, b.Verify, nil) }

// CommandRunner runs a command of the project on rec's lane in a sandbox of its own, whose
// caches and home are thrown away with it: nothing the lane wrote outside its directory reaches
// the command. written is the command as the adapter has it; the one the runner is given has
// {root} expanded. It runs in the lane's directory, whatever directory the runner is given.
func (b Box) CommandRunner(rec Info, written string, env map[string]string) hook.Runner {
	return func(ctx context.Context, _, command string, timeout time.Duration) (string, int, bool) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		spec, err := b.commandSpec(ctx, rec, written, env)
		if err != nil {
			return err.Error(), -1, false
		}
		cmd, err := sandbox.Command(ctx, spec, "sh", "-c", command)
		if err != nil {
			return err.Error(), -1, false
		}
		out := &lastWrites{max: 1 << 20}
		cmd.Stdout, cmd.Stderr = out, out
		cmd.WaitDelay = afterExitDelay
		ownTree(cmd)
		limit := ""
		if err = cmd.Start(); err == nil {
			stop := sandbox.Watch(cmd.Process.Pid, b.Limits)
			err = cmd.Wait()
			limit = stop()
		}
		var exit *exec.ExitError
		switch {
		case limit != "":
			return sandbox.LimitOutput(string(out.buf), limit), -1, false
		case err == nil:
			return string(out.buf), 0, false
		case ctx.Err() != nil:
			return string(out.buf), -1, errors.Is(ctx.Err(), context.DeadlineExceeded)
		case errors.As(err, &exit):
			return string(out.buf), exit.ExitCode(), false
		}
		return fmt.Sprintf("%s\n%v", out.buf, err), -1, false
	}
}
