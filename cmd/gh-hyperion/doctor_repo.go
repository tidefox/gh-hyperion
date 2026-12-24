package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tidefox/gh-hyperion/internal/driver"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/push"
)

// doctorLaneBranch is the name of a branch no lane has, used to ask which rules apply to
// the branches lanes push (feat/..., fix/...).
const doctorLaneBranch = "feat/doctor-probe"

// doctorLine prints one rule: "ok", or "FAIL" with the fix under it.
type doctorLine func(ok bool, rule, fix string)

// doctorAccess is what doctor found out about the App on the way to the repository.
type doctorAccess struct {
	app       *ghapp.App
	appErr    error
	remote    push.Remote
	remoteErr error
	inst      int64
	instErr   error
}

// why says what stops the App from reading the repository, or "" when nothing does.
func (a doctorAccess) why() string {
	switch {
	case a.appErr != nil:
		return "load the App first"
	case a.remoteErr != nil:
		return "run in a clone of the repository, or pass -C"
	case a.instErr != nil:
		return "install the App on the repository first"
	}
	return ""
}

// doctorRepo reports the settings of the repository and of the board that Hyperion relies on
// and that otherwise show up only when a step fails: auto-merge, the merge methods, the
// rules on the base branch and on lane branches, and the board token. Anything it cannot read
// is a FAIL, never an ok. It then lists the agent context a lane loads from outside the
// repository, which never fails the run.
func doctorRepo(ctx context.Context, dir string, acc doctorAccess, line doctorLine, stdout, stderr io.Writer) {
	a, _, err := loadProject(dir)
	line(err == nil, "the adapter loads", fmt.Sprint(err)+"\nrun hyp adapter check in the project, or pass -C")
	if err != nil {
		return
	}
	repoSettings(ctx, a, acc, line, stderr)
	boardSettings(ctx, a, line)
	claudeToken(a.Harness.Order, line)
	hostOverlay(a, stdout)
	fmt.Fprintf(stdout, "info  tier M reviewer: %s\n", reviewerSetting(a))
	agentContext(a.Harness.Order, stdout)
}

// claudeToken checks the Claude Code token file when claude is in order: a lane signs in with
// it and never with the user's own login (docs/adr/0021-lane-private-claude-config.md). It
// reads the file to check it is usable and never prints it, and never runs claude.
func claudeToken(order []string, line doctorLine) {
	if !slices.ContainsFunc(order, func(h string) bool {
		d, err := driver.Get(h)
		return err == nil && d.Caps().Token
	}) {
		return
	}
	p, err := claudeTokenPath()
	if err == nil {
		_, err = lane.ReadClaudeToken(p)
	}
	name := "the Claude Code token file is usable"
	if p != "" {
		name += " (" + p + ")"
	}
	line(err == nil, name, fmt.Sprint(err))
}

// repoFacts is the part of GET /repos/{owner}/{repo} doctor reads. A setting GitHub does
// not send for the token is nil, which is not the same as false.
type repoFacts struct {
	AutoMerge     *bool   `json:"allow_auto_merge"`
	Rebase        *bool   `json:"allow_rebase_merge"`
	Squash        *bool   `json:"allow_squash_merge"`
	MergeComm     *bool   `json:"allow_merge_commit"`
	SquashTitle   *string `json:"squash_merge_commit_title"`
	SquashMessage *string `json:"squash_merge_commit_message"`
}

// complete reports whether GitHub sent every setting.
func (f repoFacts) complete() bool {
	return f.AutoMerge != nil && f.Rebase != nil && f.Squash != nil && f.MergeComm != nil
}

// branchRule is one rule in force on a branch, from GET .../rules/branches/{branch}.
type branchRule struct {
	Type       string `json:"type"`
	Parameters struct {
		AllowedMergeMethods          []string `json:"allowed_merge_methods"`
		RequiredApprovingReviewCount int      `json:"required_approving_review_count"`
		RequireCodeOwnerReview       bool     `json:"require_code_owner_review"`
		DismissStaleReviewsOnPush    bool     `json:"dismiss_stale_reviews_on_push"`
		RequireLastPushApproval      bool     `json:"require_last_push_approval"`
		RequiredStatusChecks         []struct {
			Context string `json:"context"`
		} `json:"required_status_checks"`
	} `json:"parameters"`
}

// mergeMethods maps the adapter's merge.auto values to GitHub's settings.
var mergeMethods = []struct{ name, label string }{
	{"rebase", "Allow rebase merging"},
	{"squash", "Allow squash merging"},
	{"merge", "Allow merge commits"},
}

