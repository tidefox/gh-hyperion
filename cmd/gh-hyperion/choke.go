package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const chokeUsage = `  gh-hyperion choke [-C dir] (--screen-hash h | --screen file|- | --pane exited|missing) [--pane alive|exited|missing] [--frozen-minutes n] [--json] <item>
      What a lane is doing, from outside: working, turn-ended, choked, stale, permission-prompt,
      parked or operator. It compares the lane's last heartbeat with the pane. The pane is given
      as a hash (--screen-hash) or as its text (--screen, a file or - for standard input; hyp
      hashes it, and also reads the end of it for a permission prompt or idle prompt, for a
      harness with no hooks). The last hash and since when it has not changed are kept beside
      the journal as <item>.choke, so call it once per look. turn-ended: the Stop hook ran after
      the lane's latest claim or wake, (for a harness with no Stop hook) the pane has stayed at
      its idle prompt since the latest claim or wake and the worktree is clean, or the turn's
      commits are already pushed. choked: the
      heartbeat and the screen were both still for --frozen-minutes (default 10), or a verify
      ran past deadlines.lane_turn_minutes. stale: the pane is gone or exited, or both heartbeat
      and the last screen sample are older than --frozen-minutes. permission-prompt: a
      permission_prompt notification, or a still screen that asks for a yes. <item> is a board
      item ID. Exit 0 with the answer, 1 on an error, 2 on bad usage.`

func chokeCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var dir, hash, screen, pane string
	var frozen int
	var asJSON bool
	fs := flag.NewFlagSet("choke", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&hash, "screen-hash", "", "a hash of the lane's pane")
	fs.StringVar(&screen, "screen", "", "the lane's pane: a file, or - for standard input")
	fs.StringVar(&pane, "pane", "", "alive, exited or missing: the state of the lane's pane")
	fs.IntVar(&frozen, "frozen-minutes", int(foreman.DefaultFrozen/time.Minute), "how long heartbeat and screen may both be still")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	paneValid := pane == "" || pane == foreman.PaneAlive || pane == foreman.PaneExited || pane == foreman.PaneMissing
	paneGone := pane == foreman.PaneExited || pane == foreman.PaneMissing
	bothScreens := hash != "" && screen != ""
	noScreen := hash == "" && screen == ""
	if err != nil || len(rest) != 1 || !paneValid || bothScreens || (noScreen && !paneGone) || frozen < 1 {
		fmt.Fprintln(stderr, "usage:\n"+chokeUsage)
		return 2
	}
	var text string
	if screen != "" {
		src := stdin
		if screen != "-" {
			f, err := os.Open(screen)
			if err != nil {
				fmt.Fprintln(stderr, "choke:", err)
				return 1
			}
			defer f.Close()
			src = f
		}
		b, err := io.ReadAll(io.LimitReader(src, maxScreen))
		if err != nil {
			fmt.Fprintln(stderr, "choke:", err)
			return 1
		}
		text = string(b)
		hash = foreman.HashScreen(text)
	}
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "choke:", err)
		return 1
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "choke:", err)
		return 1
	}
	got, err := detectChoke(jr, a.Project.Name, rest[0], hash, text, pane, time.Duration(frozen)*time.Minute,
		time.Duration(a.Deadlines.LaneTurnMinutes)*time.Minute+2*time.Minute, clock())
	if err != nil {
		fmt.Fprintln(stderr, "choke:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "choke", got)
	}
	fmt.Fprintln(stdout, got.State)
	return 0
}

// detectChoke reads the lane's heartbeat and journal, records (or reads) the screen's hash,
// and classifies the lane.
func detectChoke(jr *journal.Journal, project, item, hash, text, pane string, frozen, turnLimit time.Duration, now time.Time) (foreman.Choke, error) {
	entries, err := jr.Read(project, item)
	if err != nil {
		return foreman.Choke{}, err
	}
	var beat *hook.Beat
	switch b, err := hook.ReadBeat(jr, project, item); {
	case err == nil:
		beat = &b
	case !errors.Is(err, fs.ErrNotExist):
		return foreman.Choke{}, err
	}
	p, err := jr.File(project, item, ".choke")
	if err != nil {
		return foreman.Choke{}, err
	}
	var scr foreman.Screen
	if hash != "" {
		if scr, err = foreman.ObserveScreen(p, hash, now); err != nil {
			return foreman.Choke{}, err
		}
	} else {
		if scr, err = foreman.ReadScreen(p); err != nil {
			return foreman.Choke{}, err
		}
	}
	var harness, worktree string
	if claim, open := openClaim(entries); open {
		switch rec, err := lanerec.ReadState(jr, project, item); {
		case err == nil:
			harness, worktree = rec.Harness, rec.Worktree
		case errors.Is(err, lanerec.ErrNoState):
			harness, _ = claim.Fields["harness"].(string)
			worktree, _ = claim.Fields["worktree"].(string)
		default:
			return foreman.Choke{}, err
		}
	}
	idleMarker := lane.IdleMarker(harness)
	var cleanWorktree bool
	if idleMarker != "" && text != "" && worktree != "" && foreman.AtIdlePrompt(text, idleMarker) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		out, err := lane.Git(ctx, worktree, "status", "--porcelain")
		cleanWorktree = err == nil && out == ""
	}
	return foreman.Detect(foreman.ChokeInput{
		Beat:          beat,
		Entries:       entries,
		Screen:        scr,
		Text:          text,
		IdleMarker:    idleMarker,
		CleanWorktree: cleanWorktree,
		Pane:          pane,
		Now:           now,
		Frozen:        frozen,
		TurnLimit:     turnLimit,
	}), nil
}
