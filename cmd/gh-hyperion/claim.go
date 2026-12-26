package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/tidefox/gh-hyperion/internal/driver"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/agentctx"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/planner"
	"github.com/tidefox/gh-hyperion/internal/push"
	"github.com/tidefox/gh-hyperion/internal/trust"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

const claimUsage = `  gh-hyperion claim [-C dir] [--attended] [--self] [--model m] [--effort level] [--harness h] [--max-lanes n] [--repo owner/name] [<item>]
      Claims the next item for a lane and prints the lane as JSON. It starts nothing: hyp
      lane start claims as this does and starts the lane's runner too. Picks from the Ready column by priority, then board order (hyp plan sets it); claims
      only items authored by the repository owner, the App (when configured), or a login in
      claim.trusted_authors; passes over human-gated items (gates.human labels, on the issue
      or in the item's hyperion block) unless --attended; passes over any Ready item missing
      a field of the Ready contract (acceptance, paths, done_when, class in its hyperion
      block, and Size on the board); passes over an item whose claim lock another host holds
      (see below; a named item refuses, naming that host); passes over an item that was split
      into parts, which carry the work (a named one refuses); refuses when the effective lane
      width is full (--max-lanes, else $HYPERION_MAX_LANES, else host.lanes of the host
      overlay, else project.max_lanes; 1 up to
      project.max_lanes, which is the project's ceiling), passes over an item whose
      predicted paths overlap a running lane's, or a file that lane's worktree here has
      changed, passes over an L or XL item (M is the largest
      the foreman claims, ADR 0029; a named one refuses; split it with hyp board split, or
      claim it with --self), and refuses when a host quota pool configured
      for the chosen harness (pools.toml, docs/adapter.md) would cross its weekly
      pace or window reserve or lacks a fresh reading (ADR 0013).
      With <item> (an ID, or owner/name#12) it claims that Ready item instead of picking one.
      Then: draft to issue (in --repo, else the remote of project.base), git worktree add -b
      {type}/{slug} at the adapter's worktree (on a host whose overlay sets host.sandbox, a git
      clone --shared there instead, except with --self; ADR 0038), the lane's record and harness settings in the
      state directory (never the worktree), for a Claude Code lane its private config
      directory there too (<item>.claude, with CLAUDE_CONFIG_DIR in the launch; the runner
      reads the owner's token from the claude-oauth-token file at each turn; no token file,
      or an unusable one, refuses the claim and says to run claude setup-token; ADR 0021),
      .hyperion/brief.md, the attribution commit-msg
      hook, Lane and In progress on the board, and a "claim" line in the journal. Every
      refusal comes before the first change on GitHub. The first change is the item's claim
      lock, the reference refs/hyperion/claims/<item> in the repository of project.base's
      remote, created through the API (ADR 0019): GitHub creates a name once, so two hosts
      that claim one item cannot both get it. The host that loses passes over the item (a
      bare claim takes the next Ready item) and says which host holds it. A lock older than
      15 minutes on an item with no lane is stale: the claim breaks it, says so and journals
      "lock_broken". The lock is dropped again if the claim fails, and by lane done. The
      flock in the state directory stays, as the first filter on one host. Pinned is the default: --model or
      $HYPERION_MODEL always wins (as "pinned"); without one, an item labelled
      model:<class or name> (on the issue or in its hyperion block) pins that item, mapping
      small, medium or large through [models.<harness>] with nearest-mapped fallback. The
      attribution trailer names the model that ran. --effort (else $HYPERION_EFFORT) is one of
      low, medium, high, xhigh or max: a Claude Code lane launches with --effort LEVEL, records
      it, and resumes with it; an unknown level, or any lane that is not Claude Code, is refused
      before the claim changes anything on GitHub. A lane it launches runs headless, so a
      harness with no headless mode (agy) is refused then too (ADR 0035): use --self. With
      --self, see below. Does not fetch: run git fetch first.
      --self: the session running this command works the lane itself (an operator-run lane).
      It takes any Size. Everything else above is done, but nothing is launched, no harness hooks are written, and the
      foreman leaves the lane alone: it never wakes, nudges, pushes or rebases it, though it
      still closes it once its pull request merges. The lane holds its slot. The JSON's launch
      has the HYPERION_HARNESS and HYPERION_MODEL its commits need, and no command. --harness
      (default $HYPERION_HARNESS) names the harness the session runs, as the trailer spells it
      (claude-code, agy); without a known one the claim refuses. A Claude Code lane records the
      effort level its session ran at when claimed: --effort, else $CLAUDE_EFFORT, which Claude
      Code sets; a later change of level is not seen. $HYPERION_EFFORT is for launched lanes and
      is not read. An unknown $CLAUDE_EFFORT warns and records none; an unknown --effort is
      refused. Another harness refuses --effort and ignores $CLAUDE_EFFORT.
      A folder not yet trusted is refused before any change, here and by lane start: run hyp
      there once (docs/adr/0037-open-as-an-app.md).
      Exit 0 on a claim, 1 on a refusal or API error, 2 on bad usage.
  gh-hyperion brief [-C dir] [--stdout] [<item>]
      Writes the lane's .hyperion/brief.md again, from the issue as it is now, the
      journal and the last failure. Without <item>, the lane that -C is inside.
  gh-hyperion brief --me [-C dir] [--json | --markdown] [--peek]
      Briefs the operator on the project in one output: what needs them, lanes in flight,
      what changed since the last brief, Ready, the top of Inbox and the next acts.`

// lookPath finds a harness binary, and hypBinary this binary's own path; tests replace them.
var (
	lookPath  = exec.LookPath
	hypBinary = os.Executable
)

// stopMargin is how many seconds longer than the verify command's limit the harness lets the
// Stop hook run. Verify ends a slow command itself and records it; the harness killing hyp
// first would leave no record and the command's process group running. The wait for a verify
// slot (host.verify_slots), at most as long as the command's limit, comes on top of both. It is
// allowed for whether or not the host sets slots, which it can do after the claim.
const stopMargin = 120

// claimWait bounds a whole claim, and git's work in it.
const claimWait = 5 * time.Minute

type claimOpts struct {
	dir, model, effort, harness, repo, item string
	attended, self                          bool
	maxLanes                                int
	maxLanesSet                             bool
	lost                                    map[string]string // items another host holds, by ID, with why
	lostWaits                               map[string]string // and what each waits on (lane.Skip.Waits)
}

// claimBusyError says the claim lock was not to be had: another claim or plan holds it.
type claimBusyError struct{ err error }

func (e *claimBusyError) Error() string { return e.err.Error() }
func (e *claimBusyError) Unwrap() error { return e.err }

// claimQuotaHeldError is a claim that found nothing and passed over an item for a quota gate
// alone: it reads as the lane.NoneError, and is also the gate's refusal.
type claimQuotaHeldError struct {
	none error
	gate *quota.RefusalError
}