func repoSettings(ctx context.Context, a *adapter.Adapter, acc doctorAccess, line doctorLine, stderr io.Writer) {
	repo := "this repository"
	if acc.remoteErr == nil {
		repo = acc.remote.Owner + "/" + acc.remote.Repo
	}
	base := strings.TrimPrefix(a.Project.Base, "origin/")
	method := a.Merge.Auto
	settingsURL := "https://github.com/" + repo + "/settings"
	byRebase := "merging by " + method

	var tok string
	why := acc.why()
	if why == "" {
		c, err := acc.app.Mint(ctx, acc.inst, acc.remote.Repo, map[string]string{"metadata": "read"})
		if err != nil {
			why = fmt.Sprint(err)
		} else {
			defer revoke(c, "doctor", stderr)
			tok = c.Token()
		}
	}
	unread := func(rule, what string, err error) {
		fix := "the setting could not be read"
		if why != "" {
			fix += ": " + why
		} else if err != nil {
			fix += ": " + err.Error()
		} else {
			fix += ": " + what
		}
		line(false, rule, fix)
	}
	repoPath := "/repos/" + url.PathEscape(acc.remote.Owner) + "/" + url.PathEscape(acc.remote.Repo)

	// Auto-merge and the merge methods.
	autoRule := repo + " allows auto-merge"
	var facts repoFacts
	var ferr error
	if why == "" {
		_, ferr = restGet(ctx, tok, repoPath, &facts)
		if ferr != nil || !facts.completeFor(method) {
			// The App holds no administration permission (docs/adr/0003-agent-credentials.md), and
			// GitHub may leave these settings out for its token. The board token is a user's: try
			// it, and keep the App's answer when it fails too.
			var viaUser repoFacts
			if utok, err := board.Token(ctx, os.Getenv, boardTokenPath(), ghToken); err == nil {
				if _, uerr := restGet(ctx, utok, repoPath, &viaUser); uerr == nil && (viaUser.completeFor(method) || (!facts.complete() && viaUser.complete())) {
					facts, ferr = viaUser, nil
				}
			}
		}
	}
	switch {
	case method == "":
		line(true, "merge.auto is empty, so nothing here needs auto-merge or a merge method", "")
	case why != "" || ferr != nil:
		unread(autoRule, "", ferr)
	case !facts.complete():
		unread(autoRule, "GitHub leaves the merge settings out of its answer for the App's token and for the board token (they need push access)", nil)
	default:
		line(*facts.AutoMerge, autoRule, "Settings → General → Pull Requests → Allow auto-merge: turn it on ("+settingsURL+")")
		var allowed []string
		on := map[string]bool{"rebase": *facts.Rebase, "squash": *facts.Squash, "merge": *facts.MergeComm}
		var label string
		for _, m := range mergeMethods {
			if on[m.name] {
				allowed = append(allowed, m.name)
			}
			if m.name == method {
				label = m.label
			}
		}
		line(on[method], fmt.Sprintf("merge.auto = %s is a merge method %s allows (allowed: %s)", method, repo, orNone(allowed)),
			"Settings → General → Pull Requests → "+label+": turn it on ("+settingsURL+"), or change merge.auto in .hyperion.toml")
		if method == "squash" {
			doctorSquashSettings(repo, settingsURL, facts, line)
		}
	}

	// The rules in force on the base branch.
	var rules []branchRule
	var rerr error
	if why == "" {
		_, rerr = restGet(ctx, tok, repoPath+"/rules/branches/"+url.PathEscape(base)+"?per_page=100", &rules)
	}
	checkRule := base + " requires status checks"
	if why != "" || rerr != nil {
		unread(checkRule, "", rerr)
	} else {
		var checks []string
		for _, r := range rules {
			if r.Type == "required_status_checks" {
				for _, c := range r.Parameters.RequiredStatusChecks {
					checks = append(checks, c.Context)
				}
			}
		}
		sort.Strings(checks)
		if len(checks) > 0 {
			checkRule += " (" + strings.Join(dedupe(checks), ", ") + ")"
		}
		line(len(checks) > 0, checkRule,
			"Settings → Rules → Rulesets: add a required status checks rule for "+base+" ("+settingsURL+"/rules), or a pull request can merge before CI passes")
		if method != "" {
			var allowed []string
			restricted := false
			for _, r := range rules {
				if r.Type == "pull_request" && len(r.Parameters.AllowedMergeMethods) > 0 {
					restricted = true
					allowed = append(allowed, r.Parameters.AllowedMergeMethods...)
				}
			}
			ok := !restricted
			for _, m := range allowed {
				ok = ok || m == method
			}
			line(ok, "the rules on "+base+" allow "+byRebase,
				"Settings → Rules → Rulesets: add "+method+" to the pull request rule's allowed merge methods (now: "+orNone(dedupe(allowed))+"), or change merge.auto in .hyperion.toml")
			baseReviewRules(base, settingsURL, rules, line)
		}
	}

	// The rules in force on a lane branch: the App creates it, pushes to it, and force-pushes
	// it after a rebase. The rules endpoint lists rules, not who may bypass them, so a rule
	// the App is allowed to bypass still shows here.
	laneRule := "the rules on a lane branch let the App create, update and force-push it"
	var lane []branchRule
	var lerr error
	if why == "" {
		_, lerr = restGet(ctx, tok, repoPath+"/rules/branches/"+url.PathEscape(doctorLaneBranch)+"?per_page=100", &lane)
	}
	if why != "" || lerr != nil {
		unread(laneRule, "", lerr)
		return
	}
	var blocking []string
	for _, r := range lane {
		switch r.Type {
		case "creation", "update", "non_fast_forward":
			blocking = append(blocking, r.Type)
		}
	}
	line(len(blocking) == 0, laneRule,
		"Settings → Rules → Rulesets: "+strings.Join(dedupe(blocking), ", ")+" applies to "+doctorLaneBranch+"; limit its target to "+base+", or add the App to the ruleset's bypass list ("+settingsURL+"/rules)")
}

