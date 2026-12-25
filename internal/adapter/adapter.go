// Package adapter loads and checks .hyperion.toml, the one file a project holds for
// Hyperion (docs/adapter.md; the schema is schema/adapter.json).
//
// Hyperion never knows how a project builds. The adapter names the project's own commands,
// gates and limits, and everything here is checked once, at load: a bad key is an error that
// names the key, and an unknown key is an error too, so a misspelling cannot silently fall
// back to a default.
package adapter

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// FileName is the adapter's name, in the project root.
const FileName = ".hyperion.toml"

// RootPlaceholder is the placeholder in commands.pre_pr, commands.verify and
// commands.cleanup that Hyperion expands to the project's main checkout.
const RootPlaceholder = "{root}"

// Harnesses are the harnesses an adapter may list in harness.order.
var Harnesses = []string{"claude", "agy"}

// ModelClasses are the model classes an adapter may map under [models.<harness>], in order
// from smallest to largest.
var ModelClasses = []string{"small", "medium", "large"}

// DefaultLabelsFile is the default path for labels.file, relative to the project root.
const DefaultLabelsFile = ".github/labels.yml"

// Limits of the numeric keys.
const (
	MaxLanesLimit            = 16
	MaxMinutes               = 24 * 60
	DefaultLargeMinRemaining = 30
)

// Adapter is a project's adapter file, with defaults applied.
type Adapter struct {
	Project     Project     `toml:"project" json:"project"`
	Commands    Commands    `toml:"commands" json:"commands"`
	Gates       Gates       `toml:"gates" json:"gates"`
	Harness     Harness     `toml:"harness" json:"harness"`
	Models      Models      `toml:"models" json:"models"`
	Deadlines   Deadlines   `toml:"deadlines" json:"deadlines"`
	Attribution Attribution `toml:"attribution" json:"attribution"`
	Merge       Merge       `toml:"merge" json:"merge"`
	Rebase      Rebase      `toml:"rebase" json:"rebase"`
	Review      Review      `toml:"review" json:"review"`
	Reviewer    Reviewer    `toml:"reviewer" json:"reviewer"`
	Claim       Claim       `toml:"claim" json:"claim"`
	Context     Context     `toml:"context" json:"context"`
	Brief       Brief       `toml:"brief" json:"brief"`
	Labels      Labels      `toml:"labels" json:"labels"`
	Lab         Lab         `toml:"lab" json:"lab"`
	Push        Push        `toml:"push" json:"push"`

	// Host, Overlay and Origins come from the per-host overlay (overlay.go) and only Load
	// fills them: Parse, which reads the adapter on the default branch, never sees it.
	Host    Host              `toml:"-" json:"host"`
	Overlay string            `toml:"-" json:"overlay,omitempty"`      // the overlay file that was read, if any
	Origins map[string]string `toml:"-" json:"host_origins,omitempty"` // host key -> file it came from
	// ReviewerFrom says where review.reviewer came from: the adapter file's path when it sets
	// the key, else "default". Set by Load; empty on an Adapter that was only parsed.
	ReviewerFrom string `toml:"-" json:"-"`
}

// Project says where work is kept and where lanes run.
type Project struct {
	Name     string `toml:"name" json:"name"`         // journal and display name; default: the root directory's name
	Board    string `toml:"board" json:"board"`       // GitHub Project, "owner/number"
	Base     string `toml:"base" json:"base"`         // what a lane's branch starts from
	Worktree string `toml:"worktree" json:"worktree"` // lane worktree path, relative to the root
	MaxLanes int    `toml:"max_lanes" json:"max_lanes"`
}

// Commands are the project's own entry points. Hyperion only calls them.
type Commands struct {
	Verify  string `toml:"verify" json:"verify"`
	PrePR   string `toml:"pre_pr" json:"pre_pr"`
	Scan    string `toml:"scan" json:"scan"`
	Deliver string `toml:"deliver" json:"deliver"`
	Cleanup string `toml:"cleanup" json:"cleanup"`
	// LaneAllow is the command prefixes a headless lane may run beyond its own
	// (docs/adr/0032-commands-a-headless-lane-may-run.md).
	LaneAllow []string `toml:"lane_allow" json:"lane_allow"`
}

// Gates are the points where a human decides.
type Gates struct {
	Human []string `toml:"human" json:"human"` // labels the foreman never advances by itself
}

// Harness picks the agent harnesses.
type Harness struct {
	Order []string `toml:"order" json:"order"` // first available wins
}

// Models maps model classes (small, medium, large) to concrete model names per harness and
// configures opt-in model-class routing. An omitted class falls back to the nearest mapped
// class for that harness.
type Models struct {
	Route             bool     `toml:"route" json:"route"`                             // opt in to deterministic model-class routing (default: false)
	LargeMinRemaining int      `toml:"large_min_remaining" json:"large_min_remaining"` // minimum remaining quota % (0-100) for routed large claims (default: 30)
	Claude            ModelSet `toml:"claude" json:"claude"`
	Agy               ModelSet `toml:"agy" json:"agy"`
}