func (e *claimQuotaHeldError) Error() string   { return e.none.Error() }
func (e *claimQuotaHeldError) Unwrap() []error { return []error{e.none, e.gate} }

// claimFlags registers the flags of hyp claim, which hyp lane start takes too.
func claimFlags(fs *flag.FlagSet, o *claimOpts) {
	fs.StringVar(&o.dir, "C", ".", "a directory in the project")
	fs.BoolVar(&o.attended, "attended", false, "a human is here: claim human-gated items too")
	fs.BoolVar(&o.self, "self", false, "the session running this command works the lane itself: nothing is launched and the foreman leaves the lane alone")
	fs.StringVar(&o.model, "model", "", "the model the lane will run (default $HYPERION_MODEL)")
	fs.StringVar(&o.effort, "effort", "", "the effort level a Claude Code lane runs at: low, medium, high, xhigh or max (default $HYPERION_EFFORT; with --self, $CLAUDE_EFFORT)")
	fs.StringVar(&o.harness, "harness", "", "with --self, the harness this session runs, as the trailer spells it: claude-code or agy (default $HYPERION_HARNESS)")
	fs.IntVar(&o.maxLanes, "max-lanes", 0, "at most this many lanes running at once (1 to project.max_lanes; default $HYPERION_MAX_LANES, then project.max_lanes)")
	fs.StringVar(&o.repo, "repo", "", "the repository a draft becomes an issue in, owner/name (default: the remote of project.base)")
}

// claimDefaults fills in what the parsed arguments left to the environment.
func claimDefaults(fs *flag.FlagSet, o *claimOpts, rest []string) {
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "max-lanes" {
			o.maxLanesSet = true
		}
	})
	if len(rest) == 1 {
		o.item = rest[0]
	}
	if o.model == "" {
		o.model = strings.TrimSpace(os.Getenv("HYPERION_MODEL"))
	}
	if o.harness == "" {
		o.harness = strings.TrimSpace(os.Getenv("HYPERION_HARNESS"))
	}
	// $HYPERION_EFFORT sets the level of a lane Hyperion launches; a --self lane launches nothing.
	if o.effort == "" && !o.self {
		o.effort = strings.TrimSpace(os.Getenv("HYPERION_EFFORT"))
	}
}

func claimCmd(args []string, stdout, stderr io.Writer) int {
	o := claimOpts{}
	fs := flag.NewFlagSet("claim", flag.ContinueOnError)
	fs.SetOutput(stderr)
	claimFlags(fs, &o)
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) > 1 {
		fmt.Fprintln(stderr, "usage:\n"+claimUsage)
		return 2
	}
	claimDefaults(fs, &o, rest)
	if err := lane.CheckEffort(o.effort); err != nil {
		fmt.Fprintln(stderr, "claim:", err)
		return 1
	}
	if err := requireTrust(o.dir); err != nil {
		fmt.Fprintln(stderr, "claim:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), claimWait)
	defer cancel()
	info, err := doClaim(ctx, o, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "claim:", err)
		return 1
	}
	return printJSON(stdout, stderr, "claim", info)
}

// folderTrust says whether the repository of the adapter at adapterPath has had a yes. It only
// reads: it asks nothing and saves nothing. With an error it has not.
func folderTrust(adapterPath string) (trust.Repo, bool, error) {
	root, err := filepath.Abs(filepath.Dir(adapterPath))
	if err != nil {
		return trust.Repo{}, false, err
	}
	repo, err := trust.Find(context.Background(), root)
	if err != nil {
		return repo, false, err
	}
	dir, err := home.Dir(append(repo.Checkouts, root)...)
	if err != nil {
		return repo, false, err
	}
	yes, err := trust.Store{Dir: dir}.Trusted(repo)
	if err != nil {
		err = fmt.Errorf("cannot read the trust file, so this folder counts as not trusted: %w", err)
	}
	return repo, yes, err
}

// requireTrust is why a command with nobody to ask may not run in dir's project, or nil
// (docs/adr/0037-open-as-an-app.md). The commands call it before they change anything. A
// running foreman's own claims and reopens do not: trust never stops one.
func requireTrust(dir string) error {
	_, adapterPath, err := loadProject(dir)
	if err != nil {
		return err
	}
	repo, yes, err := folderTrust(adapterPath)
	switch {
	case err != nil:
		return fmt.Errorf("%w\n%s", err, trustWay)
	case !yes:
		return fmt.Errorf("the folder %q is not trusted\n%s", repo.Path, trustWay)
	}
	return nil
}

const trustWay = "run hyp there once, on a terminal, and answer its question"

// claudeTokenPath is where the Claude Code token file is.
func claudeTokenPath() (string, error) {
	p, err := home.ConfigFile(lane.ClaudeTokenFile)
	if err != nil {
		return "", fmt.Errorf("no config directory to look for %s in: %w", lane.ClaudeTokenFile, err)
	}
	return p, nil
}

// readClaudeToken reads the owner's Claude Code token (ADR 0021). Errors name the file, never
// the token.
func readClaudeToken() (string, error) {
	p, err := claudeTokenPath()
	if err != nil {
		return "", err
	}
	return lane.ReadClaudeToken(p)
}

func printJSON(stdout, stderr io.Writer, name string, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintln(stderr, name+":", err)
		return 1
	}
	return 0
}

// claimLostError says another host holds the claim lock of the item a claim picked.
type claimLostError struct {
	Item          board.Item
	Reason, Waits string
}

func (e *claimLostError) Error() string { return lane.Describe(e.Item) + ": " + e.Reason }

// trialClaimSandbox runs a trial of the sandbox a lane of the project at root would get.
func trialClaimSandbox(ctx context.Context, box *lane.Box, a *adapter.Adapter, root string) error {
	hyp, err := hypBinary()
	if err != nil {
		return err
	}
	claude := ""
	if h, err := lane.PickHarness(a.Harness.Order, lookPath); err == nil {
		if d, err := driver.Get(h); err == nil {
			claude, _ = exec.LookPath(d.Binary())
		}
	}
	return box.TrialHost(ctx, root, hyp, claude)
}

// doClaim runs a claim. A bare claim that loses the race for an item's claim lock to another
// host runs again without it, and so takes the next Ready item; a claim that named the item
// refuses, naming the host that holds it.
func doClaim(ctx context.Context, o claimOpts, stderr io.Writer) (lane.Info, error) {
	for {
		info, err := doClaimOnce(ctx, o, stderr)
		var lost *claimLostError
		if !errors.As(err, &lost) || o.item != "" {
			return info, err
		}
		fmt.Fprintf(stderr, "claim: passed over %s: %s\n", lane.Describe(lost.Item), lost.Reason)
		if o.lost == nil {
			o.lost, o.lostWaits = map[string]string{}, map[string]string{}
		}
		o.lost[lost.Item.ID], o.lostWaits[lost.Item.ID] = lost.Reason, lost.Waits
	}
}

