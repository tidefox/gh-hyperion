package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/agentctx"
	"github.com/tidefox/gh-hyperion/internal/driver"
	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
	"github.com/tidefox/gh-hyperion/internal/push"
	"github.com/tidefox/gh-hyperion/internal/sandbox"
)

const doctorUsage = `  gh-hyperion doctor [-C dir]
      Says what a host still needs before plain "git push" and "gh" act as the GitHub App
      (docs/host-identity.md): the App's ID and key, its installation on origin's repository,
      hyp on PATH, git's credential helper and useHttpPath, and the gh wrapper ahead of gh
      on PATH. One
      line per rule, "ok" or "FAIL", a "fix:" line under each FAIL; exit 1 when any fails.
      It says whether the folder is trusted: without a yes no foreman, claim or lane starts
      (ADR 0037).
      It runs the check a claim runs on the agent-context files (ADR 0017): a FAIL names the
      file and commit a claim would refuse, and a check that cannot finish says unknown.
      It says whether the host's deny list applies to the project (push.deny_list in the
      adapter on the default branch) and, when it does, whether it can be read: a FAIL when it
      is missing, empty or unreadable. No word of it is printed.
      It then reads, as the App, the repository settings Hyperion relies on (auto-merge, the merge
      method merge.auto names, the rules on the base branch and on a lane branch), checks the
      board token's project scope and that the board opens, and, when claude is in
      harness.order, that the Claude Code token file is usable (ADR 0021): there, the owner's,
      readable by nobody else and not empty; it is never printed. A setting it cannot read is
      a FAIL.
      With host.sandbox = "bubblewrap" in the host overlay it runs a trial sandbox (ADR 0038):
      "ok" with bwrap's version, or FAIL; without it an "info" line says lanes are not
      sandboxed.
      "info" lines give the process and memory limit of a lane's runs (ADR 0042), each the
      default or set in the host overlay, whether the kernel holds the process limit too, and
      when the memory limit times the host's lanes is more than the host's memory.
      An "info" line says when an old XDG directory is still in use (hyp home move).
      Last, one "info" line per path a lane's harness loads from outside the repository (user
      instruction files, skills and their links, plugins, settings, MCP configuration), with
      whether the user can write it; those never fail the run. It writes nothing.`

// ghWrapperMarker is the line of scripts/gh-wrapper that tells it from the real gh.
const ghWrapperMarker = "hyperion-gh-wrapper"

const (
	pathKey   = "credential.useHttpPath"
	githubURL = "https://github.com"
)

// doctorCmd is `hyp doctor`.
func doctorCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "a clone of the repository")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+doctorUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	failed := false
	line := func(ok bool, rule, fix string) {
		if ok {
			fmt.Fprintf(stdout, "ok    %s\n", rule)
			return
		}
		failed = true
		fmt.Fprintf(stdout, "FAIL  %s\n", rule)
		for _, l := range strings.Split(fix, "\n") {
			fmt.Fprintf(stdout, "      fix: %s\n", l)
		}
	}

	app, err := loadApp()
	line(err == nil, "the App's ID and key load", fmt.Sprint(err)+
		"\nthe ID is on the App's settings page; the key is app.pem in ~/.hyperion or ~/.config/hyperion (mode 600)")

	remote, oerr := push.Origin(ctx, *dir)
	var inst int64
	var ierr error
	switch {
	case err != nil:
		line(false, "the App is installed on this repository", "load the App first")
	case oerr != nil:
		line(false, "the App is installed on this repository", fmt.Sprint(oerr)+"\nrun in a clone of the repository, or pass -C")
	default:
		inst, ierr = app.Installation(ctx, remote.Owner, remote.Repo)
		fix := ""
		if ierr != nil {
			fix = fmt.Sprint(ierr) + "\n" + app.Explain(ctx)
		}
		line(ierr == nil, "the App is installed on "+remote.Owner+"/"+remote.Repo, fix)
	}

	_, herr := exec.LookPath("hyp")
	line(herr == nil, "hyp is on PATH (the helper and the wrapper call it by name)",
		"put the binary on PATH as hyp: ln -s <path>/gh-hyperion ~/.local/bin/hyp")

	hs := credentialHelpers(ctx, *dir)
	line(len(hs) == 1 && isHypHelper(hs[0]), "hyp is the only credential helper git asks for github.com",
		"git config --global --replace-all credential.https://github.com.helper ''\n"+
			"git config --global --add credential.https://github.com.helper '!hyp credential'\n"+
			"(the empty entry drops other helpers: git hands a token to every helper to store, and a storing one writes it to disk)")

	useHTTPPath := gitConfig(ctx, *dir, pathKey, "bool") == "true"
	line(useHTTPPath, "git sends the repository path to the helper (useHttpPath)",
		"git config --global credential.https://github.com.useHttpPath true")

	gh, lerr := exec.LookPath("gh")
	line(lerr == nil && isGhWrapper(gh), "the first gh on PATH is the Hyperion wrapper",
		"ln -s <this repository>/scripts/gh-wrapper ~/.local/bin/gh   # and put ~/.local/bin first on PATH")

	doctorFolder(*dir, line)

	doctorTrust(ctx, *dir, line, stderr)

	doctorSandbox(ctx, *dir, line, stdout)

	doctorLimits(*dir, stdout)

	doctorHome(stdout)
	providerKeys(stdout)
	specOnlyDrivers(stdout)

	acc := doctorAccess{app, err, remote, oerr, inst, ierr}
	doctorDeny(ctx, acc, line, stdout, stderr)
	doctorRepo(ctx, *dir, acc, line, stdout, stderr)

	if failed {
		return 1
	}
	return 0
}