// ModelSet maps small, medium and large to concrete model names for one harness.
type ModelSet struct {
	Small  string `toml:"small" json:"small"`
	Medium string `toml:"medium" json:"medium"`
	Large  string `toml:"large" json:"large"`
}

// ForHarness returns the ModelSet configured for harness ("claude" or "agy"), or an empty
// ModelSet for an unknown harness.
func (m Models) ForHarness(harness string) ModelSet {
	switch harness {
	case "claude":
		return m.Claude
	case "agy":
		return m.Agy
	default:
		return ModelSet{}
	}
}

// Deadlines bound every wait.
type Deadlines struct {
	CIMinutes       int `toml:"ci_minutes" json:"ci_minutes"`
	CIStartMinutes  int `toml:"ci_start_minutes" json:"ci_start_minutes"`
	LaneTurnMinutes int `toml:"lane_turn_minutes" json:"lane_turn_minutes"`
}

// Attribution is the project's policy for AI-assisted commits (docs/adr/0001-ai-attribution.md).
type Attribution struct {
	Enabled       bool     `toml:"enabled" json:"enabled"`
	Trailer       string   `toml:"trailer" json:"trailer"`
	Bots          []string `toml:"bots" json:"bots"`
	HumanCoauthor string   `toml:"human_coauthor" json:"human_coauthor"`
}

// MergeMethods are the methods merge.auto may name, as GitHub calls them.
var MergeMethods = []string{"squash", "merge", "rebase"}

// Merge says whether Hyperion may arm GitHub's auto-merge on its own pull requests
// (docs/adr/0008-auto-merge.md). The merge itself is GitHub's.
type Merge struct {
	Auto string `toml:"auto" json:"auto"` // "squash", "merge" or "rebase"; empty: off
}

// Rebase says whether the foreman may call hyp rebase on out-of-date pull requests. Until
// lanes run sandboxed (docs/adr/0003-agent-credentials.md), hyp rebase runs commands.verify
// (the lane's code) as the user holding the App key, so the owner opts in here; default is
// off.
type Rebase struct {
	Auto bool `toml:"auto" json:"auto"` // default: false
}

// Review names who hyp push asks to review a lane's pull request, each time it opens one
// and each time it updates one.
type Review struct {
	Reviewers []string `toml:"reviewers" json:"reviewers"` // GitHub user logins
	Teams     []string `toml:"teams" json:"teams"`         // team slugs in the repository's organization
	Reviewer  string   `toml:"reviewer" json:"reviewer"`   // the tier M reviewer: "none" (default) or "<harness>:<model>"
}

// ReviewerNone is the value of review.reviewer that turns the tier M reviewer off. It is the
// default: off is a choice, not a gap.
const ReviewerNone = "none"

// ReviewerSetting splits review.reviewer into the reviewer's harness and model. on is false
// for "none" (or an empty value, which only a hand-built Adapter has).
func (r Review) ReviewerSetting() (harness, model string, on bool) {
	if r.Reviewer == "" || r.Reviewer == ReviewerNone {
		return "", "", false
	}
	harness, model, _ = strings.Cut(r.Reviewer, ":")
	return harness, model, true
}

// Reviewer turns on the tier M reviewer (docs/adr/0023-prove-a-lane-by-tier.md): one fresh,
// toolless model session that reads a lane's head commit once before the push. It is read
// from the default branch, so a lane cannot weaken its own review. Whether it runs, and on
// which model, is review.reviewer; this table holds its limits only.
type Reviewer struct {
	TimeoutMinutes int `toml:"timeout_minutes" json:"timeout_minutes"` // the longest one review may take
	BudgetUSD      int `toml:"budget_usd" json:"budget_usd"`           // the most one review may spend, in whole dollars
	WeeklyCap      int `toml:"weekly_cap" json:"weekly_cap"`           // reviews that may run in any seven days
}

// Reviewer limits and defaults.
const (
	MaxReviewerWeeklyCap = 1000
	MaxReviewerBudgetUSD = 50
)

// Claim names extra GitHub logins whose board items hyp claim may claim, in addition to the
// repository owner and the App.
type Claim struct {
	TrustedAuthors []string `toml:"trusted_authors" json:"trusted_authors"` // GitHub user or bot logins
}

// Context adds project-specific agent-context file globs on top of Hyperion's built-in set
// (docs/adr/0017-agent-context-trust.md). Read from the default branch through GitHub, never
// from a worktree or local checkout; the adapter may add globs and never remove any.
type Context struct {
	Extra []string `toml:"extra" json:"extra"` // repository-relative globs
}

// Brief sets what goes into a lane's brief beyond the item.
type Brief struct {
	Habits string `toml:"habits" json:"habits"` // "ab" (half of the lanes, by item), "on" or "off" for every lane; default: "ab"
}

// Labels configures repository label synchronisation (hyp labels sync).
type Labels struct {
	File string `toml:"file" json:"file"` // path to the reviewed label file, relative to the project root
}