// doClaimOnce is one round of a claim. Everything that can refuse comes first; after the
// first write to the board a failure takes the worktree back, so the item is Ready and
// claimable again.
func doClaimOnce(ctx context.Context, o claimOpts, stderr io.Writer) (lane.Info, error) {
	a, adapterPath, err := loadProject(o.dir)
	if err != nil {
		return lane.Info{}, err
	}
	width, err := lane.ResolveHostMaxLanes(o.maxLanes, o.maxLanesSet, os.Getenv(lane.MaxLanesEnv), a.Host.Lanes, a.Project.MaxLanes)
	if err != nil {
		return lane.Info{}, err
	}
	root := filepath.Dir(adapterPath)
	if source, ok := clonedir.Source(root); ok {
		return lane.Info{}, fmt.Errorf("%s is a lane's directory: claim from the project's main checkout, %s", root, source)
	}
	repo := lane.Repo{Dir: root}
	jr, err := journal.New("")
	if err != nil {
		return lane.Info{}, err
	}
	release, err := lane.Lock(filepath.Join(jr.Root, a.Project.Name, "claim.lock"))
	if err != nil {
		return lane.Info{}, &claimBusyError{err}
	}
	defer release()
	// Before anything is changed: a host that sandboxes its lanes claims none it cannot
	// run in the sandbox (ADR 0038). An operator-run lane is the operator's own session.
	if box := sandboxOf(a); box != nil && !o.self {
		if err := trialClaimSandbox(ctx, box, a, root); err != nil {
			return lane.Info{}, fmt.Errorf("this host sandboxes its lanes and cannot (hyp doctor says more): %w", err)
		}
	}

	t, err := openTracker(ctx, a)
	if err != nil {
		return lane.Info{}, err
	}
	if !t.HasLane() {
		return lane.Info{}, errors.New("the project has no Lane field; add a text, number or single-select field named Lane to the board")
	}
	if err := repo.CheckBase(ctx, a.Project.Base); err != nil {
		return lane.Info{}, err
	}
	rem, err := claimRepo(ctx, repo, a.Project.Base, o.repo)
	if err != nil {
		return lane.Info{}, err
	}
	app, inst, err := claimAppInst(ctx, rem.Owner, rem.Repo)
	if err != nil {
		return lane.Info{}, err
	}
	appSlug := inst.AppSlug
	items, err := t.List(ctx, "")
	if err != nil {
		return lane.Info{}, err
	}
	local, err := openLaneRecords(jr, a.Project.Name)
	if err != nil {
		return lane.Info{}, err
	}
	var (
		chosenHarness string
		chosenModel   lane.ModelChoice
		modelPicked   bool
		routeLoaded   bool
		routeCO       *agentctx.Codeowners
		routeFiles    []string
		quotaPolled   bool
		quotaHeld     *quota.RefusalError // why an item was passed over for quota alone
	)
	var allowItem func(board.Item, lane.Spec) (string, error)
	if !o.self {
		allowItem = func(it board.Item, spec lane.Spec) (string, error) {
			if strings.TrimSpace(o.model) != "" {
				if err := lane.CheckModel(o.model); err != nil {
					return "", err
				}
			}
			if chosenHarness == "" {
				h, err := lane.PickHarness(a.Harness.Order, lookPath)
				if err != nil {
					return "", err
				}
				chosenHarness = h
			}
			if !routeLoaded && (lane.IsModelAuto(o.model) || a.Models.Route) {
				routeLoaded = true
				routeCO, routeFiles = loadRouteRepoContext(ctx, root, a.Project.Base)
			}
			choice, err := lane.ResolveModel(lane.ModelInput{
				PinnedModel:   o.model,
				Harness:       chosenHarness,
				Models:        a.Models,
				ItemLabels:    it.Labels,
				SpecLabels:    spec.Labels,
				ProposedClass: spec.ModelClass,
				Route: lane.RouteInput{
					Size:       it.Size,
					Type:       lane.TypeOf(it.Title, spec),
					ItemClass:  spec.Class,
					Paths:      spec.Paths,
					Codeowners: routeCO,
					RepoFiles:  routeFiles,
				},
			})
			if err != nil {
				return "", err
			}
			if choice.Routed && choice.Class == lane.ModelClassLarge && a.Models.LargeMinRemaining > 0 {
				skipRef, qerr := checkLargeClaimQuota(ctx, jr, a.Project.Name, chosenHarness, choice.Model, it.Size, a.Models.LargeMinRemaining, items, local, clock(), &quotaPolled, stderr)
				if qerr != nil {
					return "", qerr
				}
				if skipRef != nil {
					if o.item != "" {
						return "", skipRef
					}
					quotaHeld = skipRef
					return skipRef.Error(), nil
				}
			}
			chosenModel = choice
			modelPicked = true
			return "", nil
		}
	}
	if len(o.lost) > 0 {
		// Items another host took while this claim ran an earlier round: passed over, not
		// asked about again.
		inner := allowItem
		allowItem = func(it board.Item, spec lane.Spec) (string, error) {
			if reason, ok := o.lost[it.ID]; ok {
				return reason, nil
			}
			if inner != nil {
				return inner(it, spec)
			}
			return "", nil
		}
	}
	changed, warnings := lane.RunningChanges(ctx, items, local, a.Project.Base)
	for _, w := range warnings {
		fmt.Fprintln(stderr, "claim: warning:", w)
	}
	plan, err := lane.Pick(lane.PickInput{
		Items:                items,
		Local:                local,
		Changed:              changed,
		MaxLanes:             width.Value,
		Gates:                a.Gates.Human,
		Attended:             o.attended,
		AnySize:              o.self,
		Only:                 o.item,
		AllowAuthor:          authorTrust(rem.Owner, appSlug, a.Claim.TrustedAuthors),
		RequireReadyContract: true,
		AllowItem:            allowItem,
	})
	if err != nil {
		var none *lane.NoneError
		if errors.As(err, &none) {
			for i, s := range none.Skipped {
				if w, ok := o.lostWaits[s.Item.ID]; ok && s.Reason == o.lost[s.Item.ID] {
					none.Skipped[i].Waits = w
				}
			}
			if quotaHeld != nil {
				err = &claimQuotaHeldError{err, quotaHeld}
			}
		}
		return lane.Info{}, err
	}
	for _, s := range plan.Skipped {
		fmt.Fprintf(stderr, "claim: passed over %s: %s\n", lane.Describe(s.Item), s.Reason)
	}
	item := plan.Item
	prior, err := jr.Read(a.Project.Name, item.ID) // also checks that the item can be journaled at all
	if err != nil {
		return lane.Info{}, err
	}

	typ := lane.TypeOf(item.Title, plan.Spec)
	// hyp push sends the branch to origin, whatever --repo says, so origin is asked.
	origin, err := push.Origin(ctx, root)
	if err != nil {
		return lane.Info{}, fmt.Errorf("cannot ask GitHub which branch names were used, so nothing was claimed: %w", err)
	}
	gh, err := openGitHub(ctx, origin.Owner, origin.Repo, map[string]string{"contents": "read", "pull_requests": "read", "metadata": "read"}, stderr)
	if err != nil {
		return lane.Info{}, fmt.Errorf("cannot ask GitHub which branch names were used, so nothing was claimed: %w", err)
	}
	defer gh.Close()
	_, branch, wt, err := freeName(ctx, repo, root, a.Project.Worktree, typ, item.Title, func(branch string) (bool, error) {
		used, err := usedOnGitHub(ctx, gh.Client, origin, branch)
		if err != nil {
			return false, fmt.Errorf("cannot ask GitHub whether the branch name %s was used, so nothing was claimed: %w", branch, err)
		}
		return used, nil
	})
	if err != nil {
		return lane.Info{}, err
	}
	target := rem.Owner + "/" + rem.Repo
	session, err := lane.NewSession()
	if err != nil {
		return lane.Info{}, err
	}
	hyp, err := hypBinary()
	if err != nil {
		return lane.Info{}, fmt.Errorf("cannot find hyp's own path for the lane's hooks: %w", err)
	}
	habits, err := lane.ResolveHabits(item.ID, a.Brief.Habits, os.Getenv(lane.HabitsEnv))
	if err != nil {
		return lane.Info{}, err
	}
	info := lane.Info{
		Project: a.Project.Name, Item: item.ID, Title: item.Title, Lane: plan.Slot, Size: item.Size, Branch: branch, Base: a.Project.Base,
		Root: root, Worktree: wt, Brief: filepath.Join(wt, lane.Dir, "brief.md"), Session: session, Habits: habits,
	}
	var choice lane.ModelChoice
	if o.self {
		// No harness to start, so no binary to find and no hook settings to write.
		choice, err = lane.ResolveModel(lane.ModelInput{
			Self:        true,
			PinnedModel: o.model,
		})
		if err != nil {
			return lane.Info{}, err
		}
		info.ModelClass = choice.Class
		if info, err = lane.SelfHarness(choice.Model, o.harness, info); err != nil {
			return lane.Info{}, err
		}
		if err := checkSpecOnly(info.Harness); err != nil {
			return lane.Info{}, fmt.Errorf("%s is still Ready: %w", lane.Describe(item), err)
		}
		var warning string
		if info, warning, err = lane.WithSessionEffort(info, o.effort, os.Getenv(lane.SessionEffortEnv)); err != nil {
			return lane.Info{}, err
		}
		if warning != "" {
			fmt.Fprintln(stderr, "claim:", warning)
		}
	} else {
		if !modelPicked {
			if strings.TrimSpace(o.model) != "" {
				if err := lane.CheckModel(o.model); err != nil {
					return lane.Info{}, err
				}
			}
			chosenHarness, err = lane.PickHarness(a.Harness.Order, lookPath)
			if err != nil {
				return lane.Info{}, err
			}
			if lane.IsModelAuto(o.model) || a.Models.Route {
				routeCO, routeFiles = loadRouteRepoContext(ctx, root, a.Project.Base)
			}
			chosenModel, err = lane.ResolveModel(lane.ModelInput{
				PinnedModel:   o.model,
				Harness:       chosenHarness,
				Models:        a.Models,
				ItemLabels:    item.Labels,
				SpecLabels:    plan.Spec.Labels,
				ProposedClass: plan.Spec.ModelClass,
				Route: lane.RouteInput{
					Size:       item.Size,
					Type:       typ,
					ItemClass:  plan.Spec.Class,
					Paths:      plan.Spec.Paths,
					Codeowners: routeCO,
					RepoFiles:  routeFiles,
				},
			})
			if err != nil {
				return lane.Info{}, err
			}
		}
		// Before the headless check, whose way out (--self) a spec-only driver does not have.
		if err := checkSpecOnly(chosenHarness); err != nil {
			return lane.Info{}, fmt.Errorf("%s is still Ready: %w", lane.Describe(item), err)
		}
		if err := checkHeadless(chosenHarness); err != nil {
			return lane.Info{}, fmt.Errorf("%s is still Ready: %w", lane.Describe(item), err)
		}
		choice = chosenModel
		info.ModelClass = choice.Class
		info.Routed = choice.Routed
		if lane.WantsSettings([]string{chosenHarness}) {
			// Outside every worktree: the harness reads this file again on a resume, and the agent
			// must not be able to take its hooks out of it.
			if info.Settings, err = jr.File(info.Project, info.Item, lanerec.SettingsExt); err != nil {
				return lane.Info{}, err
			}
		}
		// A Claude Code lane signs in with the owner's token and runs from a config directory of
		// its own (ADR 0021). With no usable token the claim refuses here, before it makes a
		// worktree, and never falls back to the user's own login.
		if _, err := readClaudeToken(); err != nil {
			return lane.Info{}, fmt.Errorf("%s is still Ready: %w", lane.Describe(item), err)
		}
		if info.ConfigDir, err = lanerec.ConfigDir(jr, info.Project, info.Item); err != nil {
			return lane.Info{}, err
		}
		if info, err = lane.Harness([]string{chosenHarness}, choice.Model, info, hyp, lookPath); err != nil {
			return lane.Info{}, err
		}
		if info, err = lane.WithEffort(info, o.effort); err != nil {
			return lane.Info{}, err
		}
		info = lane.Headless(info, hyp)
	}
	if err := checkClaimQuotaWithPoll(ctx, jr, a.Project.Name, info.Harness, info.Model, item.Size, items, local, clock(), !quotaPolled, stderr); err != nil {
		return lane.Info{}, err
	}
	if err := verifyClaimContext(ctx, a, root, jr, app, inst, rem, stderr); err != nil {
		return lane.Info{}, handleContextRefusal(ctx, a, root, t, jr, item, err, stderr)
	}

	// Every refusal is behind us: take the item's claim lock on GitHub (ADR 0019). A host that
	// loses the race passes over this item (a bare claim goes round again for the next Ready
	// item; a named one refuses, naming the host). The lock is dropped on any way out but a
	// claim; `lane done` drops it then.
	locker, closeLocker, err := openClaimLocker(ctx, a, repo, root, jr, stderr)
	if err != nil {
		return lane.Info{}, err
	}
	defer closeLocker()
	defer locker.releaseHeld()
	if reason, waits, err := lockClaimItem(ctx, locker, t, item, stderr); err != nil {
		return lane.Info{}, err
	} else if reason != "" {
		return lane.Info{}, &claimLostError{Item: item, Reason: reason, Waits: waits}
	}
	lockedID := item.ID // converting a draft hands back the item, but the lock is under the ID read here

	// From here on the claim writes. A draft becomes an issue first: it is the one step that
	// cannot be taken back, so nothing that can fail for local reasons comes after it.
	if item.Kind == board.KindDraft {
		// The draft's text is about to become an issue's: the project's filter sees it first.
		for _, s := range []struct{ kind, text string }{{scanIssueTitle, item.Title}, {scanIssueBody, item.Body}} {
			if err := scanText(ctx, root, a, s.kind, s.text); err != nil {
				return lane.Info{}, fmt.Errorf("%s is still Ready: %w", lane.Describe(item), err)
			}
		}
		if item, err = t.Convert(ctx, item.ID, target); err != nil {
			return lane.Info{}, err
		}
	}
	info.Ref, info.URL = item.Ref(), item.URL
	// A host that sandboxes its lanes gives each a repository of its own (ADR 0038). An
	// operator-run lane is the operator's session, which is not sandboxed.
	addDir := repo.AddWorktree
	if sandboxOf(a) != nil && !o.self {
		addDir = repo.AddClone
	}
	if err := addDir(ctx, branch, wt, a.Project.Base); err != nil {
		return lane.Info{}, fmt.Errorf("%s is %s on the board, and still Ready: %w", lane.Describe(item), orRef(item), err)
	}
	// Past this point, any failure removes the worktree and the branch it made.
	fail := func(err error) (lane.Info, error) {
		return lane.Info{}, undoClaim(ctx, repo, jr, info, err)
	}
	if err := writeLaneFiles(ctx, a, jr, info, item, plan.Spec, prior, hyp); err != nil {
		return fail(err)
	}
	claim := map[string]any{
		"lane": info.Lane, "branch": branch, "worktree": wt, "base": a.Project.Base, "ref": info.Ref,
		"session": session, "harness": info.Harness, "model": info.Model, "model_class": info.ModelClass,
		"attended": o.attended, "host": locker.host, "habits": info.Habits,
	}
	if info.Routed {
		claim["routed"] = true
		if choice.RouteReason != "" {
			claim["route_reason"] = choice.RouteReason
		}
	}
	if info.Effort != "" {
		claim["effort"] = info.Effort
	}
	if info.Size != "" {
		claim["size"] = info.Size
	}
	if snap, ok := readHarnessSnapshot(jr.Root, info.Harness, ""); ok {
		claim["usage"] = snap
	}
	if info.Operator() {
		claim["mode"] = lanerec.ModeOperator // the foreman reads this: it never acts on the session
	}
	if _, err := jr.Append(a.Project.Name, item.ID, lane.KindClaim, claim); err != nil {
		return fail(err)
	}
	if _, err := t.SetLane(ctx, item.ID, info.Lane); err != nil {
		return fail(err)
	}
	if _, err := t.Move(ctx, item.ID, board.InProgress); err != nil {
		if _, cerr := t.SetLane(ctx, item.ID, ""); cerr != nil {
			err = fmt.Errorf("%w; and freeing the lane failed too (clear Lane on %s by hand): %v", err, item.ID, cerr)
		}
		return fail(err)
	}
	locker.keep(lockedID)
	return info, nil
}