// doctorDeny says whether the deny list applies to the project, asked as hyp push asks it,
// and when it does whether the host's list can be used. It never prints a word of the list.
func doctorDeny(ctx context.Context, acc doctorAccess, line doctorLine, stdout, stderr io.Writer) {
	const unknown = "whether the deny list applies to this project is known"
	if why := acc.why(); why != "" {
		line(false, unknown, why)
		return
	}
	gh, err := acc.app.Mint(ctx, acc.inst, acc.remote.Repo, map[string]string{"contents": "read", "metadata": "read"})
	if err != nil {
		line(false, unknown, err.Error())
		return
	}
	defer revoke(gh, "doctor", stderr)
	repo, err := gh.Repo(ctx, acc.remote.Owner, acc.remote.Repo)
	if err != nil {
		line(false, unknown, err.Error())
		return
	}
	on, err := denyListApplies(ctx, gh, acc.remote, repo.DefaultBranch)
	if err != nil {
		line(false, unknown, err.Error())
		return
	}
	if !on {
		fmt.Fprintf(stdout, "info  the deny list does not apply to this project (push.deny_list is not true on %s): hyp push does not read it\n", repo.DefaultBranch)
		return
	}
	_, err = push.LoadDenyList(home.This())
	line(err == nil, "the deny list applies to this project and can be read",
		fmt.Sprint(err)+"\nevery push of this project is refused until then")
}

// doctorFolder says whether the folder has had a yes, without which no foreman, claim or lane
// starts (docs/adr/0037-open-as-an-app.md). An adapter that does not load is left to
// doctorRepo's line for it.
func doctorFolder(dir string, line doctorLine) {
	_, adapterPath, err := loadProject(dir)
	if err != nil {
		return
	}
	_, yes, err := folderTrust(adapterPath)
	fix := trustWay
	if err != nil {
		fix = err.Error() + "\n" + trustWay
	}
	line(yes, "the folder is trusted", fix)
}

// doctorSandbox runs a trial sandbox on a host whose overlay asks for one, and elsewhere says
// what an unsandboxed lane can read (ADR 0038). An adapter that does not load is left to
// doctorRepo's line for it.
func doctorSandbox(ctx context.Context, dir string, line doctorLine, stdout io.Writer) {
	a, adapterPath, err := loadProject(dir)
	if err != nil {
		return
	}
	if a.Host.Sandbox != sandbox.Bubblewrap {
		fmt.Fprintln(stdout, `info  lanes are not sandboxed and can read the App key and board token ([host] sandbox = "bubblewrap" in this host's <project>.toml changes that)`)
		return
	}
	const rule = "the sandbox runs a trial"
	fix := "install bubblewrap (Linux only) and allow unprivileged user namespaces, which some distributions restrict" +
		"\ncheck the paths of host.sandbox_read_only, or remove host.sandbox to run lanes unsandboxed"
	// What a claim refuses of the extra paths, against the main checkout even when doctor runs
	// in a lane's directory or a linked worktree.
	root := filepath.Dir(adapterPath)
	if source, ok := clonedir.Source(root); ok {
		root = source
	} else if trees, err := (lane.Repo{Dir: root}).Worktrees(ctx); err == nil && len(trees) > 0 {
		root = trees[0]
	}
	if err := sandboxOf(a).CheckExtra(root, ""); err != nil {
		line(false, rule, err.Error()+"\ntake that path out of host.sandbox_read_only, or name a narrower one")
		return
	}
	tmp, err := os.MkdirTemp("", "hyp-doctor-sandbox-*")
	if err != nil {
		line(false, rule, err.Error())
		return
	}
	defer os.RemoveAll(tmp)
	spec := sandbox.Spec{LaneDir: tmp, Extra: a.Host.SandboxReadOnly}
	// A lane runs these, so the trial shows them when the host has them; their absence has
	// lines of its own.
	spec.Hyp, _ = exec.LookPath("hyp")
	if slices.Contains(a.Harness.Order, "claude") {
		spec.Claude, _ = exec.LookPath("claude")
	}
	version, err := sandbox.Trial(ctx, spec)
	if err != nil {
		line(false, rule, err.Error()+"\n"+fix)
		return
	}
	line(true, rule+" ("+version+")", "")
}

