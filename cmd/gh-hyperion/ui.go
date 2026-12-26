package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mattn/go-isatty"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/conductor"
	"github.com/tidefox/gh-hyperion/internal/driver"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/tui"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
	"github.com/tidefox/gh-hyperion/internal/view"
)

const uiUsage = `  gh-hyperion ui [-C dir] [--plain] [--theme name]
      Opens the terminal UI (docs/adr/0027-terminal-ui.md): the items that need you, the working
      ones and the Ready ones, read from the state directory the foreman writes, with a sidebar
      for the one selected. A repository is asked about once before it opens: the folder, board
      and commands of .hyperion.toml are shown, and only y is a yes, kept in trust.json in
      ~/.hyperion (or HYPERION_HOME). A lane shows its latest line and the lines its commits change; it
      says new until you open it (kept in ui-seen-<project>.json in the config directory).
      Space peeks. Up and down (or k and j) or a click select, Enter or a click on a group folds it, Tab shows
      the sidebar on a narrow terminal, q or Ctrl+C quits. Enter on an item in a lane (or a second
      click on it) shows the lane's work as a conversation: v sets the detail, Enter or a click
      opens a command's output or the rest of an edit's diff, Esc goes back. d shows the lane's
      committed changes against its base, read-only. Ctrl+P lists the operator's acts
      (halt, resume, hold, release, stop, say, override, pace) for the selected item: each shows
      its hyp command, runs it on y and shows the answer. p shows the pacing panel: each pool's
      readings, mode and target, and a replay from pace simulate, and under them what every
      provider has left (as bare 'hyp usage'); m or a click picks a mode, left
      and right the target, d how long, Enter shows the hyp pace command to confirm. With [lab]
      conversation = true the list starts with the Conductor, your own Claude Code in the main
      checkout, which reads and proposes only: c opens it, Enter sends and Ctrl+J starts a
      line. A proposal is a card with its hyp board apply
      command: in the empty box y runs it, e asks for another and n drops it, each once Enter
      follows; any other key makes the letter text. With the card focused (Enter on an empty
      box, or a click) the letter alone does. o opens the conversation in Claude Code itself, in place of the
      UI until you close it.
      The Settings view (,) lists the host's settings and the project's policy, with a search
      box (/). Enter on a setting of the host's shows its hyp settings set command and y runs it;
      policy is read only.
      A lane's conversation then has a text box: m or a click writes a note, Enter shows its
      hyp lane say command and y runs it.
      The UI makes no GitHub call and changes nothing in the project itself. The marks are Nerd
      Font glyphs; --plain, HYP_UI_GLYPHS=plain, or a
      terminal that has no such font (TERM=linux or dumb) uses ASCII. The colours are mixed from
      the ones the terminal reports when asked at start (docs/ui-design.md), or are the 16 ANSI
      ones when it does not answer; --theme tidefox-blue uses that theme instead, and NO_COLOR
      draws marks and bold only. The map moves while lanes work; HYP_UI_MOTION=off stops it.
      Exit 0 on quit, 1 on an error, 2 on bad usage.`

// The UI's ties to the terminal and the screen; tests replace them.
var (
	uiTerminal = func() bool { return isatty.IsTerminal(os.Stdout.Fd()) && isatty.IsTerminal(os.Stdin.Fd()) }
	runUI      = tui.Run
)

func uiCmd(args []string, stdout, stderr io.Writer) int {
	return openUI(args, "", false, stdout, stderr)
}

// foremanRestarter is tui.Restarter for the UI that a bare hyp opened (ADR 0037). It starts a
// foreman as that hyp did (ensureForeman): for the model, effort and width the environment
// comes first, then hyp settings, then the last run, then the defaults, and the planner stays
// off if it was. It also keeps the last run's limits (limitArgs, ADR 0039) and its interval
// (modeArgs), and not --attended.
type foremanRestarter struct {
	dir  string
	from int64 // how much of foreman.out there was before the last restart
}

// run is the record of the last run, whether one holds the lock, and the project's state
// directory.
func (r *foremanRestarter) run() (info foreman.RunInfo, held bool, state string, err error) {
	_, name, jr, err := foremanProject(r.dir)
	if err != nil {
		return info, false, "", err
	}
	info, held, err = foreman.ReadRun(jr, name)
	return info, held, filepath.Join(jr.Root, name), err
}

