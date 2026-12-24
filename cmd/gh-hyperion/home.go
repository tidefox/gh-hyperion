package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/trust"
)

const homeUsage = `  gh-hyperion home move [--dry-run]
      Moves this host's settings, credentials and state from the old XDG config and state
      directories into ~/.hyperion (or HYPERION_HOME). Only files hyp reads are moved; others
      stay. File modes are kept and nothing is overwritten. It refuses, naming them, while any
      project on the host has a foreman running, a lane in flight, or a claim, plan or
      conversation turn under way. One that fails part way can be run again. Close any open
      hyp ui first. --dry-run lists each step and changes nothing. No file's content is
      printed. Exit 1 when it refuses, fails or leaves two differing copies.`

// homeCmd is `hyp home`.
func homeCmd(args []string, stdout, stderr io.Writer) int {
	usage := func() int {
		fmt.Fprintln(stderr, "usage:\n"+homeUsage)
		return 2
	}
	if len(args) == 0 || args[0] != "move" {
		return usage()
	}
	flags := flag.NewFlagSet("home move", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dry := flags.Bool("dry-run", false, "list each step and change nothing")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return usage()
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "home move:", err)
		return 1
	}
	m, err := home.This().PlanMove()
	if err != nil {
		return fail(err)
	}
	conflicts := 0
	for _, s := range m.Steps {
		if s.Kind == home.StepConflict {
			conflicts++
		}
		if *dry || s.Kind == home.StepConflict || s.Kind == home.StepStays {
			fmt.Fprintln(stdout, stepLine(s, *dry))
		}
	}
	if m.Pending() {
		release, busy, checkouts, err := quietHost(m, !*dry)
		if err != nil {
			return fail(err)
		}
		defer release()
		// The home must not be in a checkout, where its credentials could be committed.
		if _, err := home.Dir(append(checkouts, hereCheckouts()...)...); err != nil {
			return fail(err)
		}
		if len(busy) > 0 {
			return fail(fmt.Errorf("nothing was moved; stop the foremen (hyp foreman stop) and finish the lanes (hyp lane done) first:\n  %s",
				strings.Join(busy, "\n  ")))
		}
	}
	if !*dry {
		if err := m.Apply(func(s home.Step) { fmt.Fprintln(stdout, stepLine(s, false)) }); err != nil {
			return fail(fmt.Errorf("stopped part way; what was not moved is still read from where it is, so fix this and run it again: %w", err))
		}
	}
	switch {
	case conflicts > 0:
		return fail(fmt.Errorf("%d left in two differing copies (listed above)", conflicts))
	case !m.Pending():
		fmt.Fprintln(stdout, "nothing to move")
	}
	return 0
}

// stepLine says what a step does, or did.
func stepLine(s home.Step, dry bool) string {
	verb := func(done, would string) string {
		if dry {
			return "would " + would
		}
		return done
	}
	switch s.Kind {
	case home.StepMove:
		return fmt.Sprintf("%s  %s -> %s", verb("moved", "move"), s.From, s.To)
	case home.StepRemove:
		return fmt.Sprintf("%s  %s (%s is the same)", verb("removed", "remove"), s.From, s.To)
	case home.StepConflict:
		return fmt.Sprintf("conflict  %s and %s: %s", s.From, s.To, s.Why)
	}
	return fmt.Sprintf("stays  %s: %s", s.From, s.Why)
}

// hereCheckouts is the checkout and worktrees of the project the command is run in, if any.
func hereCheckouts() []string {
	path, err := adapter.Find(".")
	if err != nil {
		return nil
	}
	repo, err := trust.Find(context.Background(), filepath.Dir(path))
	if err != nil {
		return []string{filepath.Dir(path)}
	}
	return append(repo.Checkouts, filepath.Dir(path))
}

