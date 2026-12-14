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
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// FileName is the adapter's name, in the project root.
const FileName = ".hyperion.toml"

// Harnesses are the harnesses an adapter may list in harness.order.
var Harnesses = []string{"claude", "agy"}

// Limits of the numeric keys.
const (
	MaxLanesLimit = 16
	MaxMinutes    = 24 * 60
)

// Adapter is a project's adapter file, with defaults applied.
type Adapter struct {
	Project     Project     `toml:"project" json:"project"`
	Commands    Commands    `toml:"commands" json:"commands"`
	Gates       Gates       `toml:"gates" json:"gates"`
	Harness     Harness     `toml:"harness" json:"harness"`
	Deadlines   Deadlines   `toml:"deadlines" json:"deadlines"`
	Attribution Attribution `toml:"attribution" json:"attribution"`
	Merge       Merge       `toml:"merge" json:"merge"`
	Rebase      Rebase      `toml:"rebase" json:"rebase"`
	Review      Review      `toml:"review" json:"review"`
	Claim       Claim       `toml:"claim" json:"claim"`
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
}

// Gates are the points where a human decides.
type Gates struct {
	Human []string `toml:"human" json:"human"` // labels the foreman never advances by itself
}

// Harness picks the agent harnesses.
type Harness struct {
	Order []string `toml:"order" json:"order"` // first available wins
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
}

// Claim names extra GitHub logins whose board items hyp claim may claim, in addition to the
// repository owner and the App.
type Claim struct {
	TrustedAuthors []string `toml:"trusted_authors" json:"trusted_authors"` // GitHub user or bot logins
}

// Defaults are the values of the keys a file may leave out. Name and Worktree depend on the
// project's directory and are filled in by Parse.
func Defaults() Adapter {
	return Adapter{
		Project:     Project{Base: "origin/main", MaxLanes: 1},
		Gates:       Gates{Human: []string{}},
		Harness:     Harness{Order: []string{"claude"}},
		Deadlines:   Deadlines{CIMinutes: 45, CIStartMinutes: 10, LaneTurnMinutes: 30},
		Attribution: Attribution{Enabled: true, Trailer: "Assisted-by", Bots: []string{}},
		Review:      Review{Reviewers: []string{}, Teams: []string{}},
		Claim:       Claim{TrustedAuthors: []string{}},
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

// Load finds the adapter above dir, then reads and checks it.
func Load(dir string) (*Adapter, string, error) {
	path, err := Find(dir)
	if err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, path, err
	}
	a, err := Parse(data, path)
	return a, path, err
}

// Parse reads and checks adapter text. path names the file in errors and its directory is
// the project root, which supplies the defaults for project.name and project.worktree.
func Parse(data []byte, path string) (*Adapter, error) {
	root := filepath.Dir(path)
	a := Defaults()
	md, err := toml.Decode(string(data), &a)
	if err != nil {
		var pe toml.ParseError
		if errors.As(err, &pe) {
			key := strings.ReplaceAll(pe.LastKey, " ", "")
			return nil, &Errors{File: path, List: []Error{{Key: key, Msg: fmt.Sprintf("line %d: %s", pe.Position.Line, pe.Message)}}}
		}
		if m := typeErr.FindStringSubmatch(err.Error()); m != nil {
			return nil, &Errors{File: path, List: []Error{{Key: m[2], Msg: fmt.Sprintf("line %s: %s", m[1], m[3])}}}
		}
		return nil, &Errors{File: path, List: []Error{{Msg: err.Error()}}}
	}
	errs := &Errors{File: path}
	for _, k := range md.Undecoded() {
		errs.List = append(errs.List, Error{Key: k.String(), Msg: "unknown key"})
	}
	if a.Project.Name == "" {
		a.Project.Name = filepath.Base(root)
	}
	if a.Project.Worktree == "" {
		a.Project.Worktree = "../" + a.Project.Name + "-{slug}"
	}
	a.validate(md, errs)
	if len(errs.List) > 0 {
		return nil, errs
	}
	return &a, nil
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
	if !strings.Contains(p.Worktree, "{slug}") {
		bad("project.worktree", "must contain {slug}, or two lanes would share a directory, got %q", p.Worktree)
	}
	for _, m := range holderPat.FindAllStringSubmatch(p.Worktree, -1) {
		if m[1] != "slug" && m[1] != "type" {
			bad("project.worktree", "unknown placeholder {%s}; use {slug} or {type}", m[1])
		}
	}
	if p.MaxLanes < 1 || p.MaxLanes > MaxLanesLimit {
		bad("project.max_lanes", "must be 1 to %d, got %d", MaxLanesLimit, p.MaxLanes)
	}

	c := a.Commands
	if strings.TrimSpace(c.Verify) == "" {
		bad("commands.verify", "is required: the command that must pass before a lane's turn ends as done")
	}
	for _, f := range []struct{ key, val string }{
		{"commands.verify", c.Verify}, {"commands.pre_pr", c.PrePR}, {"commands.scan", c.Scan},
		{"commands.deliver", c.Deliver}, {"commands.cleanup", c.Cleanup},
	} {
		if strings.ContainsAny(f.val, "\n\r") {
			bad(f.key, "must be one line")
		}
		if set(f.key) && f.key != "commands.verify" && strings.TrimSpace(f.val) == "" {
			bad(f.key, "is set but empty; leave the key out instead")
		}
	}

	seen := map[string]bool{}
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
}