// Push says what hyp push checks before anything leaves the host.
type Push struct {
	// DenyList turns the host's deny list on for this project. hyp push reads it from the
	// default branch (DenyListOn), so a lane cannot turn it off.
	DenyList bool `toml:"deny_list" json:"deny_list"` // default: false
}

// DenyListOn reads push.deny_list alone from adapter text. Nothing else is checked, so a key
// this binary does not know, or a mistake elsewhere in the file, does not change the answer.
// Text that cannot be decoded is an error: whether the list applies is then unknown.
func DenyListOn(data []byte) (bool, error) {
	var f struct {
		Push Push `toml:"push"`
	}
	if _, err := toml.Decode(string(data), &f); err != nil {
		return false, decodeError(err, FileName)
	}
	return f.Push.DenyList, nil
}

// Lab holds switches for what is still changing.
type Lab struct {
	LaneRunner   string `toml:"lane_runner" json:"lane_runner"`   // how a lane runs: "headless", the default and the only value
	Conversation bool   `toml:"conversation" json:"conversation"` // whether /hyp offers the operator intercepts (ADR 0024); default: false
}

// The values of lab.lane_runner.
const (
	RunnerPane     = "pane"     // the harness's own terminal UI: removed, and refused (ADR 0035)
	RunnerHeadless = "headless" // each turn as `claude -p`, its stream in the state directory
)

// Defaults are the values of the keys a file may leave out. Name and Worktree depend on the
// project's directory and are filled in by Parse.
func Defaults() Adapter {
	return Adapter{
		Project:     Project{Base: "origin/main", MaxLanes: 1},
		Commands:    Commands{LaneAllow: []string{}},
		Gates:       Gates{Human: []string{}},
		Harness:     Harness{Order: []string{"claude"}},
		Models:      Models{LargeMinRemaining: DefaultLargeMinRemaining},
		Deadlines:   Deadlines{CIMinutes: 45, CIStartMinutes: 10, LaneTurnMinutes: 30},
		Attribution: Attribution{Enabled: true, Trailer: "Assisted-by", Bots: []string{}},
		Review:      Review{Reviewers: []string{}, Teams: []string{}, Reviewer: ReviewerNone},
		Reviewer:    Reviewer{TimeoutMinutes: 10, BudgetUSD: 1, WeeklyCap: 20},
		Claim:       Claim{TrustedAuthors: []string{}},
		Context:     Context{Extra: []string{}},
		Brief:       Brief{Habits: "ab"},
		Labels:      Labels{File: DefaultLabelsFile},
		Lab:         Lab{LaneRunner: RunnerHeadless},
	}
}

// Error is one problem with the file, named by its key ("project.max_lanes").
type Error struct{ Key, Msg string }

// Errors is every problem found in a file, in the order found.
type Errors struct {
	File string
	List []Error
}

func (e *Errors) Error() string {
	lines := make([]string, len(e.List))
	for i, p := range e.List {
		if p.Key == "" {
			lines[i] = e.File + ": " + p.Msg
		} else {
			lines[i] = e.File + ": " + p.Key + ": " + p.Msg
		}
	}
	return strings.Join(lines, "\n")
}

// NotFoundError is returned when no adapter lies between dir and the repository root.
type NotFoundError struct{ Dir string }

func (e *NotFoundError) Error() string {
	return fmt.Sprintf("no %s in %s or any directory above it up to the repository root", FileName, e.Dir)
}

// Find walks up from dir to the repository root (the first directory holding .git, a
// directory or, in a linked worktree, a file) and returns the adapter's path. The root's own
// adapter counts; nothing above the root does.
func Find(dir string) (string, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	start := d
	for {
		p := filepath.Join(d, FileName)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return "", &NotFoundError{Dir: start}
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", &NotFoundError{Dir: start}
		}
		d = parent
	}
}

// Load finds the adapter above dir, then reads and checks it, and lets this host's overlay
// (<project>.toml, found through internal/home) set the host keys (ADR 0019). Only the
// checkout's adapter goes through here; a read of the default branch uses Parse and never
// sees the overlay.
func Load(dir string) (*Adapter, string, error) {
	return load(dir, hostOverlay)
}

// Parse reads and checks adapter text. path names the file in errors and its directory is
// the project root, which supplies the defaults for project.name and project.worktree.
func Parse(data []byte, path string) (*Adapter, error) {
	a, _, err := parse(data, path)
	return a, err
}

// decodeError turns an error from toml.Decode into an Errors naming file.
func decodeError(err error, file string) error {
	var pe toml.ParseError
	if errors.As(err, &pe) {
		key := strings.ReplaceAll(pe.LastKey, " ", "")
		return &Errors{File: file, List: []Error{{Key: key, Msg: fmt.Sprintf("line %d: %s", pe.Position.Line, pe.Message)}}}
	}
	if m := typeErr.FindStringSubmatch(err.Error()); m != nil {
		return &Errors{File: file, List: []Error{{Key: m[2], Msg: fmt.Sprintf("line %s: %s", m[1], m[3])}}}
	}
	return &Errors{File: file, List: []Error{{Msg: err.Error()}}}
}