func orRef(it board.Item) string {
	if r := it.Ref(); r != "" {
		return r
	}
	return it.ID
}

// claimRepo returns the repository this claim acts for: --repo when given, else the remote
// of project.base.
func claimRepo(ctx context.Context, repo lane.Repo, base, flagRepo string) (push.Remote, error) {
	if flagRepo != "" {
		owner, name, ok := strings.Cut(flagRepo, "/")
		if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
			return push.Remote{}, fmt.Errorf("--repo %q must look like owner/name", flagRepo)
		}
		return push.Remote{Owner: owner, Repo: name}, nil
	}
	return repo.Remote(ctx, base)
}

// claimAppSlug returns the App's slug on owner/repo when an App ID is configured (appID), or
// "" when no App is configured.
func claimAppSlug(ctx context.Context, owner, repo string) (string, error) {
	_, inst, err := claimAppInst(ctx, owner, repo)
	return inst.AppSlug, err
}

// claimAppInst loads the configured GitHub App and its installation on owner/repo, or
// returns (nil, zero, nil) when no App ID is configured. When an App ID is configured, a key
// or installation failure is an error, never a reason to fall back.
func claimAppInst(ctx context.Context, owner, repo string) (*ghapp.App, ghapp.Installed, error) {
	id, err := appID()
	if err != nil {
		return nil, ghapp.Installed{}, err
	}
	if id == "" {
		return nil, ghapp.Installed{}, nil
	}
	app, err := loadApp()
	if err != nil {
		return nil, ghapp.Installed{}, err
	}
	inst, err := app.InstallationOn(ctx, owner, repo)
	if err != nil {
		return nil, ghapp.Installed{}, fmt.Errorf("%w\n%s", err, app.Explain(ctx))
	}
	return app, inst, nil
}

