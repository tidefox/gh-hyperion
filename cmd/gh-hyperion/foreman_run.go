package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/settings"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

const (
	turnPoll    = 2 * time.Second
	minInterval = 5  // seconds
	defInterval = 60 // seconds, without --interval
	opTimeout   = 10 * time.Minute
	longTimeout = 125 * time.Minute // a review; the least a push or rebase gets (longLimit)
	planTimeout = 8 * time.Minute   // over the planner's own 3 minutes plus the board writes
	stopRun     = "foreman_run"     // can-claim's stopped_by while `hyp foreman run` holds the project
)

// The loop's ties to the clock and to processes; tests replace them.
var (
	foremanSleep = func(ctx context.Context, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}
	foremanHyp    = execHyp
	foremanReopen = func(dir, item, prompt string, fresh bool) error {
		_, err := doLaneReopen(dir, item, prompt, fresh)
		return err
	}
	foremanFetch = doFetch // what hyp fetch does before its --ff
	foremanClaim = doClaim
	foremanStart = func(jr *journal.Journal, info lane.Info) error {
		_, err := startRunner(jr, info, "", nil)
		return err
	}
)

// hypLimit is how long the hyp command may run.
func hypLimit(command string) time.Duration {
	switch command {
	case "push", "rebase", "reviewer":
		return longTimeout
	case "plan":
		return planTimeout
	}
	return opTimeout
}

// longLimit is how long a push or rebase of a's project may run: longer than every wait and
// check either may do within its own limits, so only one that hangs is ended.
func longLimit(a *adapter.Adapter) time.Duration {
	// A rebase does the most, so its own limit covers a push too. It must reach that limit
	// first, with time left to put the branch back.
	return max(longTimeout, rebaseLimit(a)+5*time.Minute)
}

// longLimitKey is the context key under which the foreman hands execHyp the longLimit.
type longLimitKey struct{}

// withLongLimit is ctx with the longLimit of the project at root, if argv is a push or a
// rebase. It is read for each, as the command reads the adapter; one that does not load
// leaves longTimeout, and the command fails on it at once.
func withLongLimit(ctx context.Context, root string, argv []string) context.Context {
	if argv[0] != "push" && argv[0] != "rebase" {
		return ctx
	}
	a, _, err := loadProject(root)
	if err != nil {
		return ctx
	}
	return context.WithValue(ctx, longLimitKey{}, longLimit(a))
}

// execHyp runs this binary as a process group of its own, so that an interrupt or a time limit
// ends it with all it started: push and plan end their own commands when asked to. A headless
// runner leaves that group (it is a session of its own), so no lane is touched. A command that
// fails still returns what it printed.
func execHyp(ctx context.Context, argv []string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	limit := hypLimit(argv[0])
	if d, ok := ctx.Value(longLimitKey{}).(time.Duration); ok {
		limit = d
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, argv...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	if ctx.Err() != nil && cmd.Process != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // what did not end when asked
	}
	switch {
	case err == nil:
		return out.String(), nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", fmt.Errorf("timed out after %s", limit)
	}
	return out.String(), opError(err, errb.String(), out.String())
}

// opError is what a failed command said: standard error, else standard output, else err.
func opError(err error, stderr, stdout string) error {
	for _, s := range []string{stderr, stdout} {
		if s = strings.TrimSpace(s); s != "" {
			return errors.New(s)
		}
	}
	return err
}

// foremanLog writes a line to standard output and to foreman.log. A file that cannot be
// written is said once and never stops the foreman.
type foremanLog struct {
	mu   sync.Mutex // the loop and the CI poll beside it both log
	out  io.Writer
	file *os.File
}

// Each line of a message of several starts with the entry's time and mark, for whoever filters
// the log; those after the first are indented, so that none is read as an entry of its own.
func (l *foremanLog) line(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.write(s)
}

func (l *foremanLog) write(s string) {
	mark := clock().UTC().Format("2006-01-02T15:04:05Z") + " foreman: "
	line := mark + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n"+mark+"  ")
	fmt.Fprintln(l.out, line)
	if l.file == nil {
		return
	}
	if _, err := fmt.Fprintln(l.file, line); err != nil {
		l.file.Close()
		l.file = nil
		l.write("cannot write foreman.log (" + err.Error() + "); logging to standard output only")
	}
}