// doctorLimits says which limits a lane's runs are held to on this host, and whether the host
// has the memory for them (ADR 0042). It never fails the run. An adapter that does not load is
// left to doctorRepo's line for it.
func doctorLimits(dir string, stdout io.Writer) {
	a, _, err := loadProject(dir)
	if err != nil {
		return
	}
	// The width a foreman started from this shell would have. A HYPERION_MAX_LANES it would
	// refuse is no width, so the overlay's and the project's stand.
	width, err := lane.ResolveHostMaxLanes(0, false, os.Getenv(lane.MaxLanesEnv), a.Host.Lanes, a.Project.MaxLanes)
	if err != nil {
		if width, err = lane.ResolveHostMaxLanes(0, false, "", a.Host.Lanes, a.Project.MaxLanes); err != nil {
			return
		}
	}
	for _, l := range limitLines(a.Host, limitHost{
		watched:  sandbox.Watched(),
		kernel:   sandbox.KernelHolds(),
		memoryMB: sandbox.HostMemoryMB(),
		lanes:    width.Value,
	}) {
		fmt.Fprintln(stdout, "info  "+l)
	}
}

// limitHost is what of a host decides how its lane limits hold.
type limitHost struct {
	watched  bool // there are limits on this system
	kernel   bool // the kernel holds a sandbox's process limit here
	memoryMB int  // 0 when it cannot be told
	lanes    int
}

// limitLines is what doctor says of the limits of host h on the system s.
func limitLines(h adapter.Host, s limitHost) []string {
	if !s.watched {
		return []string{"lanes have no process or memory limit on this system: the limits need Linux"}
	}
	l := h.Limits()
	from := func(set int) string {
		if set != 0 {
			return "set in the host overlay"
		}
		return "default"
	}
	memory := from(h.LaneMemoryMB)
	if h.LaneMemoryMB == 0 && l.MemoryMB < sandbox.DefaultMemoryMB {
		memory += ", half the host's memory"
	}
	held := "only hyp's watch holds it (the kernel does too in a sandbox on Linux 5.14 or later, not for root)"
	if h.Sandbox == sandbox.Bubblewrap && s.kernel {
		held = "hyp's watch holds it, and the kernel does too, a quarter (at least 64) higher"
	}
	out := []string{
		fmt.Sprintf("lane process limit: %d processes and threads (%s); %s", l.Processes, from(h.LaneProcesses), held),
		fmt.Sprintf("lane memory limit: %d MiB (%s)", l.MemoryMB, memory),
	}
	if total := l.MemoryMB * s.lanes; s.memoryMB > 0 && total > s.memoryMB {
		out = append(out, fmt.Sprintf("this host's lanes (%d) at %d MiB each come to %d MiB, more than its %d MiB of memory: lower host.lane_memory_mb or host.lanes in this host's <project>.toml",
			s.lanes, l.MemoryMB, total, s.memoryMB))
	}
	return out
}

// doctorTrust says whether a claim would accept the agent-context files (ADR 0017). It runs
// the claim's own check, so it stops at the first file a claim would refuse. A check that
// cannot finish is reported as unknown, never as ok. An adapter that does not load is left to
// doctorRepo's line for it.
func doctorTrust(ctx context.Context, dir string, line doctorLine, stderr io.Writer) {
	a, adapterPath, err := loadProject(dir)
	if err != nil {
		return
	}
	err = claimContextDryRun(ctx, a, filepath.Dir(adapterPath), stderr)

	const rule = "the agent-context files are trusted"
	var prov *agentctx.ProvenanceError
	var mismatch *agentctx.BaseMismatchError
	switch {
	case err == nil:
		line(true, rule, "")
	case errors.As(err, &prov):
		line(false, fmt.Sprintf("%s: a claim is refused for %s at commit %s", rule, prov.File, prov.Commit),
			trustFix(prov))
	case errors.As(err, &mismatch):
		line(false, rule+": a claim is refused, "+mismatch.Error(),
			"if the local base is behind, fetch it (hyp fetch); if project.base has its own change to these files, bring that change to "+
				mismatch.DefaultBranch+" or set project.base to it\nthen run hyp doctor again")
	default:
		line(false, rule+": unknown, the check could not finish",
			err.Error()+"\na claim is refused until the check can finish")
	}
}