// openContextGitHub returns a read-only GitHub client for verifying agent-context files on
// owner/repo (ADR 0017). When an App is configured, it mints a narrow read-only token
// (adding members: read only when the installation holds it for org team CODEOWNERS) and
// revokes it on Close. Without an App, it uses the board's user token.
func openContextGitHub(ctx context.Context, app *ghapp.App, inst ghapp.Installed, owner, repo string, stderr io.Writer) (*gitHub, error) {
	if app != nil {
		perms := map[string]string{"contents": "read", "pull_requests": "read", "metadata": "read"}
		if inst.Permissions["members"] != "" {
			perms["members"] = "read"
		}
		c, err := app.Mint(ctx, inst.ID, repo, perms)
		if err != nil {
			return nil, err
		}
		return &gitHub{Client: c, Source: "app", close: func() { revoke(c, "context", stderr) }}, nil
	}
	tok, err := board.Token(ctx, os.Getenv, boardTokenPath(), ghToken)
	if err != nil {
		return nil, fmt.Errorf("no GitHub App (no HYPERION_APP_ID or app-id file) and no user token: %w", err)
	}
	return &gitHub{Client: ghapp.NewClient(apiBase, tok, nil), Source: "user"}, nil
}

// verifyClaimContext verifies ADR 0017 rulings 1, 3 and 5 before a claim makes any write on
// GitHub: base's agent-context files match the default branch's (using built-in globs plus
// [context] extra read from the default branch), and each file's last commit on the default
// branch is either a code-owner-approved merged pull request or an owner-signed commit.
func verifyClaimContext(ctx context.Context, a *adapter.Adapter, root string, jr *journal.Journal, app *ghapp.App, inst ghapp.Installed, rem push.Remote, stderr io.Writer) error {
	baseSHA, err := agentctx.ResolveLocalCommit(ctx, root, a.Project.Base)
	if err != nil {
		return err
	}
	baseTree, err := agentctx.ReadLocalTree(ctx, root, baseSHA)
	if err != nil {
		return err
	}
	gh, err := openContextGitHub(ctx, app, inst, rem.Owner, rem.Repo, stderr)
	if err != nil {
		return err
	}
	defer gh.Close()

	api := agentctx.NewRESTClient(apiBase, gh.Client.Token(), nil)
	_, err = agentctx.Verify(ctx, agentctx.VerifyInput{
		API:       api,
		Owner:     rem.Owner,
		Repo:      rem.Repo,
		BaseRef:   a.Project.Base,
		BaseSHA:   baseSHA,
		BaseTree:  baseTree,
		CachePath: filepath.Join(jr.Root, a.Project.Name, agentctx.CacheFileName),
	})
	return err
}

