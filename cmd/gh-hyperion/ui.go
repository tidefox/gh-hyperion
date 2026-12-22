package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/mattn/go-isatty"

	"github.com/tidefox/gh-hyperion/internal/tui"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
	"github.com/tidefox/gh-hyperion/internal/view"
)

const uiUsage = `  gh-hyperion ui [-C dir] [--plain] [--theme name]
      Opens the terminal UI (docs/adr/0027-terminal-ui.md): the items that need you, the working
      ones and the Ready ones, read from the state directory the foreman writes, with a sidebar
      for the one selected. A lane shows its latest line and the lines its commits change; it
      says new until you open it (kept in ui-seen-<project>.json in the config directory).
      Space peeks. Up and down (or k and j) or a click select, Enter or a click on a group folds it, Tab shows
      the sidebar on a narrow terminal, q or Ctrl+C quits. Enter on an item in a lane (or a second
      click on it) shows the lane's work as a conversation: v sets the detail, Enter or a click
      opens a command's output or the rest of an edit's diff, Esc goes back. d shows the lane's
      committed changes against its base, read-only. Ctrl+P lists the operator's acts
      (halt, resume, hold, release, stop, say, override, pace) for the selected item: each shows
      its hyp command, runs it on y and shows the answer. p shows the pacing panel: each pool's
      readings, mode and target, and a replay from pace simulate; m or a click picks a mode, left
      and right the target, d how long, Enter shows the hyp pace command to confirm. In Rex, c
      opens the conductor (claude running /hyp) in a pane beside the UI, or focuses it, and a
      also types the selected item into it without submitting. The UI makes no GitHub call and
      changes nothing in the project itself. The marks are Nerd Font glyphs; --plain, HYP_UI_GLYPHS=plain, or a
      terminal that has no such font (TERM=linux or dumb) uses ASCII. The colours are mixed from
      the ones the terminal reports when asked at start (docs/ui-design.md), or are the 16 ANSI
      ones when it does not answer; --theme tidefox-blue uses that theme instead, and NO_COLOR
      draws marks and bold only. Exit 0 on quit, 1 on an error, 2 on bad usage.`

func uiCmd(args []string, stdout, stderr io.Writer) int {
	var dir, theme string
	var plain bool
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.BoolVar(&plain, "plain", false, "draw with ASCII marks, not Nerd Font glyphs")
	fs.StringVar(&theme, "theme", "", "a built-in theme ("+strings.Join(tui.ThemeNames(), ", ")+"), not the terminal's colours")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+uiUsage)
		return 2
	}
	glyphs := tui.GlyphsFor(plain, nil)
	th := tui.NewTheme(glyphs)
	th.Auto = true
	if theme != "" {
		named, err := tui.NamedTheme(theme, glyphs)
		if err != nil {
			fmt.Fprintln(stderr, "ui:", err)
			return 2
		}
		th = named
	}
	if !isatty.IsTerminal(os.Stdout.Fd()) || !isatty.IsTerminal(os.Stdin.Fd()) {
		fmt.Fprintln(stderr, "ui: needs a terminal (hyp brief and hyp status print for a pipe)")
		return 1
	}
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "ui:", err)
		return 1
	}
	vo := view.Options{Project: a.Project.Name}
	cfgDir, err := configDir()
	if err == nil {
		if cfg, err := quota.LoadConfig(cfgDir); err == nil {
			vo.Usage = cfg
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	o := tui.Options{Dir: dir, Source: view.NewLoader(vo), Lanes: tui.LaneLogs(vo.Root, vo.Project), Theme: th, ConfigDir: cfgDir, Pace: tui.PaceReader(vo.Root, cfgDir)}
	if err := tui.Run(ctx, o, os.Stdin, stdout); err != nil {
		fmt.Fprintln(stderr, "ui:", err)
		return 1
	}
	return 0
}