func (l *foremanLog) open(dir string) {
	err := os.MkdirAll(dir, 0o700)
	if err == nil {
		l.file, err = os.OpenFile(filepath.Join(dir, "foreman.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	}
	if err != nil {
		l.file = nil
		l.line("cannot write foreman.log (" + err.Error() + "); logging to standard output only")
	}
}

// runFlags are the flags of hyp foreman run, which hyp foreman start takes too.
type runFlags struct {
	dir, untilStr, forStr           string
	interval, maxClaims             int
	once, dry, logfile, claim, plan bool
	o                               claimOpts
}

// parseRunFlags parses args; on bad usage it prints why and says false.
func parseRunFlags(args []string, stderr io.Writer) (*flag.FlagSet, *runFlags, bool) {
	r := &runFlags{}
	fs := flag.NewFlagSet("foreman run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&r.dir, "C", ".", "a directory in the project")
	fs.IntVar(&r.interval, "interval", defInterval, "seconds between ticks")
	fs.IntVar(&r.o.maxLanes, "max-lanes", 0, "effective lane width (1 to project.max_lanes; default $HYPERION_MAX_LANES, then project.max_lanes)")
	fs.BoolVar(&r.claim, "claim", true, "claim from Ready while a lane slot is free")
	fs.IntVar(&r.maxClaims, "max-claims", 0, "at most this many claims in this run")
	fs.StringVar(&r.untilStr, "until", "", "end time for claiming in this run (RFC 3339, YYYY-MM-DDTHH:MM, or HH:MM)")
	fs.StringVar(&r.forStr, "for", "", "claiming window from the start (for example 12h); not with --until")
	fs.BoolVar(&r.o.attended, "attended", false, "let a claim take a human-gated item")
	fs.StringVar(&r.o.model, "model", "", "the model for every claim (default $HYPERION_MODEL; auto routes by item)")
	fs.StringVar(&r.o.effort, "effort", "", "the Claude Code effort level for every claim (default $HYPERION_EFFORT)")
	fs.BoolVar(&r.plan, "plan", true, "run hyp plan beside the ticks")
	fs.BoolVar(&r.once, "once", false, "run one tick and stop")
	fs.BoolVar(&r.dry, "dry", false, "print what each tick would do and run nothing")
	fs.BoolVar(&r.logfile, "logfile", true, "also append the log to foreman.log in the state directory")
	usage := func() (*flag.FlagSet, *runFlags, bool) {
		fmt.Fprintln(stderr, "usage:\n"+foremanUsage)
		return nil, nil, false
	}
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || r.interval < minInterval || (r.untilStr != "" && r.forStr != "") {
		return usage()
	}
	var maxClaimsSet bool
	fs.Visit(func(f *flag.Flag) {
		r.o.maxLanesSet = r.o.maxLanesSet || f.Name == "max-lanes"
		maxClaimsSet = maxClaimsSet || f.Name == "max-claims"
	})
	if maxClaimsSet && r.maxClaims < 1 {
		return usage() // --claim=false is how to never claim
	}
	return fs, r, true
}

func foremanRunCmd(args []string, stdout, stderr io.Writer) int {
	fs, f, ok := parseRunFlags(args, stderr)
	if !ok {
		return 2
	}
	o, once, dry, claim := f.o, f.once, f.dry, f.claim
	interval, maxClaims := f.interval, f.maxClaims
	var until time.Time
	var err error
	switch {
	case f.untilStr != "":
		until, err = foreman.ParseUntil(f.untilStr, clock())
	case f.forStr != "":
		until, err = foreman.ParseFor(f.forStr, clock())
	}
	if err != nil {
		fmt.Fprintln(stderr, "foreman run:", err)
		return 2
	}
	// The flags a claim takes from the environment, as hyp claim does.
	claimDefaults(fs, &o, nil)
	fail := func(err error) int {
		fmt.Fprintln(stderr, "foreman run:", err)
		return 1
	}
	if err := lane.CheckEffort(o.effort); err != nil {
		return fail(err)
	}
	// Asked here alone, at the start: a running foreman is not stopped by it.
	if err := requireTrust(f.dir); err != nil {
		return fail(err)
	}
	a, adapterPath, err := loadProject(f.dir)
	if err != nil {
		return fail(err)
	}
	// The settings give what neither a flag nor the environment did (hyp settings). The lane
	// width and harness order they set are in the overlay, which the adapter carries.
	set, _, err := settings.ReadForeman(a.Project.Name)
	if err != nil {
		return fail(err)
	}
	if o.model == "" {
		o.model = set.Model
	}
	if o.effort == "" {
		o.effort = set.Effort
	}
	width, err := lane.ResolveHostMaxLanes(o.maxLanes, o.maxLanesSet, os.Getenv(lane.MaxLanesEnv), a.Host.Lanes, a.Project.MaxLanes)
	if err != nil {
		return fail(err)
	}
	root, err := filepath.Abs(filepath.Dir(adapterPath))
	if err != nil {
		return fail(err)
	}
	o.dir = root
	jr, err := journal.New("")
	if err != nil {
		return fail(err)
	}
	name := a.Project.Name
	// Listened for before the lock is taken: whoever sees it held may stop this foreman.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	info := foreman.RunInfo{PID: os.Getpid(), Since: clock().UTC(), Dir: root, Model: o.model, Effort: o.effort, MaxLanes: width.Value,
		Until: until, MaxClaims: maxClaims, ClaimOff: !claim, PlanOff: !f.plan, Attended: o.attended}
	if interval != defInterval {
		info.Interval = interval
	}
	// A dry run acts on nothing, so it may look beside a running foreman and holds nobody off.
	if !dry {
		release, err := foreman.HoldRun(jr, name, info)
		if err != nil {
			return fail(err)
		}
		defer release()
	}
	log := &foremanLog{out: stdout}
	if f.logfile {
		log.open(filepath.Join(jr.Root, name))
		defer func() {
			if log.file != nil {
				log.file.Close()
			}
		}()
	}

	run := &foremanClaims{root: root, project: name, jr: jr, opts: o, dry: dry, log: log.line, stderr: stderr}
	claiming := &foreman.Claiming{
		Off: !claim, Dry: dry, MaxClaims: maxClaims, Until: until, Now: clock, Log: log.line,
		Slots: run.slots, Prepare: run.prepare, Claim: run.claim,
	}
	if maxClaims > 0 {
		// The lock counts the claims, so that a restart knows how many are left.
		claiming.Claim = func(ctx context.Context) foreman.ClaimResult {
			r := run.claim(ctx)
			if r.Outcome == foreman.ClaimMade {
				info.Claims++
				if err := foreman.UpdateRun(jr, name, info); err != nil {
					log.line("cannot record the claim in the run lock: " + err.Error())
				}
			}
			return r
		}
	}
	claiming.Gate = func(ctx context.Context, claims int) (foreman.ClaimGate, error) {
		return run.gate(ctx, claiming.Budget(), true)
	}

	polls := newCIPolls(jr, name, time.Duration(interval)*time.Second, log.line)
	started := false
	boardLanes := 0
	loop := &foreman.Loop{
		Interval: time.Duration(interval) * time.Second, Poll: turnPoll, Once: once, Dry: dry,
		Now: clock, Sleep: foremanSleep, Log: log.line,
		Claim: claiming, Running: func() int { return boardLanes },
		Lanes: func(ctx context.Context) ([]foreman.LoopLane, error) {
			// An adapter merged for a newer hyp fails every read below: said once, not each tick.
			if started && claim {
				why := mainSkew(root)
				claiming.Adapter(why)
				if why != "" {
					polls.setLanes(nil) // no tick could act on what a poll sees
					return nil, foreman.ErrSkipTick
				}
			}
			ctx, cancel := context.WithTimeout(ctx, foremanWait)
			defer cancel()
			// The status read also leaves the board snapshot; a dry run writes nothing.
			rep, err := doStatus(ctx, root, o.maxLanes, o.maxLanesSet, true, !dry, stderr)
			if err != nil {
				return nil, err
			}
			boardLanes = len(rep.rows)
			lanes := loopLanes(jr, name, rep.rows, log.line)
			polls.setLanes(lanes)
			if !started {
				// The start says what holds the claims; the default branch is read before a claim.
				gate, err := run.gate(ctx, claiming.Budget(), false)
				if err != nil {
					return nil, fmt.Errorf("cannot check pause or budget: %w", err)
				}
				started = true
				line := fmt.Sprintf("started: %d lanes on the board, %d claimed on this host; interval %ds", len(rep.rows), len(lanes), interval)
				if dry {
					line += ", dry run"
				}
				if !claim {
					line += ", not claiming"
				}
				if o.maxLanesSet {
					line += fmt.Sprintf(", max %d lanes", o.maxLanes)
				}
				log.line(line + claiming.Start(gate, clock().Location()))
			}
			return lanes, nil
		},
		TurnRunning: func(item string) (bool, error) { return lane.TurnRunning(jr, name, item) },
		Plan: func(ctx context.Context, item string) (foreman.Step, error) {
			ctx, cancel := context.WithTimeout(ctx, foremanWait)
			defer cancel()
			return doTick(ctx, root, item, "", claiming.Budget(), stderr)
		},
		Hyp: func(ctx context.Context, argv []string) (string, error) {
			return foremanHyp(withLongLimit(ctx, root, argv), argv)
		},
		Start: func(ctx context.Context, argv []string) foreman.Proc {
			ctx = withLongLimit(ctx, root, argv)
			return foreman.Background(func() (string, error) { return foremanHyp(ctx, argv) })
		},
		Reopen: func(_ context.Context, item, prompt string, fresh bool) error {
			return foremanReopen(root, item, prompt, fresh)
		},
		StopTurn: func(item string) error {
			release, _, err := lane.StopTurn(jr, name, item)
			if err == nil {
				release()
			}
			return err
		},
	}
	if f.plan {
		holdFirstPlan(loop, jr, name, []string{"plan", "-C", root, "--json"})
	}
	stopPolls := func() {}
	if !once && !dry {
		loop.Changed = polls.Changed
		stopPolls = polls.start(ctx)
	}
	err = loop.Run(ctx)
	stopPolls()
	if err != nil {
		log.line("error: " + err.Error())
		return 1
	}
	// Interrupted, or done with --once: a stop. Anything else leaves the lock file saying none.
	if !dry {
		if err := foreman.MarkStopped(jr, name, info, clock().UTC()); err != nil {
			log.line("cannot record the stop: " + err.Error())
		}
	}
	if !once {
		log.line("stopped; lanes are untouched")
	}
	return 0
}

// mainSkew is why the adapter of root does not load for this binary, or "". Another failure
// to read it is not skew, and is left to whoever reads it next.
func mainSkew(root string) string {
	_, _, err := adapter.Load(root)
	var bad *adapter.Errors
	if !errors.As(err, &bad) {
		return ""
	}
	return strings.Join(strings.Fields(strings.ReplaceAll(bad.Error(), "\n", "; ")), " ")
}

// foremanClaims is what foreman.Claiming asks of the project.
type foremanClaims struct {
	root, project string
	jr            *journal.Journal
	opts          claimOpts
	dry           bool
	log           func(string)
	stderr        io.Writer
}

// slots is the free lane slots beside running lanes, and the key of the board snapshot's Ready
// items; without a snapshot a change of Ready is not seen.
func (f *foremanClaims) slots(running int) (int, string, error) {
	a, _, err := loadProject(f.root)
	if err != nil {
		return 0, "", err
	}
	width, err := lane.ResolveHostMaxLanes(f.opts.maxLanes, f.opts.maxLanesSet, os.Getenv(lane.MaxLanesEnv), a.Host.Lanes, a.Project.MaxLanes)
	if err != nil {
		return 0, "", err
	}
	ready := ""
	if snap, err := foreman.ReadSnapshot(f.jr, f.project); err == nil {
		ready = foreman.ReadyKey(snap)
	}
	return foreman.CheckStartClaim(foreman.StartClaimInput{Running: max(running, 0), MaxLanes: width.Value}).FreeSlots, ready, nil
}

// gate is what hyp foreman can-claim answers, without its refusal of a claim beside a running
// `foreman run`, which is this one. The default branch is read last, and only withBase: it is
// the one gate that costs a call to GitHub.
func (f *foremanClaims) gate(ctx context.Context, in foreman.ClaimGateInput, withBase bool) (foreman.ClaimGate, error) {
	var g foreman.ClaimGate
	a, _, err := loadProject(f.root)
	if err != nil {
		return g, err
	}
	if in.Paused, err = foreman.ReadPause(f.jr, f.project); err != nil {
		return g, err
	}
	if in.Halted, err = foreman.ReadHalt(f.jr, f.project); err != nil {
		return g, err
	}
	in.Now = clock()
	g.ClaimDecision = foreman.CheckClaim(in)
	switch p := g.Halted; {
	case p != nil:
		g.Key = p.Since.UTC().Format(time.RFC3339Nano) + "|" + p.Reason
	case g.Paused != nil:
		g.Key = g.Paused.Since.UTC().Format(time.RFC3339Nano) + "|" + g.Paused.Reason
	}
	if !g.Allow {
		return g, nil
	}
	ref, err := checkForemanQuota(f.jr, a, in.Now)
	if err != nil {
		return g, err
	}
	if ref != nil {
		g.Allow, g.StoppedBy, g.Reason = false, stopQuota, formatQuotaRefusal(ref.Check)
		g.Key = quotaKey(ref.Check)
		return g, nil
	}
	if !withBase {
		return g, nil
	}
	ctx, cancel := context.WithTimeout(ctx, baseWait)
	defer cancel()
	switch red, err := readBaseRed(ctx, f.root, in.Now, f.stderr); {
	case err != nil:
		g.BaseError = oneLine(err.Error(), 200)
	case red != nil:
		g.Allow, g.StoppedBy, g.Reason, g.Key = false, stopBaseRed, red.String(), red.SHA
	}
	return g, nil
}

// quotaKey is what makes a closed quota gate news: its use and pace drift, and are not.
func quotaKey(w quota.WindowCheck) string {
	state := "limit"
	switch {
	case w.Missing:
		state = "missing"
	case w.Stale:
		state = "stale"
	case w.Gate == gateParked:
		state = w.ResetsAt.UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf("%s|%s|%s|%s", w.Pool, w.Window, w.Gate, state)
}

// prepare holds a claim whose lane this foreman could not open, fetches and fast-forwards the
// default branch so that project.base and the adapter are current, and holds the claim when
// the main checkout cannot be moved (never reset or stashed) or its new adapter does not load.
// A fetch that fails is logged and the claim goes ahead from what the checkout has: a stale
// base costs a rebase, a skipped claim costs a lane.
func (f *foremanClaims) prepare(ctx context.Context) *foreman.ClaimHold {
	a, _, err := loadProject(f.root)
	if err == nil {
		if why := headlessRefusal(a); why != "" {
			return &foreman.ClaimHold{Kind: foreman.HoldLanes, Reason: why}
		}
	}
	// A lane that resolves a conflict is not overtaken by work that begins now (ADR 0041).
	now := clock()
	conflicts, err := foreman.ConflictLanes(f.jr, f.project, now)
	if err != nil {
		f.log("cannot look for lanes in a conflict: " + oneLine(err.Error(), 300))
	}
	if hold := foreman.ConflictClaimHold(conflicts, now); hold != nil {
		return hold
	}
	if f.dry {
		f.log("  would run: hyp fetch --ff (a dry run of the foreman fetches nothing)")
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	def, err := foremanFetch(ctx, f.root, io.Discard, f.stderr)
	if err == nil {
		_, err = fastForward(ctx, f.root, def)
	}
	var blocked *ffBlockedError
	switch {
	case errors.As(err, &blocked):
		return &foreman.ClaimHold{Kind: foreman.HoldCheckout, Reason: oneLine(blocked.Error(), 300)}
	case err != nil:
		f.log("fetch failed, claiming from the checkout as it is: " + oneLine(err.Error(), 300))
	}
	if why := mainSkew(f.root); why != "" {
		return &foreman.ClaimHold{Kind: foreman.HoldAdapter, Reason: why}
	}
	if why := f.contextHold(ctx, def); why != "" {
		return &foreman.ClaimHold{Kind: foreman.HoldContext, Reason: why}
	}
	return nil
}

// headlessRefusal is why the harness a claim for a would take cannot run a lane, or "".
func headlessRefusal(a *adapter.Adapter) string {
	h, err := lane.PickHarness(a.Harness.Order, lookPath)
	if err != nil {
		return "" // the claim says it
	}
	if err := checkHeadless(h); err != nil {
		return err.Error()
	}
	return ""
}

// claim claims the next item and starts its runner, as hyp lane start does.
func (f *foremanClaims) claim(ctx context.Context) foreman.ClaimResult {
	ctx, cancel := context.WithTimeout(ctx, claimWait)
	defer cancel()
	// What the claim says on the way (the items passed over) is not the foreman's to log.
	info, err := foremanClaim(ctx, f.opts, io.Discard)
	if err != nil {
		var gate *quota.RefusalError
		var none *lane.NoneError
		var busy *claimBusyError
		msg := strings.Join(strings.Fields(err.Error()), " ")
		if r, refused := contextRefusal(err); refused {
			return foreman.ClaimResult{Outcome: foreman.ClaimRefused, Text: r.String()}
		}
		switch {
		case errors.As(err, &gate): // first: a claim held by quota alone is a NoneError too
			return foreman.ClaimResult{Outcome: foreman.ClaimQuota, Text: msg, Key: fmt.Sprintf("%s|%s|%s", gate.Pool, gate.Window, gate.Gate)}
		case errors.As(err, &none):
			return foreman.ClaimResult{Outcome: foreman.ClaimNone, Text: shortNothing(none)}
		case errors.As(err, &busy):
			return foreman.ClaimResult{Outcome: foreman.ClaimBusy, Text: msg}
		}
		return foreman.ClaimResult{Outcome: foreman.ClaimFailed, Text: msg}
	}
	text := fmt.Sprintf("%s %s branch %s", info.Item, info.Ref, info.Branch)
	// The lane is claimed whatever becomes of its runner, and the next tick looks at it.
	if err := foremanStart(f.jr, info); err != nil {
		text += " (its runner did not start: " + oneLine(err.Error(), 300) + ")"
	}
	return foreman.ClaimResult{Outcome: foreman.ClaimMade, Text: text}
}

// shortNothing is a "nothing to claim" answer in one line: that no item is Ready, or how many
// were passed over and what each waits on.
func shortNothing(e *lane.NoneError) string {
	if len(e.Skipped) == 0 {
		return "no item is Ready"
	}
	items := make([]string, len(e.Skipped))
	for i, s := range e.Skipped {
		id := s.Item.Ref()
		if id == "" {
			id = s.Item.ID
		}
		waits := s.Waits
		if waits == "" {
			waits = s.Reason
		}
		items[i] = id + " " + strings.Join(strings.Fields(waits), " ")
	}
	noun := "items"
	if len(items) == 1 {
		noun = "item"
	}
	return fmt.Sprintf("%d Ready %s passed over: %s", len(items), noun, strings.Join(items, "; "))
}

// loopLanes are the lanes of this host, with what the loop needs to know of each.
func loopLanes(jr *journal.Journal, project string, rows []statusRow, log func(string)) []foreman.LoopLane {
	var lanes []foreman.LoopLane
	for _, r := range rows {
		if r.Host != "local" {
			if r.Error != "" {
				log(r.Item + " cannot read the lane: " + r.Error)
			}
			continue
		}
		entries, err := jr.Read(project, r.Item)
		if err != nil {
			log(r.Item + " cannot read the lane: " + err.Error())
			continue
		}
		rec, err := lane.ReadState(jr, project, r.Item)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			log(r.Item + " cannot read the lane's record: " + err.Error())
			continue
		}
		headless := rec.Runner == lanerec.RunnerHeadless
		lanes = append(lanes, foreman.LoopLane{Item: r.Item, Ref: r.Ref, Headless: headless, Stranded: !headless && !foreman.Operator(entries)})
	}
	return lanes
}

// runningForeman is the `hyp foreman run` that holds dir's project, if one does.
func runningForeman(dir string) (foreman.RunInfo, bool, error) {
	a, _, err := loadProject(dir)
	if err != nil {
		return foreman.RunInfo{}, false, err
	}
	jr, err := journal.New("")
	if err != nil {
		return foreman.RunInfo{}, false, err
	}
	return foreman.RunningForeman(jr, a.Project.Name)
}

// heldByRun is why `hyp tick` and `hyp foreman can-claim` answer that there is nothing to do
// while `hyp foreman run` holds the project: two foremen would wake one lane twice.
func heldByRun(info foreman.RunInfo) string {
	return fmt.Sprintf("hyp foreman run (pid %d) holds this project", info.PID)
}