// handleContextRefusal records a context refusal in the journal and, for provenance failures,
// moves the item to Needs you naming the file and commit (posting one line on an issue;
// drafts are never converted on refusal). Base mismatches and API errors refuse before any
// change on GitHub.
func handleContextRefusal(ctx context.Context, a *adapter.Adapter, root string, t board.Tracker, jr *journal.Journal, item board.Item, cause error, stderr io.Writer) error {
	var provErr *agentctx.ProvenanceError
	if errors.As(cause, &provErr) {
		reason := oneLine(provErr.Error(), 300)
		if _, jerr := jr.Append(a.Project.Name, item.ID, lanerec.KindContextRefused, map[string]any{
			"kind":   "provenance",
			"file":   provErr.File,
			"commit": provErr.Commit,
			"reason": reason,
		}); jerr != nil {
			fmt.Fprintln(stderr, "claim: could not journal context_refused:", jerr)
		}

		var notes []string
		moved := false
		if item.Status != board.NeedsYou {
			if _, merr := t.Move(ctx, item.ID, board.NeedsYou); merr != nil {
				notes = append(notes, fmt.Sprintf("could not move %s to Needs you: %v", item.ID, merr))
			} else {
				moved = true
			}
		}

		commented := false
		nyFields := map[string]any{
			"failure_kind": lanerec.KindContextRefused,
			"file":         provErr.File,
			"commit":       provErr.Commit,
			"reason":       reason,
		}
		if item.Repo == "" || item.Number == 0 {
			commented = true
			nyFields["no_issue"] = true
		} else {
			line := needsYouLine(lanerec.KindContextRefused, fmt.Sprintf("%s at %s: %s", provErr.File, provErr.Commit, provErr.Reason), "")
			owner, name, _ := strings.Cut(item.Repo, "/")
			var postErr error
			if postErr = scanTexts(ctx, root, []string{scanComment}, []string{line}); postErr == nil {
				var gh *gitHub
				if gh, postErr = openGitHub(ctx, owner, name, commentPerms, stderr); postErr == nil {
					defer gh.Close()
					if postErr = gh.Comment(ctx, owner, name, item.Number, line); postErr == nil {
						commented = true
					}
				}
			}
			if postErr != nil {
				notes = append(notes, fmt.Sprintf("could not comment on %s: %v", item.Ref(), postErr))
			}
		}
		nyFields["commented"] = commented
		if moved || item.Status == board.NeedsYou {
			if _, jerr := jr.Append(a.Project.Name, item.ID, lanerec.KindNeedsYou, nyFields); jerr != nil {
				notes = append(notes, fmt.Sprintf("could not journal needs_you: %v", jerr))
			}
		}
		if len(notes) > 0 {
			return fmt.Errorf("%w (%s)", cause, strings.Join(notes, "; "))
		}
		return fmt.Errorf("%w (moved %s to Needs you)", cause, lane.Describe(item))
	}

	var mmErr *agentctx.BaseMismatchError
	if errors.As(cause, &mmErr) {
		files := make([]string, len(mmErr.Diffs))
		for i, d := range mmErr.Diffs {
			files[i] = d.Path
		}
		if _, jerr := jr.Append(a.Project.Name, item.ID, lanerec.KindContextRefused, map[string]any{
			"kind":   "base_mismatch",
			"base":   mmErr.BaseRef,
			"files":  files,
			"reason": oneLine(mmErr.Error(), 300),
		}); jerr != nil {
			fmt.Fprintln(stderr, "claim: could not journal context_refused:", jerr)
		}
		return cause
	}

	if _, jerr := jr.Append(a.Project.Name, item.ID, lanerec.KindContextRefused, map[string]any{
		"kind":   "api_error",
		"reason": oneLine(cause.Error(), 300),
	}); jerr != nil {
		fmt.Fprintln(stderr, "claim: could not journal context_refused:", jerr)
	}
	return fmt.Errorf("agent-context check failed: %w", cause)
}

// authorTrust checks whether a board item's creator may feed a lane's brief: the repository
// owner, the App (the installation's bot login, when configured), or an extra login named in
// claim.trusted_authors. A human user never matches a bot login and a bot never matches a
// human user login.
func authorTrust(owner, appSlug string, extra []string) func(board.Item) string {
	allowedUsers := map[string]bool{}
	allowedBots := map[string]bool{}
	var labels []string
	addUser := func(u string) {
		if u == "" {
			return
		}
		k := strings.ToLower(u)
		if !allowedUsers[k] {
			allowedUsers[k] = true
			labels = append(labels, u)
		}
	}
	addBot := func(slug string) {
		if slug == "" {
			return
		}
		k := strings.ToLower(slug)
		if !allowedBots[k] {
			allowedBots[k] = true
			labels = append(labels, slug+"[bot]")
		}
	}
	addUser(owner)
	addBot(appSlug)
	for _, login := range extra {
		if slug, ok := strings.CutSuffix(strings.ToLower(login), "[bot]"); ok {
			addBot(login[:len(slug)])
		} else {
			addUser(login)
		}
	}
	allowed := strings.Join(labels, ", ")
	return func(it board.Item) string {
		if it.Author == "" {
			return fmt.Sprintf("author is unknown (allowed: %s)", allowed)
		}
		lower := strings.ToLower(it.Author)
		if slug, hasBotSuffix := strings.CutSuffix(lower, "[bot]"); hasBotSuffix {
			if allowedBots[slug] {
				return ""
			}
			return fmt.Sprintf("author %q is not trusted (allowed: %s)", it.Author, allowed)
		}
		if it.AuthorIsBot {
			if allowedBots[lower] {
				return ""
			}
			return fmt.Sprintf("author %q is not trusted (allowed: %s)", it.Author+"[bot]", allowed)
		}
		if allowedUsers[lower] {
			return ""
		}
		return fmt.Sprintf("author %q is not trusted (allowed: %s)", it.Author, allowed)
	}
}

// maxNames is how many names of one title a claim tries. A name once used on GitHub stays
// taken, so a title that comes back again and again needs room.
const maxNames = 100