func (r *foremanRestarter) Restart() error {
	info, held, state, err := r.run()
	if err != nil {
		return err
	}
	// Looked at again: it may have been started or stopped since the screen's state was read.
	if held || info.Since.IsZero() || !info.Stopped.IsZero() {
		return tui.ErrNotRestarted
	}
	end := info.Until
	if end.IsZero() { // an older hyp's lock: its log names the end time
		end = runEndTime(filepath.Join(state, "foreman.log"), info.Since)
	}
	if !end.IsZero() && !clock().Before(end) {
		return fmt.Errorf("%w: its end time, %s, has passed", tui.ErrNotRestarted, end.Format(time.RFC3339))
	}
	r.from = 0
	if st, err := os.Stat(filepath.Join(state, foremanOutFile)); err == nil {
		r.from = st.Size()
	}
	if err := ensureForeman(r.dir, append(limitArgs(info, end), modeArgs(info)...)...); err != nil {
		return err
	}
	if info.Attended {
		// In the log, which the screen's foreman panel shows beside the new run.
		log := &foremanLog{out: io.Discard}
		log.open(state)
		log.line("restarted without a stop: --attended was dropped, so no claim takes a human-gated item")
		if log.file != nil {
			log.file.Close()
		}
	}
	return nil
}

// Why is the crash the foreman wrote to standard error, else the error it logged, else the
// last thing it wrote there.
func (r *foremanRestarter) Why() string {
	info, _, state, err := r.run()
	if err != nil {
		return err.Error()
	}
	var crash, last, logged string
	out := filepath.Join(state, foremanOutFile)
	if b, err := os.ReadFile(out); err == nil && int64(len(b)) > r.from {
		for _, l := range strings.Split(string(b[r.from:]), "\n") {
			if strings.HasPrefix(l, "panic:") || strings.HasPrefix(l, "fatal error:") {
				crash = l
			}
			if strings.TrimSpace(l) != "" && !strings.HasPrefix(l, "\t") {
				last = l
			}
		}
	}
	for _, msg := range runLog(filepath.Join(state, "foreman.log"), info.Since) {
		if strings.HasPrefix(msg, "error: ") {
			logged = msg
		}
	}
	why := cmp.Or(crash, logged, last)
	if why == "" {
		return "it left no error, so it may have been killed"
	}
	return why + " (see " + out + " and foreman.log)"
}

// runLog is the messages the run that started at since wrote to the log at path.
func runLog(path string, since time.Time) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		stamp, msg, ok := strings.Cut(l, " foreman: ")
		at, err := time.Parse(time.RFC3339, stamp)
		if ok && err == nil && !at.Before(since.Truncate(time.Second)) {
			out = append(out, msg)
		}
	}
	return out
}

// runEndTime is the end time the run's start line names (foreman.Claiming.Start); zero when it
// had none or logged no start.
func runEndTime(path string, since time.Time) time.Time {
	for _, msg := range runLog(path, since) {
		if !strings.HasPrefix(msg, "started: ") {
			continue
		}
		_, rest, ok := strings.Cut(msg, ", until ")
		if !ok {
			break
		}
		stamp, _, _ := strings.Cut(rest, " ")
		end, err := time.Parse(time.RFC3339, stamp)
		if err != nil {
			break
		}
		return end
	}
	return time.Time{}
}