// parse is Parse that also returns the decode, to tell which keys the file set.
func parse(data []byte, path string) (*Adapter, toml.MetaData, error) {
	root := filepath.Dir(path)
	a := Defaults()
	md, err := toml.Decode(string(data), &a)
	if err != nil {
		return nil, md, decodeError(err, path)
	}
	errs := &Errors{File: path}
	for _, k := range md.Undecoded() {
		msg := "unknown key"
		if k.String() == "reviewer.model" {
			msg = `unknown key; it is retired: name the reviewer in [review] with reviewer = "<harness>:<model>", or "none" to turn it off`
		}
		errs.List = append(errs.List, Error{Key: k.String(), Msg: msg})
	}
	if a.Project.Name == "" {
		a.Project.Name = filepath.Base(root)
	}
	if a.Project.Worktree == "" {
		a.Project.Worktree = "../" + a.Project.Name + "-{slug}"
	}
	a.validate(md, errs)
	if len(errs.List) > 0 {
		return nil, md, errs
	}
	return &a, md, nil
}

// checkWorktree checks a lane worktree path template: it needs {slug}, so two lanes never
// share a directory, and allows no placeholder but {slug} and {type}.
func checkWorktree(key, w string, bad func(key, format string, args ...any)) {
	if !strings.Contains(w, "{slug}") {
		bad(key, "must contain {slug}, or two lanes would share a directory, got %q", w)
	}
	for _, m := range holderPat.FindAllStringSubmatch(w, -1) {
		if m[1] != "slug" && m[1] != "type" {
			bad(key, "unknown placeholder {%s}; use {slug} or {type}", m[1])
		}
	}
}

var (
	namePat        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	boardPat       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[1-9][0-9]*$`)
	trailerPat     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*$`)
	emailPat       = regexp.MustCompile(`^[^\s<>@]+@[^\s<>@]+\.[^\s<>@]+$`)
	coauthPat      = regexp.MustCompile(`^[^<>\n]+ <[^\s<>@]+@[^\s<>@]+\.[^\s<>@]+>$`)
	loginPat       = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9]|-[A-Za-z0-9]){0,38}$`)
	authorLoginPat = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9]|-[A-Za-z0-9]){0,38}(?:\[bot\])?$`)
	teamPat        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
	modelPat       = regexp.MustCompile(`^[^\s:]+$`)
	typeErr        = regexp.MustCompile(`^toml: line (\d+) \(last key "([^"]+)"\): (.*)$`)
	holderPat      = regexp.MustCompile(`\{([^{}]*)\}`)
)