// freeName finds a slug whose branch and worktree path are both unused, here and by
// usedRemotely, adding -2, -3 and so on to the title's slug.
func freeName(ctx context.Context, repo lane.Repo, root, template, typ, title string, usedRemotely func(branch string) (bool, error)) (slug, branch, wt string, err error) {
	base := lane.Slug(title)
	for n := 1; n <= maxNames; n++ {
		slug = base
		if n > 1 {
			slug = fmt.Sprintf("%s-%d", base, n)
		}
		branch, wt = lane.Branch(typ, slug), lane.WorktreePath(root, template, typ, slug)
		_, statErr := os.Lstat(wt)
		if repo.BranchExists(ctx, branch) || !errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		used, err := usedRemotely(branch)
		if err != nil {
			return "", "", "", err
		}
		if !used {
			return slug, branch, wt, nil
		}
	}
	return "", "", "", fmt.Errorf("branch %s and its numbered variants are all taken, here or on GitHub; change the item's title", lane.Branch(typ, base))
}

// usedOnGitHub reports whether remote has this branch, or ever had a pull request from it,
// open, merged or closed: hyp push refuses a merged or closed one (checkBranchPRs).
func usedOnGitHub(ctx context.Context, gh *ghapp.Client, remote push.Remote, branch string) (bool, error) {
	_, err := gh.GetRef(ctx, remote.Owner, remote.Repo, "refs/heads/"+branch)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, ghapp.ErrRefNotFound) {
		return false, err
	}
	prs, err := gh.BranchPRs(ctx, remote.Owner, remote.Repo, branch)
	return len(prs) > 0, err
}

// writeLaneFiles writes the lane's record to the state directory, where the hooks and the
// foreman read it from, and fills a new worktree's .hyperion directory (with a copy of the
// record, for reading) and installs its hook.
func writeLaneFiles(ctx context.Context, a *adapter.Adapter, jr *journal.Journal, info lane.Info, item board.Item, spec lane.Spec, prior []journal.Entry, hyp string) error {
	if err := lane.Save(jr, info); err != nil {
		return err
	}
	if info.Settings != "" {
		var (
			b   []byte
			err error
		)
		d, derr := driver.Get(info.Harness)
		if derr != nil {
			return fmt.Errorf("no settings writer for harness %q", info.Harness)
		}
		var deny []string
		if info.ConfigDir != "" {
			if r := d.ConfigDeny(info.ConfigDir); r != "" {
				deny = append(deny, r)
			}
		}
		b, err = d.Settings(driver.SettingsSpec{
			Hyp: hyp, StopSeconds: 2*a.Deadlines.LaneTurnMinutes*60 + stopMargin, Project: info.Project, Item: info.Item,
			Worktree: info.Worktree, BriefPath: lane.Dir + "/" + lane.FileBrief, DenyMore: deny,
			Private: home.This().PrivateFromLane(info.ConfigDir),
		})
		if err != nil {
			return err
		}
		if err := lanerec.WriteFilePrivate(info.Settings, b); err != nil {
			return err
		}
	}
	if info.ConfigDir != "" {
		if err := lane.SeedClaudeConfig(info.ConfigDir, info.Worktree); err != nil {
			return fmt.Errorf("the lane's Claude Code config directory: %w", err)
		}
	}
	verifyCmd, err := adapter.ExpandRoot(a.Commands.Verify, info.Root)
	if err != nil {
		return fmt.Errorf("commands.verify: %w", err)
	}
	if _, err := lane.WriteBrief(info.Worktree, lane.Brief(lane.BriefInput{
		Item: item, Spec: spec, Lane: info, Verify: verifyCmd, LaneAllow: a.Commands.LaneAllow, Journal: prior, Limits: briefLimits(a),
	})); err != nil {
		return err
	}
	return lane.InstallHooks(ctx, info.Worktree, lane.HookOpts{
		Enabled: a.Attribution.Enabled, Trailer: a.Attribution.Trailer, Bots: a.Attribution.Bots, HumanCoauthor: a.Attribution.HumanCoauthor,
		Hyp: hyp,
	})
}

// undoClaim takes back a claim that failed after its worktree was made, and says what it
// did. The item stays Ready, and an issue it was converted into stays.
func undoClaim(ctx context.Context, repo lane.Repo, jr *journal.Journal, info lane.Info, cause error) error {
	var notes []string
	if err := lanerec.RemoveState(jr, info.Project, info.Item); err != nil {
		notes = append(notes, "the lane's record could not be removed: "+err.Error())
	}
	if err := repo.RemoveWorktree(ctx, info.Worktree, true); err != nil {
		notes = append(notes, fmt.Sprintf("the worktree %s could not be removed: %v", info.Worktree, err))
	} else if err := repo.DeleteBranch(ctx, info.Branch); err != nil {
		notes = append(notes, fmt.Sprintf("the branch %s could not be deleted: %v", info.Branch, err))
	}
	if _, err := jr.Append(info.Project, info.Item, lane.KindClaimAborted, map[string]any{"branch": info.Branch, "worktree": info.Worktree, "reason": cause.Error()}); err != nil {
		notes = append(notes, "the journal could not record it: "+err.Error())
	}
	if len(notes) > 0 {
		return fmt.Errorf("%w (and %s)", cause, strings.Join(notes, "; "))
	}
	return fmt.Errorf("%w (the claim was undone: the worktree and branch are gone)", cause)
}

// openLaneRecords reads every open lane record (<item>.lane.json) for project in this host's
// state directory. Under the claim lock, these records are authoritative for lanes started on
// this host and do not lag behind GitHub Projects reads. A record removed concurrently by
// `lane done` is skipped; an unreadable or malformed record fails closed.
func openLaneRecords(jr *journal.Journal, project string) ([]lane.Info, error) {
	dir := filepath.Join(jr.Root, project)
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read local lanes: %w", err)
	}
	var out []lane.Info
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), lanerec.StateExt) {
			continue
		}
		item := strings.TrimSuffix(e.Name(), lanerec.StateExt)
		info, err := lanerec.ReadState(jr, project, item)
		if errors.Is(err, lanerec.ErrNoState) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read local lane %s: %w", e.Name(), err)
		}
		out = append(out, info)
	}
	return out, nil
}

// loadRouteRepoContext reads CODEOWNERS and the file list at baseRef for deterministic
// model-class routing. Missing CODEOWNERS or git read failures return nil so routing falls
// back cleanly to Size, ADR paths, architecture class, and docs/chore rules.
func loadRouteRepoContext(ctx context.Context, root, baseRef string) (*agentctx.Codeowners, []string) {
	cleanGit := push.Env(os.Environ(), [2]string{"core.hooksPath", "/dev/null"}, [2]string{"core.fsmonitor", "false"})
	var co *agentctx.Codeowners
	if data, ok, err := readCodeownersAt(ctx, root, cleanGit, baseRef); err == nil && ok {
		co = agentctx.ParseCodeowners(data)
	}
	var files []string
	if co != nil && co.Present {
		if tree, err := planner.ReadTree(ctx, root, baseRef); err == nil {
			files = tree.Files()
		}
	}
	return co, files
}