// baseReviewRules checks that the base branch's pull request rules satisfy ADR 0008 when
// merge.auto is set: at least one approving review (or code owner review), and either
// dismissing stale reviews on push or requiring approval of the most recent push.
func baseReviewRules(base, settingsURL string, rules []branchRule, line doctorLine) {
	var hasPR, codeOwner, dismissStale, lastPush bool
	var maxApprovals int
	for _, r := range rules {
		if r.Type != "pull_request" {
			continue
		}
		hasPR = true
		if r.Parameters.RequiredApprovingReviewCount > maxApprovals {
			maxApprovals = r.Parameters.RequiredApprovingReviewCount
		}
		codeOwner = codeOwner || r.Parameters.RequireCodeOwnerReview
		dismissStale = dismissStale || r.Parameters.DismissStaleReviewsOnPush
		lastPush = lastPush || r.Parameters.RequireLastPushApproval
	}

	var reviewHave []string
	if maxApprovals == 1 {
		reviewHave = append(reviewHave, "1 approving review")
	} else if maxApprovals > 1 {
		reviewHave = append(reviewHave, fmt.Sprintf("%d approving reviews", maxApprovals))
	}
	if codeOwner {
		reviewHave = append(reviewHave, "code owner review")
	}
	reviewRule := base + " requires a pull request review"
	if len(reviewHave) > 0 {
		reviewRule += " (" + strings.Join(reviewHave, ", ") + ")"
	}
	var reviewFix string
	if !hasPR {
		reviewFix = "Settings → Rules → Rulesets: add a pull request rule for " + base +
			" requiring at least 1 approving review or code owner review (now: no pull request rule) (" +
			settingsURL + "/rules), or auto-merge can merge without a person"
	} else {
		reviewFix = "Settings → Rules → Rulesets: require at least 1 approving review or code owner review in the pull request rule for " +
			base + " (now: 0 approving reviews, code owner review off) (" +
			settingsURL + "/rules), or auto-merge can merge without a person"
	}
	line(len(reviewHave) > 0, reviewRule, reviewFix)

	var staleHave []string
	if dismissStale {
		staleHave = append(staleHave, "dismiss stale reviews on push")
	}
	if lastPush {
		staleHave = append(staleHave, "require approval of the most recent push")
	}
	staleRule := base + " requires fresh approval after new commits"
	if len(staleHave) > 0 {
		staleRule += " (" + strings.Join(staleHave, ", ") + ")"
	}
	var staleFix string
	if !hasPR {
		staleFix = "Settings → Rules → Rulesets: add a pull request rule for " + base +
			` that enables "Dismiss stale pull request approvals when new commits are pushed" or "Require approval of the most recent reviewable push" (now: no pull request rule) (` +
			settingsURL + "/rules), or a push after approval can auto-merge unreviewed"
	} else {
		staleFix = "Settings → Rules → Rulesets: in the pull request rule for " + base +
			`, enable "Dismiss stale pull request approvals when new commits are pushed" or "Require approval of the most recent reviewable push" (now: neither enabled) (` +
			settingsURL + "/rules), or a push after approval can auto-merge unreviewed"
	}
	line(len(staleHave) > 0, staleRule, staleFix)
}