func (a *Adapter) validate(md toml.MetaData, errs *Errors) {
	bad := func(key, format string, args ...any) {
		errs.List = append(errs.List, Error{Key: key, Msg: fmt.Sprintf(format, args...)})
	}
	set := func(key string) bool { return md.IsDefined(strings.Split(key, ".")...) }

	p := a.Project
	if len(p.Name) > 100 || !namePat.MatchString(p.Name) {
		hint := ""
		if !set("project.name") {
			hint = " (taken from the directory name; set project.name)"
		}
		bad("project.name", "must be letters, digits, '.', '_' or '-' (at most 100), got %q%s", p.Name, hint)
	}
	if !boardPat.MatchString(p.Board) {
		if p.Board == "" {
			bad("project.board", `is required: the GitHub Project as "owner/number"`)
		} else {
			bad("project.board", `must look like "owner/3" (owner, '/', project number), got %q`, p.Board)
		}
	}
	if strings.TrimSpace(p.Base) == "" || strings.ContainsAny(p.Base, " \t\r\n") {
		bad("project.base", "must be a git ref without spaces, got %q", p.Base)
	}
	checkWorktree("project.worktree", p.Worktree, bad)
	if p.MaxLanes < 1 || p.MaxLanes > MaxLanesLimit {
		bad("project.max_lanes", "must be 1 to %d, got %d", MaxLanesLimit, p.MaxLanes)
	}

	c := a.Commands
	if strings.TrimSpace(c.Verify) == "" {
		bad("commands.verify", "is required: the command that must pass before a lane's turn ends as done")
	}
	for _, f := range []struct {
		key, val  string
		allowRoot bool
	}{
		{"commands.verify", c.Verify, true}, {"commands.pre_pr", c.PrePR, true}, {"commands.scan", c.Scan, false},
		{"commands.deliver", c.Deliver, false}, {"commands.cleanup", c.Cleanup, true},
	} {
		if strings.ContainsAny(f.val, "\n\r") {
			bad(f.key, "must be one line")
		}
		if set(f.key) && f.key != "commands.verify" && strings.TrimSpace(f.val) == "" {
			bad(f.key, "is set but empty; leave the key out instead")
		}
		if strings.Contains(f.val, RootPlaceholder) {
			if !f.allowRoot {
				if f.key == "commands.scan" {
					bad(f.key, "%s is not expanded here; commands.scan already runs in the project root", RootPlaceholder)
				} else {
					bad(f.key, "%s is not expanded in %s", RootPlaceholder, f.key)
				}
			} else if _, err := parseRootRefs(f.val); err != nil {
				bad(f.key, "%s", err)
			}
		}
	}

	seen := map[string]bool{}
	for i, e := range c.LaneAllow {
		key, entry := fmt.Sprintf("commands.lane_allow[%d]", i), strings.TrimSpace(e)
		if reason := laneAllowRefusal(e); reason != "" {
			bad(key, "%s, got %q", reason, e)
		} else if seen[entry] {
			bad(key, "is repeated, got %q", e)
		}
		seen[entry] = true
	}

	seen = map[string]bool{}
	for i, l := range a.Gates.Human {
		switch {
		case strings.TrimSpace(l) == "" || strings.ContainsAny(l, "\n,"):
			bad(fmt.Sprintf("gates.human[%d]", i), "must be a label without commas, got %q", l)
		case seen[l]:
			bad(fmt.Sprintf("gates.human[%d]", i), "duplicate label %q", l)
		}
		seen[l] = true
	}

	if len(a.Harness.Order) == 0 {
		bad("harness.order", "must list at least one harness of %s", strings.Join(Harnesses, ", "))
	}
	seen = map[string]bool{}
	for i, h := range a.Harness.Order {
		switch {
		case !slices.Contains(Harnesses, h):
			bad(fmt.Sprintf("harness.order[%d]", i), "unknown harness %q; use one of %s", h, strings.Join(Harnesses, ", "))
		case seen[h]:
			bad(fmt.Sprintf("harness.order[%d]", i), "duplicate harness %q", h)
		}
		seen[h] = true
	}

	if a.Models.LargeMinRemaining < 0 || a.Models.LargeMinRemaining > 100 {
		bad("models.large_min_remaining", "must be 0 to 100, got %d", a.Models.LargeMinRemaining)
	}
	for _, h := range []struct {
		name string
		set  ModelSet
	}{
		{"claude", a.Models.Claude},
		{"agy", a.Models.Agy},
	} {
		for _, c := range []struct {
			name, val string
		}{
			{"small", h.set.Small},
			{"medium", h.set.Medium},
			{"large", h.set.Large},
		} {
			key := "models." + h.name + "." + c.name
			if set(key) || c.val != "" {
				if strings.TrimSpace(c.val) == "" {
					bad(key, "is set but empty; leave the key out instead")
				} else if !modelPat.MatchString(c.val) {
					bad(key, "must be one word with no spaces or ':', got %q", c.val)
				}
			}
		}
	}

	d := a.Deadlines
	for _, f := range []struct {
		key string
		val int
	}{
		{"deadlines.ci_minutes", d.CIMinutes}, {"deadlines.ci_start_minutes", d.CIStartMinutes},
		{"deadlines.lane_turn_minutes", d.LaneTurnMinutes},
	} {
		if f.val < 1 || f.val > MaxMinutes {
			bad(f.key, "must be 1 to %d minutes, got %d", MaxMinutes, f.val)
		}
	}
	if d.CIStartMinutes >= 1 && d.CIMinutes >= 1 && d.CIStartMinutes > d.CIMinutes {
		bad("deadlines.ci_start_minutes", "must not exceed deadlines.ci_minutes (%d), got %d", d.CIMinutes, d.CIStartMinutes)
	}

	if m := a.Merge.Auto; m != "" && !slices.Contains(MergeMethods, m) {
		bad("merge.auto", "must be one of %s, or left out to turn auto-merge off, got %q", strings.Join(MergeMethods, ", "), m)
	}

	seen = map[string]bool{}
	for i, r := range a.Review.Reviewers {
		switch {
		case !loginPat.MatchString(r):
			bad(fmt.Sprintf("review.reviewers[%d]", i), "must be a GitHub user login (letters, digits and single '-', at most 39), got %q", r)
		case seen[strings.ToLower(r)]:
			bad(fmt.Sprintf("review.reviewers[%d]", i), "duplicate login %q", r)
		}
		seen[strings.ToLower(r)] = true
	}
	seen = map[string]bool{}
	for i, r := range a.Review.Teams {
		switch {
		case !teamPat.MatchString(r):
			bad(fmt.Sprintf("review.teams[%d]", i), "must be a team slug (letters, digits, '-', '_', '.'), got %q", r)
		case seen[strings.ToLower(r)]:
			bad(fmt.Sprintf("review.teams[%d]", i), "duplicate team %q", r)
		}
		seen[strings.ToLower(r)] = true
	}

	seen = map[string]bool{}
	for i, login := range a.Claim.TrustedAuthors {
		switch {
		case !authorLoginPat.MatchString(login):
			bad(fmt.Sprintf("claim.trusted_authors[%d]", i), "must be a GitHub login (letters, digits and single '-', at most 39, with optional [bot]), got %q", login)
		case seen[strings.ToLower(login)]:
			bad(fmt.Sprintf("claim.trusted_authors[%d]", i), "duplicate login %q", login)
		}
		seen[strings.ToLower(login)] = true
	}

	t := a.Attribution
	if !trailerPat.MatchString(t.Trailer) {
		bad("attribution.trailer", "must be a git trailer key (letters, digits, '-'), got %q", t.Trailer)
	}
	seen = map[string]bool{}
	for i, b := range t.Bots {
		switch {
		case !emailPat.MatchString(b):
			bad(fmt.Sprintf("attribution.bots[%d]", i), "must be an author email address, got %q", b)
		case seen[strings.ToLower(b)]:
			bad(fmt.Sprintf("attribution.bots[%d]", i), "duplicate address %q", b)
		}
		seen[strings.ToLower(b)] = true
	}
	if t.HumanCoauthor != "" && !coauthPat.MatchString(t.HumanCoauthor) {
		bad("attribution.human_coauthor", `must look like "Name <email>", got %q`, t.HumanCoauthor)
	}

	rv := a.Reviewer
	if v := a.Review.Reviewer; v != ReviewerNone {
		h, m, _ := strings.Cut(v, ":")
		if !slices.Contains(Harnesses, h) || !modelPat.MatchString(m) {
			bad("review.reviewer", `must be "none" or "<harness>:<model>" (a harness of %s, a colon, and a model: one word, no spaces), got %q`, strings.Join(Harnesses, ", "), v)
		}
	}
	if rv.TimeoutMinutes < 1 || rv.TimeoutMinutes > MaxMinutes {
		bad("reviewer.timeout_minutes", "must be 1 to %d minutes, got %d", MaxMinutes, rv.TimeoutMinutes)
	}
	if rv.BudgetUSD < 1 || rv.BudgetUSD > MaxReviewerBudgetUSD {
		bad("reviewer.budget_usd", "must be 1 to %d dollars, got %d", MaxReviewerBudgetUSD, rv.BudgetUSD)
	}
	if rv.WeeklyCap < 1 || rv.WeeklyCap > MaxReviewerWeeklyCap {
		bad("reviewer.weekly_cap", "must be 1 to %d, got %d", MaxReviewerWeeklyCap, rv.WeeklyCap)
	}

	switch a.Brief.Habits {
	case "ab", "on", "off":
	default:
		bad("brief.habits", `must be "ab", "on" or "off", got %q`, a.Brief.Habits)
	}

	seen = map[string]bool{}
	for i, g := range a.Context.Extra {
		switch {
		case strings.TrimSpace(g) == "" || strings.ContainsAny(g, "\r\n\x00") || strings.TrimSpace(g) != g:
			bad(fmt.Sprintf("context.extra[%d]", i), "must be a single-line glob without leading or trailing spaces, got %q", g)
		case strings.HasPrefix(g, "!"):
			bad(fmt.Sprintf("context.extra[%d]", i), "cannot remove or negate built-in globs (leading '!' is not allowed), got %q", g)
		case filepath.IsAbs(g) || strings.HasPrefix(g, "/") || strings.HasPrefix(g, "\\") || hasParentSegment(filepath.ToSlash(g)):
			bad(fmt.Sprintf("context.extra[%d]", i), "must be a relative glob inside the project root, got %q", g)
		case !validContextGlob(g):
			bad(fmt.Sprintf("context.extra[%d]", i), "invalid glob pattern %q", g)
		case seen[g]:
			bad(fmt.Sprintf("context.extra[%d]", i), "duplicate glob %q", g)
		}
		seen[g] = true
	}

	switch r := a.Lab.LaneRunner; r {
	case RunnerHeadless:
	case RunnerPane:
		bad("lab.lane_runner", "%q was removed (docs/adr/0035): delete this line, as lanes run headless; work a harness with no headless mode with hyp claim --self", r)
	default:
		bad("lab.lane_runner", "must be %q, got %q", RunnerHeadless, r)
	}

	if f := a.Labels.File; strings.TrimSpace(f) == "" || strings.ContainsAny(f, "\r\n\x00") {
		bad("labels.file", "must be a single-line path, got %q", f)
	} else if filepath.IsAbs(f) || strings.HasPrefix(f, "/") || strings.HasPrefix(f, "\\") || hasParentSegment(filepath.ToSlash(f)) {
		bad("labels.file", "must be a relative path inside the project root, got %q", f)
	}
}