// openUI is hyp ui. startFailed is why a foreman could not be started before it, or "". With
// restart, a foreman that ends without a stop is started again.
func openUI(args []string, startFailed string, restart bool, stdout, stderr io.Writer) int {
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
	if !uiTerminal() {
		fmt.Fprintln(stderr, "ui: needs a terminal (hyp brief and hyp status print for a pipe)")
		return 1
	}
	a, adapterPath, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "ui:", err)
		return 1
	}
	if !trusted(a, adapterPath, stdout, stderr) {
		return 1
	}
	vo := uiViewOptions(a, filepath.Dir(adapterPath))
	cfgDir, err := quota.DefaultConfigDir()
	if err == nil {
		if cfg, err := quota.LoadConfig(cfgDir); err == nil {
			vo.Usage = cfg
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// What the operator has opened is kept in a file of its own, found like any other.
	var seenDir string
	if p, err := home.ConfigFile(tui.SeenFile(vo.Project)); err == nil {
		seenDir = filepath.Dir(p)
	}
	o := tui.Options{Dir: dir, Source: view.NewLoader(vo), Lanes: tui.LaneLogs(vo.Root, vo.Project), Theme: th, ConfigDir: seenDir, Pace: tui.PaceReader(vo.Root, cfgDir),
		Providers: tui.ProviderReader(vo.Root, cfgDir),
		Settings:  uiSettings(dir),
		Slots:     a.Project.MaxLanes, Verify: vo.Verify, StartFailed: startFailed, Version: buildVersion()}
	if restart {
		o.Restart = &foremanRestarter{dir: dir}
	}
	if a.Lab.Conversation {
		talk := openTalker(ctx, dir, filepath.Dir(adapterPath), stderr)
		// A turn runs in its own process group: quitting must not leave it behind.
		defer talk.close()
		o.Talk = talk
	}
	if err := runUI(ctx, o, os.Stdin, stdout); err != nil {
		fmt.Fprintln(stderr, "ui:", err)
		return 1
	}
	return 0
}

// uiViewOptions is what the UI builds its view from, for the project whose main checkout is root.
func uiViewOptions(a *adapter.Adapter, root string) view.Options {
	o := view.Options{Project: a.Project.Name}
	if cmd, err := adapter.ExpandRoot(a.Commands.Verify, root); err == nil { // else the lane's hook says so
		o.Verify = cmd
	}
	return o
}

// talker is internal/conductor as the UI reaches it (tui.Talker). err is why there is no
// conductor to reach, which the UI then shows.
type talker struct {
	c    *conductor.Conductor
	err  error
	root string // the main checkout

	ctx    context.Context
	cancel context.CancelFunc
	turns  sync.WaitGroup
}

func openTalker(ctx context.Context, dir, root string, stderr io.Writer) *talker {
	t := &talker{root: root}
	t.ctx, t.cancel = context.WithCancel(ctx)
	if abs, err := filepath.Abs(root); err == nil {
		t.root = abs
	}
	self, err := os.Executable()
	if err != nil {
		t.err = fmt.Errorf("cannot find the hyp binary: %w", err)
		return t
	}
	if t.c, t.err = conductor.Open(ctx, conductor.Config{Dir: dir, Hyp: self}); t.err == nil {
		for _, w := range t.c.Warnings {
			fmt.Fprintln(stderr, "ui: conductor:", w)
		}
	}
	return t
}

func (t *talker) close() {
	t.cancel()
	t.turns.Wait()
}

func (t *talker) Conversations() ([]tui.TalkRef, error) {
	if t.err != nil {
		return nil, t.err
	}
	all, err := t.c.Conversations()
	out := make([]tui.TalkRef, len(all))
	for i, c := range all {
		out[i] = tui.TalkRef{ID: c.ID, Title: c.Title, Updated: c.Updated}
	}
	return out, err
}

func (t *talker) Turn(session, message string, on func(driver.StreamEvent)) (tui.TalkResult, error) {
	if t.err != nil {
		return tui.TalkResult{}, t.err
	}
	t.turns.Add(1)
	defer t.turns.Done()
	res, err := t.c.Run(t.ctx, conductor.Turn{Message: message, Session: session, OnEvent: on})
	out := tui.TalkResult{Session: res.Session, Model: res.Model, CostUSD: res.CostUSD, ContextTokens: res.ContextTokens,
		ContextWindow: res.ContextWindow, Refused: res.Refused}
	for _, p := range res.Proposals {
		shown, perr := shownProposal(p)
		if perr != nil {
			out.Refused = append(out.Refused, perr.Error())
			continue
		}
		out.Proposals = append(out.Proposals, shown)
	}
	return out, err
}

func shownProposal(p conductor.Proposal) (tui.TalkProposal, error) {
	set, err := os.ReadFile(p.Path)
	if err != nil {
		return tui.TalkProposal{}, err
	}
	return tui.TalkProposal{ID: p.ID, Path: p.Path, Set: set, Diff: p.Diff,
		Command: p.Command, CommandLine: p.CommandLine()}, nil
}

func (t *talker) Stop() {
	if t.c != nil {
		t.c.Stop()
	}
}

func (t *talker) Recheck(p tui.TalkProposal) (tui.TalkProposal, bool, error) {
	if t.err != nil {
		return tui.TalkProposal{}, false, t.err
	}
	now, same, err := t.c.Recheck(t.ctx, conductor.Proposal{ID: p.ID, Path: p.Path})
	if err != nil {
		return tui.TalkProposal{}, false, err
	}
	shown, err := shownProposal(now)
	return shown, same && err == nil, err
}

func (t *talker) Harness(session string) ([]string, string) {
	return []string{driver.Claude{}.Binary(), "--resume", session}, t.root
}