// checkLargeClaimQuota evaluates the routed large-class remaining-quota floor for harness.
// Returns (skipRef, nil) when normal ADR 0013 pacing gates are open but remaining quota is
// below minRemainingPct (so Pick can pass over the large item and let small ones through),
// or (nil, err) when a general pacing gate, parked pool, or config error stops all claims.
func checkLargeClaimQuota(ctx context.Context, jr *journal.Journal, project, harness, model, size string, minRemainingPct int, items []board.Item, local []lane.Info, now time.Time, polled *bool, stderr io.Writer) (*quota.RefusalError, error) {
	if minRemainingPct <= 0 {
		return nil, nil
	}
	cfgDir, err := quota.DefaultConfigDir()
	if err != nil {
		return nil, err
	}
	cfg, err := quota.LoadConfig(cfgDir)
	if err != nil {
		return nil, err
	}
	if ref, err := checkParkedPools(jr, cfg, harness, now); err != nil {
		return nil, err
	} else if ref != nil {
		return nil, ref
	}
	if len(cfg.PoolsForHarness(harness)) == 0 {
		return nil, nil
	}
	if !*polled {
		*polled = true
		if err := quota.PollHarness(ctx, jr.Root, cfg, harness, model, now); err != nil {
			fmt.Fprintf(stderr, "claim: usage poll (%s): %v\n", harness, err)
		}
	}
	running, err := countRunningForHarness(jr, project, items, local, harness)
	if err != nil {
		return nil, err
	}
	checks, err := quota.CheckHarnessFor(jr.Root, cfg, harness, running, quota.CostTarget{Size: size, Model: model}, now)
	if err != nil {
		return nil, err
	}
	return quota.CheckLargeQuota(checks, float64(minRemainingPct)/100.0), nil
}

// checkClaimQuota refuses the claim when any host quota pool configured for harness
// (pools.toml) would cross its weekly pace or window reserve or
// lacks a fresh reading (ADR 0013). For harnesses with a poll source (such as agy), it polls
// before checking when the snapshot is missing or older than max_age; a failing or
// unparseable read writes nothing so the staleness or missing rule refuses the claim. When
// no pool is configured for harness, claims run unpaced.
func checkClaimQuota(ctx context.Context, jr *journal.Journal, project, harness, model, size string, items []board.Item, local []lane.Info, now time.Time, stderr io.Writer) error {
	return checkClaimQuotaWithPoll(ctx, jr, project, harness, model, size, items, local, now, true, stderr)
}

func checkClaimQuotaWithPoll(ctx context.Context, jr *journal.Journal, project, harness, model, size string, items []board.Item, local []lane.Info, now time.Time, doPoll bool, stderr io.Writer) error {
	cfgDir, err := quota.DefaultConfigDir()
	if err != nil {
		return err
	}
	cfg, err := quota.LoadConfig(cfgDir)
	if err != nil {
		return err
	}
	if ref, err := checkParkedPools(jr, cfg, harness, now); err != nil {
		return err
	} else if ref != nil {
		return ref
	}
	if len(cfg.PoolsForHarness(harness)) == 0 {
		return nil
	}
	if doPoll {
		if err := quota.PollHarness(ctx, jr.Root, cfg, harness, model, now); err != nil {
			fmt.Fprintf(stderr, "claim: usage poll (%s): %v\n", harness, err)
		}
	}
	running, err := countRunningForHarness(jr, project, items, local, harness)
	if err != nil {
		return err
	}
	_, err = quota.CheckHarnessFor(jr.Root, cfg, harness, running, quota.CostTarget{Size: size, Model: model}, now)
	return err
}

// readHarnessSnapshot returns the current quota snapshot for harness under stateRoot, if a
// valid one exists. When preferredPool is non-empty (such as the pool recorded on a lane's
// claim line), that pool is read first; otherwise configured pools for harness are tried in
// order, falling back to the default pool named after harness.
func readHarnessSnapshot(stateRoot, harness, preferredPool string) (quota.Snapshot, bool) {
	if preferredPool != "" {
		if snap, err := quota.Read(stateRoot, preferredPool); err == nil {
			return snap, true
		}
	}
	if harness == "" {
		return quota.Snapshot{}, false
	}
	var cfg quota.Config
	if cfgDir, err := quota.DefaultConfigDir(); err == nil {
		if loaded, err := quota.LoadConfig(cfgDir); err == nil {
			cfg = loaded
		}
	}
	for _, pool := range harnessPools(cfg, harness) {
		if pool == preferredPool {
			continue
		}
		if snap, err := quota.Read(stateRoot, pool); err == nil {
			return snap, true
		}
	}
	return quota.Snapshot{}, false
}

// countRunningForHarness counts open lanes drawing on harness's quota across this project's
// board and every project's local lane records in this host's state directory. A local record
// for another harness does not count; a running board item with no local record is counted
// conservatively because the board does not record which harness runs it.
func countRunningForHarness(jr *journal.Journal, project string, items []board.Item, local []lane.Info, harness string) (int, error) {
	seen := make(map[string]bool, len(local))
	count := 0
	for _, rec := range local {
		id := strings.TrimSpace(rec.Item)
		if id != "" {
			seen[id] = true
		}
		if rec.Harness == "" || rec.Harness == harness {
			count++
		}
	}
	for _, it := range items {
		if it.Lane != "" && !seen[it.ID] {
			count++
		}
	}
	ents, err := os.ReadDir(jr.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return count, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read host lanes: %w", err)
	}
	for _, e := range ents {
		if !e.IsDir() || e.Name() == project {
			continue
		}
		others, err := openLaneRecords(jr, e.Name())
		if err != nil {
			return 0, err
		}
		for _, rec := range others {
			if rec.Harness == "" || rec.Harness == harness {
				count++
			}
		}
	}
	return count, nil
}

// checkSpecOnly refuses a claim for a driver that carries the spec-only mark
// (docs/adr/0025-harness-drivers.md).
func checkSpecOnly(harness string) error {
	if !driver.SpecOnly(harness) {
		return nil
	}
	return fmt.Errorf("the %s driver is spec-only (never proven on a real run), so no claim is made for it", harness)
}

// harnessRunsHeadless reports whether harness has a headless mode, as its driver says.
func harnessRunsHeadless(harness string) bool {
	d, err := driver.Get(harness)
	return err == nil && d.Caps().Headless
}

// checkHeadless refuses to launch a lane for a harness that cannot run one: Hyperion opens no
// terminal (docs/adr/0035-remove-rex-now.md). A lane also signs in with the owner's token.
func checkHeadless(harness string) error {
	if harnessRunsHeadless(harness) && harnessTakesToken(harness) {
		return nil
	}
	return fmt.Errorf("the %s harness has no headless mode: work the item yourself with hyp claim --self --harness %s, or put a harness with one first in harness.order", harness, harness)
}

// harnessTakesToken reports whether a lane of harness signs in with the owner's token and a
// private config directory, as its driver says.
func harnessTakesToken(harness string) bool {
	d, err := driver.Get(harness)
	return err == nil && d.Caps().Token
}