// quietHost says what keeps the host from being moved, across every project with state in the
// old directory or the home's, and names the directories their foremen ran in. With hold it
// takes each project's foreman and claim locks, which release frees, so that none starts
// during the move; without it nothing is created.
func quietHost(m home.Move, hold bool) (release func(), busy, dirs []string, err error) {
	var held []func()
	release = func() {
		for _, r := range held {
			r()
		}
	}
	old, err := home.This().OldStateDir()
	if err != nil {
		return release, nil, nil, err
	}
	roots := []string{old}
	if to := filepath.Join(m.Home, "state"); !sameDir(old, to) {
		roots = append(roots, to)
	}
	for _, root := range roots {
		projects, err := os.ReadDir(root)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			release()
			return func() {}, nil, nil, err
		}
		jr := &journal.Journal{Root: root}
		for _, p := range projects {
			if !p.IsDir() {
				continue
			}
			name := p.Name()
			// take says whether another holds the lock at path, and keeps it when this
			// move now does.
			take := func(path string, create bool) (bool, error) {
				if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) && !(create && hold) {
					return false, nil
				}
				r, ok, err := lane.TryLock(path)
				if err != nil || !ok {
					return !ok && err == nil, err
				}
				if hold {
					held = append(held, r)
				} else {
					r()
				}
				return false, nil
			}
			runLock := filepath.Join(root, name, foreman.ForemanItem+foreman.RunLockExt)
			var info foreman.RunInfo
			running := false
			if _, err := os.Stat(runLock); err == nil {
				if info, running, err = foreman.ReadRun(jr, name); err != nil {
					release()
					return func() {}, nil, nil, fmt.Errorf("%s: %w", name, err)
				}
				if info.Dir != "" {
					dirs = append(dirs, info.Dir)
				}
			}
			if !running {
				running, err = take(runLock, true)
			}
			if running {
				busy = append(busy, fmt.Sprintf("%s: a foreman is running (pid %d, in %s)", name, info.PID, info.Dir))
			}
			for _, l := range []struct {
				path, what string
				create     bool
			}{
				{filepath.Join(root, name, "claim.lock"), "a claim or plan is running", true},
				{filepath.Join(root, name, "conductor", "turn.lock"), "a conversation turn is running", false},
			} {
				if err != nil {
					break
				}
				var taken bool
				if taken, err = take(l.path, l.create); taken {
					busy = append(busy, name+": "+l.what)
				}
			}
			if err != nil {
				release()
				return func() {}, nil, nil, fmt.Errorf("%s: cannot tell whether it is busy: %w", name, err)
			}
			// Read after the locks: a claim that was finishing has written its record by now.
			files, err := os.ReadDir(filepath.Join(root, name))
			if err != nil {
				release()
				return func() {}, nil, nil, err
			}
			for _, f := range files {
				if item, ok := strings.CutSuffix(f.Name(), lanerec.StateExt); ok {
					what := item
					if i, err := lanerec.ReadState(jr, name, item); err == nil {
						what = fmt.Sprintf("%s (%s, lane %s)", item, i.Ref, i.Lane)
					}
					busy = append(busy, fmt.Sprintf("%s: lane in flight: %s", name, what))
				}
			}
		}
	}
	slices.Sort(busy)
	return release, slices.Compact(busy), dirs, nil
}

func sameDir(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// doctorHome says when an old directory is still in use. It never fails: an old location works.
func doctorHome(stdout io.Writer) {
	m, err := home.This().PlanMove()
	if err != nil {
		fmt.Fprintf(stdout, "info  cannot tell whether an old location is in use: %v\n", err)
		return
	}
	if !m.InUse() {
		return
	}
	var old []string
	for _, s := range m.Steps {
		if !s.InUse {
			continue
		}
		dir := s.From
		if s.To != filepath.Join(m.Home, "state") {
			dir = filepath.Dir(s.From)
		}
		if !slices.Contains(old, dir) {
			old = append(old, dir)
		}
	}
	fmt.Fprintf(stdout, "info  the old location is still in use: %s (hyp home move --dry-run lists what would move to %s)\n",
		strings.Join(old, ", "), m.Home)
}