// boardSettings checks the board token's scope and that the board can be read with it.
func boardSettings(ctx context.Context, a *adapter.Adapter, line doctorLine) {
	scopeRule := "the board token has the project scope"
	boardRule := "the board " + a.Project.Board + " is reachable"
	tok, err := board.Token(ctx, os.Getenv, boardTokenPath(), ghToken)
	if err != nil {
		fix := fmt.Sprint(err) + "\nthe board token is a user's: classic with the project scope, or fine-grained with Projects access"
		line(false, scopeRule, fix)
		line(false, boardRule, "no board token")
		return
	}

	h, err := restGet(ctx, tok, "/user", nil)
	scopes, listed := h["X-Oauth-Scopes"]
	switch {
	case err != nil:
		line(false, scopeRule, "GitHub did not take the board token: "+err.Error()+"\nreplace it, or check "+board.TokenEnv+" and the "+board.TokenFile+" file in the config directory")
	case !listed:
		line(true, scopeRule+" (not listed for this token: a fine-grained token shows none, so the board read below is the check)", "")
	default:
		have := splitScopes(strings.Join(scopes, ","))
		line(slices.Contains(have, "project"), scopeRule,
			"the token has scopes: "+orNone(have)+"\nadd the project scope to the classic token at https://github.com/settings/tokens")
	}

	if _, err := openTracker(ctx, a); err != nil {
		line(false, boardRule, fmt.Sprint(err)+"\ncheck project.board = "+a.Project.Board+" in .hyperion.toml, that the token's owner can open it, and that the token can read and write projects")
		return
	}
	line(true, boardRule, "")
}

// restGet reads one path of the REST API with a token and decodes the answer into out (not
// decoded when out is nil). It returns the response headers. An error never holds the token.
func restGet(ctx context.Context, token, path string, out any) (http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", strings.SplitN(path, "?", 2)[0], err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		var m struct {
			Message string `json:"message"`
		}
		json.Unmarshal(data, &m)
		return resp.Header, fmt.Errorf("GET %s: %s: %s", strings.SplitN(path, "?", 2)[0], resp.Status, m.Message)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.Header, fmt.Errorf("GET %s: %w", strings.SplitN(path, "?", 2)[0], err)
		}
	}
	return resp.Header, nil
}

func splitScopes(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func dedupe(in []string) []string {
	var out []string
	for _, s := range in {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func orNone(list []string) string {
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(list, ", ")
}

// agentContext lists, for each harness the adapter orders, the places a lane loads agent
// context from outside the repository: user-level instruction files, skills and where their
// links lead, plugins, settings and MCP configuration. It says whether the user running hyp
// can write each one, since whatever a lane's user can write is instruction the lane's agent
// may follow. For any harness whose user config cannot be isolated from a lane, it prints one
// info line stating that known limit plainly. It reports only: the context is a known limit,
// not a rule that fails.
func agentContext(order []string, stdout io.Writer) {
	userHome, _ := os.UserHomeDir()
	for _, h := range order {
		d, err := driver.Get(h)
		if err != nil {
			continue
		}
		ctxInfo := d.AgentContext(userHome)
		if ctxInfo.Isolated {
			// A lane's own directory, so nothing in the user's config reaches it (ADR 0021).
			root, err := home.LanesDir()
			if err == nil && root == "" {
				root, err = journal.DefaultRoot()
			}
			if err != nil {
				root = "<state>/hyperion"
			}
			fmt.Fprintf(stdout, "info  %s: lanes run with a private config directory, %s, which holds nothing from the user: no CLAUDE.md, settings, skills, plugins or MCP servers\n",
				h, filepath.Join(root, "<project>", "<item>.claude"))
			continue
		}
		limit, files, dirs := ctxInfo.Limit, ctxInfo.Files, ctxInfo.Dirs
		if limit != "" {
			fmt.Fprintf(stdout, "info  %s: %s\n", h, limit)
		}
		for _, p := range files {
			fmt.Fprintf(stdout, "info  %s: %s (%s)\n", h, p, pathState(p))
		}
		for _, d := range dirs {
			fmt.Fprintf(stdout, "info  %s: %s (%s)\n", h, d, pathState(d))
			entries, _ := os.ReadDir(d)
			for _, e := range entries {
				p := filepath.Join(d, e.Name())
				if to, err := os.Readlink(p); err == nil {
					if !filepath.IsAbs(to) {
						to = filepath.Join(d, to)
					}
					fmt.Fprintf(stdout, "info  %s: %s -> %s (%s)\n", h, p, to, pathState(p))
					continue
				}
				fmt.Fprintf(stdout, "info  %s: %s (%s)\n", h, p, pathState(p))
			}
		}
	}
}

// pathState says whether the user running hyp can write path (following links): "writable",
// "read-only", or "absent" with whether it could be made.
func pathState(path string) string {
	_, err := os.Stat(path)
	switch {
	case err == nil:
		if syscall.Access(path, 2) == nil {
			return "writable"
		}
		return "read-only"
	case errors.Is(err, fs.ErrNotExist):
		for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
			if _, serr := os.Stat(dir); serr == nil {
				if syscall.Access(dir, 2) == nil {
					return "absent, the user could create it"
				}
				return "absent, the user could not create it"
			}
			if dir == filepath.Dir(dir) {
				return "absent"
			}
		}
	}
	return "unreadable: " + err.Error()
}