// laneAllowRefusal is why entry cannot be a commands.lane_allow prefix, or "" when it can.
// An entry becomes a rule that allows whatever follows it, so it must be the plain words of a
// command: at least two, since one word would allow a program with any arguments, and no
// shell syntax, quoted or not.
func laneAllowRefusal(entry string) string {
	switch {
	case strings.TrimSpace(entry) == "":
		return "is empty"
	case strings.ContainsAny(entry, "\n\r"):
		return "must be one line"
	case strings.Contains(entry, RootPlaceholder):
		return "must not hold " + RootPlaceholder + ", which is not expanded here"
	}
	for _, s := range []struct{ chars, what string }{
		{"$`", "a substitution"},
		{";|&", "a shell operator"},
		{"<>", "a redirect"},
		{"*?[]", "a wildcard"},
		{"()", "a parenthesis"},
		{`\`, "a backslash"},
	} {
		if strings.ContainsAny(entry, s.chars) {
			return "must not hold " + s.what
		}
	}
	if len(strings.Fields(entry)) < 2 {
		return "is a single word, which would allow that program with any arguments"
	}
	return ""
}

// ExpandRoot expands every {root} placeholder in command to the resolved path of root (the
// project's main checkout), checking that every {root} starts a path and that every path
// named under {root} stays inside root (lexically and after following symlinks). A command
// with no {root} is returned unchanged.
func ExpandRoot(command, root string) (string, error) {
	if !strings.Contains(command, RootPlaceholder) {
		return command, nil
	}
	refs, err := parseRootRefs(command)
	if err != nil {
		return "", err
	}
	if len(refs) == 0 {
		return command, nil
	}
	if strings.TrimSpace(root) == "" {
		return "", errors.New("cannot expand {root}: project root is empty")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("cannot resolve project root %q: %w", root, err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("cannot resolve project root %q: %w", root, err)
	}
	st, err := os.Stat(realRoot)
	if err != nil {
		return "", fmt.Errorf("cannot stat project root %q: %w", root, err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("project root %q is not a directory", root)
	}
	for _, r := range refs {
		if err := checkPathWithinRoot(realRoot, r.tail); err != nil {
			return "", err
		}
	}
	var b strings.Builder
	last := 0
	for _, r := range refs {
		b.WriteString(command[last:r.start])
		b.WriteString(formatRootForQuote(realRoot, r.quote))
		last = r.end
	}
	b.WriteString(command[last:])
	return b.String(), nil
}

type rootRef struct {
	start int
	end   int
	quote byte
	tail  string
}

type subFrame struct {
	quote  byte
	parens int
}

func isWordSep(b byte) bool {
	switch b {
	case ' ', '\t', ';', '&', '|', '(', ')', '<', '>', '`', '\n', '\r':
		return true
	}
	return false
}

func isPathStartSep(b byte) bool {
	return isWordSep(b) || b == '=' || b == ':'
}

func isQuotedOp(b byte) bool {
	switch b {
	case ';', '&', '|', '(', ')', '<', '>', '`', ':', '\n', '\r':
		return true
	}
	return false
}

func isDoubleQuoteEscapable(b byte) bool {
	switch b {
	case '\\', '"', '$', '`':
		return true
	}
	return false
}

// parseRootRefs finds every unescaped {root} in cmd, tracking POSIX shell quoting and $(...)
// command substitution, and checks each reference lexically: {root} must start a path, must
// stand alone or be followed by '/', and any path under {root}/ must have no '..' segment.
func parseRootRefs(cmd string) ([]rootRef, error) {
	var refs []rootRef
	var quote byte
	var sub []subFrame
	atPathStart := true

	for i := 0; i < len(cmd); {
		b := cmd[i]
		if quote == 0 && b == '\\' {
			atPathStart = false
			if i+1 < len(cmd) {
				i += 2
			} else {
				i++
			}
			continue
		}
		if quote == '"' && b == '\\' {
			atPathStart = false
			if i+1 < len(cmd) && isDoubleQuoteEscapable(cmd[i+1]) {
				i += 2
			} else {
				i++
			}
			continue
		}
		if quote != '\'' && b == '$' && i+1 < len(cmd) && cmd[i+1] == '(' {
			sub = append(sub, subFrame{quote: quote})
			quote = 0
			atPathStart = true
			i += 2
			continue
		}
		if quote == 0 && len(sub) > 0 {
			if b == '(' {
				sub[len(sub)-1].parens++
				atPathStart = true
				i++
				continue
			}
			if b == ')' {
				if sub[len(sub)-1].parens > 0 {
					sub[len(sub)-1].parens--
				} else {
					quote = sub[len(sub)-1].quote
					sub = sub[:len(sub)-1]
				}
				atPathStart = false
				i++
				continue
			}
		}
		if quote == 0 && (b == '\'' || b == '"') {
			quote = b
			i++
			continue
		}
		if quote != 0 && b == quote {
			quote = 0
			atPathStart = false
			i++
			continue
		}
		if strings.HasPrefix(cmd[i:], RootPlaceholder) {
			if !atPathStart {
				return nil, fmt.Errorf("%s must start a path, not follow another path or word", RootPlaceholder)
			}
			end := i + len(RootPlaceholder)
			tail := scanRootTail(cmd, end, quote)
			if err := checkLexicalTail(tail); err != nil {
				return nil, err
			}
			refs = append(refs, rootRef{start: i, end: end, quote: quote, tail: tail})
			atPathStart = false
			i = end
			continue
		}
		atPathStart = isPathStartSep(b)
		i++
	}
	return refs, nil
}

// scanRootTail reads the unescaped remainder of the shell word (or quoted path) after {root}.
func scanRootTail(cmd string, start int, quote byte) string {
	var b strings.Builder
	q := quote
	for k := start; k < len(cmd); {
		c := cmd[k]
		switch q {
		case '\'':
			if c == '\'' {
				q = 0
				k++
				continue
			}
			if isQuotedOp(c) || (b.Len() == 0 && (c == ' ' || c == '\t')) {
				return strings.TrimRight(b.String(), " \t")
			}
			b.WriteByte(c)
			k++
		case '"':
			if c == '"' {
				q = 0
				k++
				continue
			}
			if c == '\\' && k+1 < len(cmd) && isDoubleQuoteEscapable(cmd[k+1]) {
				b.WriteByte(cmd[k+1])
				k += 2
				continue
			}
			if isQuotedOp(c) || (b.Len() == 0 && (c == ' ' || c == '\t')) {
				return strings.TrimRight(b.String(), " \t")
			}
			b.WriteByte(c)
			k++
		default:
			if isWordSep(c) || c == ':' {
				return b.String()
			}
			if c == '\'' || c == '"' {
				q = c
				k++
				continue
			}
			if c == '\\' && k+1 < len(cmd) {
				b.WriteByte(cmd[k+1])
				k += 2
				continue
			}
			b.WriteByte(c)
			k++
		}
	}
	return strings.TrimRight(b.String(), " \t")
}

func checkLexicalTail(tail string) error {
	if tail == "" {
		return nil
	}
	if strings.ContainsRune(tail, '\x00') {
		return fmt.Errorf("path %q contains a null byte", RootPlaceholder+tail)
	}
	if !strings.HasPrefix(tail, "/") {
		return fmt.Errorf("%s must stand alone or be followed by '/', got %q", RootPlaceholder, RootPlaceholder+tail)
	}
	rel := strings.TrimLeft(tail, "/")
	if hasParentSegment(rel) {
		return fmt.Errorf("path %q leaves the project root ('..' is not allowed)", RootPlaceholder+tail)
	}
	if i := strings.IndexAny(rel, " \t"); i >= 0 && hasParentSegment(rel[:i]) {
		return fmt.Errorf("path %q leaves the project root ('..' is not allowed)", RootPlaceholder+tail)
	}
	return nil
}

func hasParentSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func validContextGlob(g string) bool {
	trimmed := strings.TrimSuffix(g, "/")
	if trimmed == "" {
		return false
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "**" {
			continue
		}
		if _, err := path.Match(seg, ""); err != nil {
			return false
		}
	}
	return true
}

// checkPathWithinRoot walks every existing component of tail under realRoot and refuses any
// symlink that resolves outside realRoot or cannot be resolved.
func checkPathWithinRoot(realRoot, tail string) error {
	rel := strings.TrimLeft(tail, "/")
	if rel == "" {
		return nil
	}
	if err := walkWithinRoot(realRoot, rel, RootPlaceholder+tail); err != nil {
		return err
	}
	if i := strings.IndexAny(rel, " \t"); i > 0 {
		first := rel[:i]
		if _, err := os.Lstat(filepath.Join(realRoot, filepath.FromSlash(rel))); errors.Is(err, os.ErrNotExist) {
			if err := walkWithinRoot(realRoot, first, RootPlaceholder+"/"+first); err != nil {
				return err
			}
		}
	}
	return nil
}

func walkWithinRoot(realRoot, rel, display string) error {
	cur := realRoot
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." {
			continue
		}
		next := filepath.Join(cur, seg)
		fi, err := os.Lstat(next)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("path %q cannot be checked: %w", display, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			resolved, err := filepath.EvalSymlinks(next)
			if err != nil {
				return fmt.Errorf("path %q is a symlink that cannot be resolved inside the project root: %w", display, err)
			}
			if !isWithinRoot(realRoot, resolved) {
				return fmt.Errorf("path %q resolves outside the project root (%s)", display, realRoot)
			}
			cur = resolved
			continue
		}
		cur = next
	}
	return nil
}

func isWithinRoot(realRoot, target string) bool {
	rel, err := filepath.Rel(realRoot, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func formatRootForQuote(realRoot string, quote byte) string {
	switch quote {
	case '\'':
		return strings.ReplaceAll(realRoot, "'", `'\''`)
	case '"':
		var b strings.Builder
		for i := 0; i < len(realRoot); i++ {
			c := realRoot[i]
			if isDoubleQuoteEscapable(c) {
				b.WriteByte('\\')
			}
			b.WriteByte(c)
		}
		return b.String()
	default:
		if isShellSafePath(realRoot) {
			return realRoot
		}
		return "'" + strings.ReplaceAll(realRoot, "'", `'\''`) + "'"
	}
}

func isShellSafePath(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '/' || c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}