// claimContextDryRun is verifyClaimContext with the same repository and credentials a claim
// uses, on a copy of the claim's verdict cache: doctor writes nothing to the state directory.
func claimContextDryRun(ctx context.Context, a *adapter.Adapter, root string, stderr io.Writer) error {
	state, err := journal.DefaultRoot()
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "hyp-doctor-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	// A claim trusts what it verified before, so doctor reads the same cache. A cache that
	// cannot be copied only means everything is verified again.
	rel := filepath.Join(a.Project.Name, agentctx.CacheFileName)
	if cached, err := os.ReadFile(filepath.Join(state, rel)); err == nil {
		if err := os.MkdirAll(filepath.Join(tmp, a.Project.Name), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tmp, rel), cached, 0o600); err != nil {
			return err
		}
	}
	return checkContextAt(ctx, a, root, &journal.Journal{Root: tmp}, stderr)
}

// trustFix lists, in order, what makes a refused file trusted by the reviewed rule.
func trustFix(e *agentctx.ProvenanceError) string {
	return strings.Join([]string{
		"why: " + e.Reason,
		"1. first, have CODEOWNERS (.github/, root or docs/) on the default branch name an owner for the file, for example: /" + e.File + " @<owner>",
		"2. then, with that already merged, open a pull request into the default branch that changes " + e.File +
			"; its author must not be the approving owner (hyp push opens it as the App)",
		"3. have that owner approve the pull request on its final head (a later push needs a new approval)",
		"4. merge it, run hyp fetch, then run hyp doctor again: a claim names one file at a time",
		"instead of 2 and 3, an owner may push a commit that changes the file, signed with their own verified signature (not a merge or edit on github.com)",
	}, "\n")
}

// providerKeys prints one info line naming the provider API keys set on the host, never their
// values. A lane's launch removes them (lane.ProviderKeyVars); this tells the owner that the
// host has them, which would put any other tool run from it on metered billing. It never fails.
func providerKeys(stdout io.Writer) {
	var set []string
	for _, k := range lane.ProviderKeyVars {
		if os.Getenv(k) != "" {
			set = append(set, k)
		}
	}
	if len(set) == 0 {
		fmt.Fprintln(stdout, "info  no provider API key is set on the host")
		return
	}
	fmt.Fprintf(stdout, "info  provider API keys set on the host: %s (a lane's launch removes them)\n", strings.Join(set, ", "))
}

// specOnlyDrivers prints one info line per registered driver that carries the spec-only mark,
// whether or not the adapter names it. It never fails.
func specOnlyDrivers(stdout io.Writer) {
	for _, name := range driver.Names() {
		if driver.SpecOnly(name) {
			fmt.Fprintf(stdout, "info  %s: spec-only driver, never proven on a real run: a claim with it is refused\n", name)
		}
	}
}

// gitConfig reads the value git would use for key on github.com in dir's configuration
// (every scope), or "" when none is set. typ is "" or "bool".
func gitConfig(ctx context.Context, dir, key, typ string) string {
	args := []string{"-C", dir, "config"}
	if typ != "" {
		args = append(args, "--type="+typ)
	}
	args = append(args, "--get-urlmatch", key, githubURL)
	out, err := exec.CommandContext(ctx, "git", args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// credentialHelpers lists the credential helpers git runs for https://github.com in dir, in
// the order it runs them: every credential.helper and credential.https://github.com.helper
// in every scope, where an empty value drops the ones before it. It is empty when the list
// cannot be read.
func credentialHelpers(ctx context.Context, dir string) []string {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "config", "--get-regexp",
		`^credential\.(https://github\.com\.)?helper$`).Output()
	if err != nil {
		return nil
	}
	var hs []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimRight(l, "\r"); l == "" {
			continue
		}
		_, v, _ := strings.Cut(l, " ")
		if v == "" {
			hs = nil
			continue
		}
		hs = append(hs, v)
	}
	return hs
}

// isHypHelper reports whether a credential.helper value runs this program's credential
// command: "!hyp credential", "!gh-hyperion credential", or either by path.
func isHypHelper(v string) bool {
	if !strings.HasPrefix(v, "!") {
		return false
	}
	f := strings.Fields(v[1:])
	if len(f) != 2 || f[1] != "credential" {
		return false
	}
	switch filepath.Base(f[0]) {
	case "hyp", "gh-hyperion":
		return true
	}
	return false
}

// isGhWrapper reports whether the file at path is scripts/gh-wrapper (or a link to it).
func isGhWrapper(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := f.Read(head)
	return strings.HasPrefix(string(head[:n]), "#!") && strings.Contains(string(head[:n]), ghWrapperMarker)
}
