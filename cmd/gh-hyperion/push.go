package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/agentctx"
	"github.com/tidefox/gh-hyperion/internal/attribution"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/cmdenv"
	"github.com/tidefox/gh-hyperion/internal/commitmsg"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
	"github.com/tidefox/gh-hyperion/internal/sandbox"
)

const pushUsage = `  gh-hyperion push [-C dir] [--force] [--title t] [--body-file f] [--no-pr] [--reopen-pr] [--no-automerge]
      Pushes the checked-out branch as the GitHub App and opens its pull request
      if none is open. In a lane, one push runs at a time: while one does, a second is
      refused and hyp tick plans no act for the lane. Needs the App ID, HYPERION_APP_ID else
      the app-id file; the key is HYPERION_APP_KEY, else the app.pem file (each in ~/.hyperion
      when there, else in $XDG_CONFIG_HOME/hyperion). Never pushes the default branch. Before pushing,
      it looks up every pull request whose head is this branch, open or not, and refuses
      with nothing pushed when one already merged (always: start a new branch from a fresh
      base), when one closed without merging unless --reopen-pr is passed (and none is
      open), or (unless --no-pr) when the branch adds no commits to the default branch. In
      a lane, with a pull request to open, it first runs commands.pre_pr (read from the
      project's main checkout, run in the worktree, within deadlines.lane_turn_minutes); if
      that fails, nothing is pushed and the failure is journaled as pre_pr_failed. It is
      skipped, and journaled as pre_pr_skipped, when the worktree is clean and the same
      command already passed cleanly at the head in the current claim; when
      commands.pre_pr passes at the head, push journals a pass verdict for that SHA. In a
      lane, push then reads the verdict for the head SHA it is about to push and refuses
      fail, blocked and not_verified (naming the state and the SHA, journaling
      pre_pr_failed and minting no token); outside a lane there is no verdict check. In a
      lane, a pull request opened with no --title takes a conventional commit subject of
      at most 256 characters (the item's title when it qualifies, else the single commit's
      subject, else normalized from it; outside a lane, the subject of HEAD, normalized if
      needed; an explicit --title must already qualify), and one opened with no --body-file opens
      with the lane's own summary, .hyperion/pr-summary.md (a regular file, never a symlink; cut
      at 12000 bytes; outside code it can close no issue, mention nobody and hold no HTML), or
      without one with the subjects of its commits and a line naming the lane. Either gets
      "Closes owner/name#N" for the lane's issue (same repository only); a --body-file body is
      kept, with that line added only if it does not already close the issue. Then commands.scan,
      if the project sets one, reads the title and the body (before any token exists); if it
      fails, nothing is pushed. In a lane the scan is the project root's; outside one it
      is the adapter at -C, or none, so there it is the caller's choice, not a boundary.
      In a lane, an open pull request's body is brought up to date from the summary, unless it
      came from --body-file or someone edited it on GitHub since; its title is not rewritten. If the worktree holds a non-empty
      .hyperion/review-reply.md (a regular file, never a symlink), push scans it with
      commands.scan (comment) before any token, posts it as a pull-request comment from the
      App after updating the pull request, and removes the file once posted. With
      review.reviewers or review.teams in the adapter (read like pre_pr), push asks them to
      review when it opens a pull request and again each time it updates one, forced or not,
      never the App or the author; a request that fails is a warning and the push stands.
      In a lane, when opening or updating a pull request, push derives the review tier
      (S, M or L) from the item's class and Size and whether the pushed diff touches a
      path owned in the default branch's CODEOWNERS (docs/adr/0023), writes one fixed
      proof line (tier, verify verdict at the head SHA, and paths in scope or the files
      outside the predicted paths, scanned with commands.scan) into a newly opened pull
      request's body, and sets the item's Tier field on the board to that tier (a board
      without a Tier field is left alone; a failure is a warning and the push stands). When the pushed diff touches any agent-context file (the built-in set
      plus [context] extra from the default branch, ADR 0017), push adds the first
      gates.human label to the pull request, never arms merge.auto, and journals
      context_gated. When it opens a pull request (not when it updates one) and the adapter
      on the default branch, read through GitHub, sets merge.auto, push then arms auto-merge
      as hyp automerge does, says so, and in a lane journals automerge; a failure to arm is a
      warning and the push stands (journaled automerge_failed). With merge.auto unset nothing
      is armed and nothing is said. --no-automerge skips it. Before any token, every commit the push
      adds (on HEAD, on no ref of origin) must pass the attribution check with the policy
      of that same adapter (attribution.bots, trailer, human_coauthor), or nothing is pushed.
      With push.deny_list = true in the adapter on the default branch, push checks the host's
      deny list (HYPERION_DENY, else the deny.txt file, found as the key is), on the host:
      the branch name, each commit over the default branch (message, author, committer, paths
      and lines it adds) and the pull request's title, body and review reply. A hit refuses
      the push without printing the word, and so does a list that is missing, cannot be read
      or holds no word. Without the key the list is not read.`

// pushURL is where a push goes, and apiBase the REST API; tests point them at fakes. Neither
// comes from the environment: the API base receives the App's JWT, which can mint any token
// the App can.
var (
	pushURL = func(r push.Remote) string { return r.URL() }
	apiBase = ghapp.DefaultAPI
)

func pushCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("push", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "the lane's repository")
	force := fs.Bool("force", false, "replace a rebased branch, only if the remote is still what hyp last pushed")
	title := fs.String("title", "", "pull request title (default: the lane's item title, else the subject of HEAD)")
	bodyFile := fs.String("body-file", "", "file holding the pull request body")
	noPR := fs.Bool("no-pr", false, "push only")
	reopenPR := fs.Bool("reopen-pr", false, "push and open a new pull request even if an earlier one closed without merging")
	noAutomerge := fs.Bool("no-automerge", false, "do not arm auto-merge on a pull request this push opens")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+pushUsage)
		return 2
	}
	opts := pushOptions{
		dir:      *dir,
		force:    *force,
		title:    *title,
		bodyFile: *bodyFile,
		noPR:     *noPR,
		reopenPR: *reopenPR,

		noAutomerge: *noAutomerge,
	}
	// One push of a lane at a time: hyp tick plans nothing for the lane while it is held.
	release, err := lockLanePush(opts.dir)
	if err != nil {
		fmt.Fprintln(stderr, "push:", err)
		return 1
	}
	defer release()
	// Being stopped (the foreman does so when it ends) ends pre_pr, which runs in a process
	// group of its own and would outlive this one.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	// No limit here: the pre_pr check has the adapter's, and the push after it has pushTimeout.
	if err := doPushOptions(ctx, opts, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "push:", err)
		return 1
	}
	return 0
}

type pushOptions struct {
	dir      string
	force    bool
	title    string
	bodyFile string
	noPR     bool
	reopenPR bool

	noAutomerge bool // leave a pull request this push opens unarmed
}

// minuteUnit is what a minute of the adapter's deadlines is; a test shortens it.
var minuteUnit = time.Minute

// pushTimeout bounds the push and the pull request, which start once pre_pr has passed.
const pushTimeout = 5 * time.Minute

func doPush(ctx context.Context, dir string, force bool, title, bodyFile string, noPR bool, stdout, stderr io.Writer) error {
	return doPushOptions(ctx, pushOptions{dir: dir, force: force, title: title, bodyFile: bodyFile, noPR: noPR}, stdout, stderr)
}

func doPushOptions(ctx context.Context, opts pushOptions, stdout, stderr io.Writer) (err error) {
	dir, force, title, bodyFile, noPR, reopenPR := opts.dir, opts.force, opts.title, opts.bodyFile, opts.noPR, opts.reopenPR
	var pushed pushRecord
	caller := ctx
	defer func() {
		// A push stopped before the branch left says nothing about the lane: the next one is
		// free to try again.
		if pushed.sha == "" && errors.Is(caller.Err(), context.Canceled) {
			return
		}
		journalPush(dir, &pushed, err, stderr)
	}()
	branch, err := push.Branch(ctx, dir)
	if err != nil {
		return err
	}
	remote, err := push.Origin(ctx, dir)
	if err != nil {
		return err
	}
	if !noPR {
		if title == "" {
			if title, err = defaultPRTitle(ctx, dir, branch); err != nil {
				return err
			}
		} else if err := validPRTitle(title); err != nil {
			return fmt.Errorf("refusing to push: --title is not a valid conventional commit subject: %w", err)
		}
	}
	var body string
	if bodyFile != "" && !noPR {
		b, err := os.ReadFile(bodyFile)
		if err != nil {
			return err
		}
		body = string(b)
	}
	// What the pull request says is settled before anything leaves this machine, so a lane
	// record that cannot be read stops the push and not just its description.
	var replyText, replyPath string
	given := strings.TrimSpace(body) != "" // a --body-file body is the caller's: written once
	summarized := false
	if !noPR {
		pushed.summary = laneSummary(dir, stderr)
		if given && pushed.summary == "" {
			pushed.summary = safeSummary(clipText(body, maxSummaryBytes))
		}
		if !given {
			body = pushed.summary
			summarized = body != ""
		}
		if body, err = laneBody(dir, remote, body); err != nil {
			return err
		}
		if !given && !summarized {
			body = withCommits(ctx, dir, body)
		}
		if replyText, replyPath, err = readReviewReply(dir); err != nil {
			return err
		}
	}
	// A lane's diff outside its item's predicted paths is named, never refused: in the pull
	// request body and in the journal's push entry, where hyp brief reads the count.
	pushed.strays = strayFiles(ctx, dir, stderr)
	if !noPR {
		body = withStrays(body, pushed.strays)
	}

	// The project's own check, before anything leaves this machine and before any token
	// exists: it runs code the lane wrote. A push with no pull request to open skips it.
	if !noPR {
		fail, err := runPrePR(ctx, dir, stdout)
		if err != nil {
			return err
		}
		if fail != nil {
			pushed.prePR, pushed.branch = fail, branch
			return errors.New(fail.message())
		}
	}
	// In a lane, a push goes on only when the verdict at the head it pushes is pass: from
	// the Stop hook's verify, a passing rebase verify, or the commands.pre_pr that just
	// passed above. Outside a lane this does nothing.
	verifiedSHA, vfail, err := verdictGate(ctx, dir)
	if err != nil {
		return err
	}
	if vfail != nil {
		pushed.prePR, pushed.branch = vfail, branch
		return errors.New(vfail.message())
	}
	if !noPR {
		// The title, body and any review reply are what GitHub will show, so the project's
		// filter sees them, once, as they will be sent: the project's command, before any token.
		scanK := []string{scanPRTitle, scanPRBody}
		scanT := []string{title, body}
		if replyText != "" {
			scanK = append(scanK, scanComment)
			scanT = append(scanT, replyText)
		}
		if err := scanTexts(ctx, dir, scanK, scanT); err != nil {
			return err
		}
	}
	// The project's attribution policy holds for every commit this push adds, in a lane or
	// not, before any token exists.
	if err := checkAttribution(dir); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()

	// Copy the branch out of the lane's repository before any token exists.
	stage, err := push.NewStage(ctx, dir, branch)
	if err != nil {
		return err
	}
	defer stage.Close()
	if verifiedSHA != "" {
		stagedHead, err := stage.Head(ctx)
		if err != nil {
			return err
		}
		if stagedHead != verifiedSHA {
			fail := &prePRFailure{sha: stagedHead, verdict: lanerec.VerdictNotVerified}
			pushed.prePR, pushed.branch = fail, branch
			return errors.New(fail.message())
		}
	}

	app, err := loadApp()
	if err != nil {
		return err
	}
	inst, err := app.InstallationOn(ctx, remote.Owner, remote.Repo)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, app.Explain(ctx))
	}

	// What GitHub will show of the pull request is published as the commits are.
	var shown []publishedText
	if !noPR {
		shown = []publishedText{{"the pull request title", title}, {"the pull request body", body}, {"the review reply", replyText}}
	}
	base, head, ctxFiles, gateLabel, err := pushBranch(ctx, app, inst.ID, remote, dir, branch, stage, shown, force, noPR, reopenPR, stderr)
	if err != nil {
		var denied *push.DeniedError
		var unchecked *denyUnchecked
		if errors.As(err, &denied) || errors.As(err, &unchecked) {
			// The summary would go into the journal with the failure.
			pushed.summary = ""
		}
		return err
	}
	pushed.sha, pushed.branch = head, branch
	pushed.contextFiles = ctxFiles
	fmt.Fprintf(stdout, "push: %s -> %s/%s\n", branch, remote.Owner, remote.Repo)
	if noPR {
		return nil
	}

	// Opening a pull request reads both branches: without contents read, GitHub answers
	// "not all refs are readable". Read only: this token cannot push. Posting a review reply
	// comment or adding a human-gate label also needs issues write.
	prPerms := map[string]string{"pull_requests": "write", "contents": "read", "metadata": "read"}
	if replyText != "" || (len(ctxFiles) > 0 && gateLabel != "") {
		prPerms["issues"] = "write"
	}
	pr, err := app.Mint(ctx, inst.ID, remote.Repo, prPerms)
	if err != nil {
		return err
	}
	defer revoke(pr, "push", stderr)
	open, err := pr.OpenPR(ctx, remote.Owner, remote.Repo, branch)
	if err != nil {
		return err
	}
	tierState := resolvePushTier(ctx, pr, dir, remote, stage, base, head)
	opened := open == nil
	if opened || summarized {
		if tierState.tier != "" {
			proof := formatProofLine(proofData{
				Tier:    tierState.tier,
				Verdict: lanerec.VerdictPass,
				SHA:     head,
				Strays:  pushed.strays,
			})
			body = withProofLine(body, proof)
			if err := scanTexts(ctx, dir, []string{scanPRBody}, []string{body}); err != nil {
				if opened {
					return err
				}
				summarized = false
				fmt.Fprintf(stderr, "push: warning: the description of #%d was not updated: %v\n", open.Number, err)
			}
		}
	}
	if opened {
		if open, err = pr.CreatePR(ctx, remote.Owner, remote.Repo, branch, base, title, body); err != nil {
			return err
		}
		pushed.pr, pushed.url = open.Number, open.URL
		if !given {
			pushed.bodyHash = bodyHash(body)
		}
		fmt.Fprintf(stdout, "push: opened #%d %s\n", open.Number, open.URL)
	} else {
		pushed.pr, pushed.url = open.Number, open.URL
		fmt.Fprintf(stdout, "push: updated #%d %s\n", open.Number, open.URL)
		if summarized {
			refreshBody(ctx, pr, dir, remote, open, body, &pushed, stdout, stderr)
		}
	}
	if replyText != "" {
		if err := pr.Comment(ctx, remote.Owner, remote.Repo, open.Number, replyText); err != nil {
			pushed.reviewReplyErr = err.Error()
			return fmt.Errorf("review reply was not posted on #%d (left %s in place): %w", open.Number, replyPath, err)
		}
		pushed.reviewReply = true
		if err := removeReviewReply(replyPath); err != nil {
			fmt.Fprintf(stderr, "push: warning: review reply posted on #%d, but %s could not be removed: %v\n", open.Number, replyPath, err)
		}
		fmt.Fprintf(stdout, "push: posted review reply on #%d\n", open.Number)
	}
	// The commits are up, so the reviewers are asked again: one who has reviewed is not told of
	// a new push by GitHub unless asked.
	requestReview(ctx, pr, dir, remote, open, inst.AppSlug, &pushed, stdout, stderr)
	// ADR 0017 ruling 2: a lane whose diff touches agent-context files gets the project's
	// human-gate label on its pull request, journals context_gated, and never arms merge.auto.
	if len(ctxFiles) > 0 {
		applyContextGate(ctx, pr, remote, open.Number, ctxFiles, gateLabel, &pushed, stdout, stderr)
	}
	applyPushTier(ctx, tierState, &pushed, stdout, stderr)
	switch {
	case !opened || opts.noAutomerge:
	case len(ctxFiles) > 0:
		fmt.Fprintf(stdout, "push: auto-merge is not armed on #%d: its diff touches agent-context files\n", open.Number)
	default:
		armOnOpen(ctx, app, inst, pr, dir, remote, open.Number, stdout, stderr)
	}
	return nil
}

// armOnOpen arms auto-merge on the pull request this push has just opened, as hyp automerge
// would, so an operator-run lane's pull request is armed without the foreman. Whether the
// project allows it is what doAutomerge reads from the default branch, with the token that
// opened the pull request (contents read is enough): a project that sets no merge.auto costs
// no token that can merge and says nothing. Only an armed token has contents write, and it is
// revoked here. A failure is a warning, and in a lane is journaled as automerge_failed: the
// push is done, and the pull request can be armed with hyp automerge.
func armOnOpen(ctx context.Context, app *ghapp.App, inst ghapp.Installed, pr *ghapp.Client, dir string, remote push.Remote, n int, stdout, stderr io.Writer) {
	a, err := mergeAdapter(ctx, pr, remote)
	var res automergeResult
	if err == nil {
		var gh *ghapp.Client
		if gh, err = app.Mint(ctx, inst.ID, remote.Repo, map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read"}); err == nil {
			defer revoke(gh, "push", stderr)
			res, err = armPullRequest(ctx, gh, remote, inst.AppSlug, a, n, stdout)
		}
	}
	if isAutomergeOff(err) {
		return
	}
	if err != nil {
		fmt.Fprintf(stderr, "push: warning: auto-merge was not armed on #%d (hyp automerge %d tries again): %v\n", n, n, err)
	}
	if project, item := laneRecord(dir); item != "" {
		appendAutomerge(project, item, n, res, err, stderr)
	}
}

// laneRecord is the project and board item of the lane dir is the worktree of, from the state
// directory's record, or empty outside a lane.
func laneRecord(dir string) (project, item string) {
	jr, err := journal.New("")
	if err != nil {
		return "", ""
	}
	rec, err := lanerec.FindState(jr, dir)
	if err != nil {
		return "", ""
	}
	return rec.Project, rec.Item
}

// defaultPRTitle chooses the pull request title when --title is not given and guarantees a
// conventional commit subject of at most commitmsg.MaxSubject characters, safe to become a
// squash commit headline:
//   - In a lane, the item's title from the authoritative lane record when it already
//     qualifies; otherwise the single commit's subject on the branch when there is one and
//     it qualifies; otherwise the item's title (or HEAD's subject when blank) normalized into
//     a conventional subject of at most 256 characters.
//   - Outside a lane, the subject of HEAD when it qualifies, otherwise normalized.
func defaultPRTitle(ctx context.Context, dir, branch string) (string, error) {
	jr, err := journal.New("")
	if err != nil {
		return "", err
	}
	rec, err := lanerec.FindState(jr, dir)
	if err != nil && !errors.Is(err, lanerec.ErrNoLane) {
		return "", err
	}
	if err == nil {
		if t := strings.TrimSpace(rec.Title); t != "" {
			if validPRTitle(t) == nil {
				return t, nil
			}
			if subj, ok := singleCommitSubject(ctx, dir, rec.Base); ok && validPRTitle(subj) == nil {
				return subj, nil
			}
			return formatPRTitle(t, branch), nil
		}
	}
	subj, err := push.Subject(ctx, dir)
	if err != nil {
		return "", err
	}
	if validPRTitle(subj) == nil {
		return subj, nil
	}
	return formatPRTitle(subj, branch), nil
}

// validPRTitle reports whether s is a single-line conventional commit subject of at most
// commitmsg.MaxSubject characters.
func validPRTitle(s string) error {
	if strings.ContainsAny(s, "\r\n") {
		return errors.New("pull request title must be a single line")
	}
	if err := commitmsg.Subject(s); err != nil {
		return err
	}
	if n := utf8.RuneCountInString(s); n > commitmsg.MaxSubject {
		return fmt.Errorf("subject too long: %d characters, at most %d", n, commitmsg.MaxSubject)
	}
	return nil
}

// singleCommitSubject returns the subject of the sole non-merge commit ahead of a known
// local base ref, or ("", false) when the branch has multiple commits or no base ref can be
// resolved locally.
func singleCommitSubject(ctx context.Context, dir, laneBase string) (string, bool) {
	var refs []string
	addRef := func(r string) {
		if r = strings.TrimSpace(r); r != "" && !slices.Contains(refs, r) {
			refs = append(refs, r)
		}
	}
	addRef(laneBase)
	if a, _, err := governingAdapter(dir); err == nil && a != nil {
		addRef(a.Project.Base)
	}
	for _, r := range []string{"origin/main", "main", "origin/master", "master"} {
		addRef(r)
	}
	clean := push.Env(os.Environ(), [2]string{"core.hooksPath", "/dev/null"}, [2]string{"core.fsmonitor", "false"})
	for _, ref := range refs {
		if _, err := push.Git(ctx, dir, clean, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
			continue
		}
		out, err := push.Git(ctx, dir, clean, "rev-list", "--no-merges", "--max-count=2", ref+"..HEAD")
		if err != nil {
			continue
		}
		var shas []string
		for _, line := range strings.Split(out, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				shas = append(shas, line)
			}
		}
		if len(shas) != 1 {
			return "", false
		}
		subj, err := push.Git(ctx, dir, clean, "log", "-1", "--format=%s", shas[0])
		if err != nil {
			return "", false
		}
		return strings.TrimSpace(subj), true
	}
	return "", false
}

var (
	prTitlePrefix    = regexp.MustCompile(`(?i)^(` + strings.Join(commitmsg.Types, "|") + `)(\([a-z0-9][a-z0-9-]*\))?(!?):\s*`)
	prTitleShortcode = regexp.MustCompile(`(^|\s):[a-z0-9_+-]+:(\s|$)`)
)

// formatPRTitle normalizes raw into a conventional commit subject of at most
// commitmsg.MaxSubject runes, using branch's type prefix when raw has none.
func formatPRTitle(raw, branch string) string {
	s := stripPRTitleEmoji(raw)
	s = strings.Join(strings.Fields(s), " ")

	var prefix, summary string
	if m := prTitlePrefix.FindStringSubmatchIndex(s); m != nil {
		typ := strings.ToLower(s[m[2]:m[3]])
		var scope, bang string
		if m[4] >= 0 {
			scope = strings.ToLower(s[m[4]:m[5]])
		}
		if m[6] >= 0 {
			bang = s[m[6]:m[7]]
		}
		prefix = typ + scope + bang + ": "
		summary = strings.TrimSpace(s[m[1]:])
		if utf8.RuneCountInString(prefix) >= commitmsg.MaxSubject-1 {
			prefix = typ + bang + ": "
		}
	} else {
		prefix = branchType(branch) + ": "
		summary = s
	}

	summary = strings.TrimRight(summary, ". ")
	if summary == "" {
		summary = branchSummary(branch)
	}
	avail := commitmsg.MaxSubject - utf8.RuneCountInString(prefix)
	if utf8.RuneCountInString(summary) > avail {
		runes := []rune(summary)
		cut := string(runes[:avail])
		if i := strings.LastIndexByte(cut, ' '); i > len(cut)/3 {
			cut = cut[:i]
		}
		summary = strings.TrimRight(cut, ". ")
		if summary == "" {
			summary = strings.TrimRight(string(runes[:avail]), ". ")
		}
	}
	if summary == "" {
		summary = "update"
	}
	out := prefix + summary
	if validPRTitle(out) != nil {
		return branchType(branch) + ": update"
	}
	return out
}

func branchType(branch string) string {
	head, _, _ := strings.Cut(strings.TrimSpace(branch), "/")
	head = strings.ToLower(head)
	if slices.Contains(commitmsg.Types, head) {
		return head
	}
	return lane.DefaultType
}

func branchSummary(branch string) string {
	_, rest, ok := strings.Cut(strings.TrimSpace(branch), "/")
	if !ok {
		rest = strings.TrimSpace(branch)
	}
	rest = strings.Join(strings.Fields(strings.NewReplacer("-", " ", "_", " ", "/", " ").Replace(rest)), " ")
	rest = strings.TrimRight(rest, ". ")
	if rest == "" {
		return "update"
	}
	return rest
}

func stripPRTitleEmoji(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if (r >= 0x1F000 && r <= 0x1FAFF) ||
			(r >= 0x2600 && r <= 0x27BF) ||
			r == 0xFE0F ||
			r == 0x200D ||
			(r >= 0x2B50 && r <= 0x2B55) {
			continue
		}
		b.WriteRune(r)
	}
	out := b.String()
	for {
		next := prTitleShortcode.ReplaceAllString(out, " ")
		if next == out {
			return out
		}
		out = next
	}
}

// checkAttribution runs the attribution check (ADR 0001) on the commits HEAD holds that no
// ref of origin does, with the policy of the adapter that governs dir: its bots, trailer and
// human_coauthor. No adapter, attribution turned off or no bots: nothing to check.
func checkAttribution(dir string) error {
	a, _, err := governingAdapter(dir)
	if err != nil {
		return fmt.Errorf("the attribution policy cannot be read: %w", err)
	}
	if a == nil || !a.Attribution.Enabled || len(a.Attribution.Bots) == 0 {
		return nil
	}
	p := attribution.Policy{BotEmails: a.Attribution.Bots, Trailer: a.Attribution.Trailer}
	if a.Attribution.HumanCoauthor != "" {
		p.Coauthors = []string{attribution.EmailOf(a.Attribution.HumanCoauthor)}
	}
	commits, err := attribution.Unpushed(dir, "HEAD", "origin")
	if err != nil {
		return err
	}
	bad := attribution.Check(p, commits)
	if len(bad) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("refusing to push: commits break the project's attribution policy (amend them; the commit-msg hook writes the trailers):")
	for _, v := range bad {
		b.WriteString("\n  " + v.String())
	}
	return errors.New(b.String())
}

// reviewTargets are the users and teams to ask: the adapter's review.reviewers and
// review.teams, without the App itself and without the pull request's author, whom GitHub
// refuses to ask. A login is compared without regard to case and without a "[bot]" suffix.
func reviewTargets(a *adapter.Adapter, appSlug, author string) (users, teams []string) {
	if a == nil {
		return nil, nil
	}
	bare := func(s string) string { return strings.TrimSuffix(strings.ToLower(s), "[bot]") }
	for _, r := range a.Review.Reviewers {
		if (appSlug != "" && bare(r) == bare(appSlug)) || (author != "" && bare(r) == bare(author)) {
			continue
		}
		users = append(users, r)
	}
	return users, a.Review.Teams
}

// requestReview asks the adapter's reviewers to review pull request pr, which push has just
// opened or updated, with the token push already holds for the pull request. The adapter is
// read as pre_pr is: in a lane from the project root the lane record names, else from -C. A
// project with no review.reviewers or review.teams, and no adapter, asks nobody. A request
// that fails is a warning, on stderr and in the journal: the commits are already up.
func requestReview(ctx context.Context, gh *ghapp.Client, dir string, remote push.Remote, pr *ghapp.PR, appSlug string, p *pushRecord, stdout, stderr io.Writer) {
	warn := func(err error) {
		p.reviewErr = err.Error()
		fmt.Fprintln(stderr, "push: warning: review was not requested:", err)
	}
	a, _, err := governingAdapter(dir)
	if err != nil {
		warn(fmt.Errorf("the adapter cannot be read: %w", err))
		return
	}
	users, teams := reviewTargets(a, appSlug, pr.Author())
	if len(users) == 0 && len(teams) == 0 {
		return
	}
	if err := gh.RequestReviewers(ctx, remote.Owner, remote.Repo, pr.Number, users, teams); err != nil {
		warn(err)
		return
	}
	for _, t := range teams {
		users = append(users, "team "+t)
	}
	p.reviewers = users
	fmt.Fprintf(stdout, "push: requested review from %s\n", strings.Join(users, ", "))
}

// pushTierState holds the tier derived for a lane push so it can be written into the pull
// request's proof line before CreatePR and applied to the board's Tier field after.
type pushTierState struct {
	tracker board.Tracker
	item    string
	tier    string
	err     error
}

// resolvePushTier derives the review tier (S, M or L) for a lane push from the board item's
// class and Size and the default branch's CODEOWNERS. Outside a lane it returns an empty
// state with no error. Any failure is returned on the state so applyPushTier warns without
// undoing the push.
func resolvePushTier(ctx context.Context, gh *ghapp.Client, dir string, remote push.Remote, stage *push.Stage, base, head string) pushTierState {
	jr, err := journal.New("")
	if err != nil {
		return pushTierState{err: err}
	}
	rec, err := lanerec.FindState(jr, dir)
	if errors.Is(err, lanerec.ErrNoLane) {
		return pushTierState{}
	}
	if err != nil {
		return pushTierState{err: err}
	}
	if rec.Item == "" {
		return pushTierState{}
	}
	if rec.Root == "" {
		return pushTierState{err: errors.New("the lane record has no project root, so the board cannot be read")}
	}
	a, _, err := loadProject(rec.Root)
	if err != nil {
		return pushTierState{err: fmt.Errorf("the adapter cannot be read: %w", err)}
	}
	t, err := openTracker(ctx, a)
	if err != nil {
		return pushTierState{err: err}
	}
	owned, err := pushOwned(ctx, dir, stage, pushURL(remote), gh.GitAuthHeader(), base, head)
	if err != nil {
		return pushTierState{err: err}
	}
	class, size, err := itemClassAndSize(ctx, t, rec.Item)
	if err != nil {
		return pushTierState{err: err}
	}
	return pushTierState{tracker: t, item: rec.Item, tier: lane.Tier(class, size, owned)}
}

// applyPushTier writes the derived review tier (S, M or L) to the lane item's Tier field on
// the board. On a board without a single-select Tier field it leaves the board alone while
// keeping the derived tier in the journal for the foreman's proof comment. Any failure is a
// warning on stderr and in the journal: the push and pull request already stand.
func applyPushTier(ctx context.Context, st pushTierState, p *pushRecord, stdout, stderr io.Writer) {
	warn := func(err error) {
		p.tierErr = err.Error()
		fmt.Fprintln(stderr, "push: warning: tier was not set:", err)
	}
	if st.err != nil {
		warn(st.err)
		return
	}
	if st.tier == "" || st.tracker == nil {
		return
	}
	if !st.tracker.HasTier() {
		p.tier = st.tier
		return
	}
	if _, err := st.tracker.SetTier(ctx, st.item, st.tier); err != nil {
		warn(err)
		return
	}
	p.tier = st.tier
	fmt.Fprintf(stdout, "push: tier %s\n", st.tier)
}

// itemClassAndSize reads the class from the hyperion block of the board item and its Size
// field, the two facts besides CODEOWNERS the review tier is derived from. An item with no
// block has no class, which lane.Tier takes as routine, and one with no size counts as M.
func itemClassAndSize(ctx context.Context, t board.Tracker, id string) (class, size string, err error) {
	items, err := t.List(ctx, "")
	if err != nil {
		return "", "", err
	}
	item, err := board.Find(items, id)
	if err != nil {
		return "", "", err
	}
	spec, _, err := lane.ParseSpec(item.Body)
	if err != nil {
		// A block that cannot be read could hide class architecture, so no tier is guessed.
		return "", "", fmt.Errorf("the item's hyperion block: %w", err)
	}
	return spec.Class, item.Size, nil
}

// codeownersPaths are the locations GitHub searches for CODEOWNERS, in order of precedence.
var codeownersPaths = []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"}

type codeownersRule struct {
	patSegs   []string
	dirOnly   bool
	dirPrefix bool
	owned     bool
}

// codeownersOwn reports whether any path in paths has at least one owner under the GitHub
// CODEOWNERS rules in data. The review tier takes it as one of its inputs (lane.Tier).
func codeownersOwn(data []byte, paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	rules := parseCodeowners(data)
	if len(rules) == 0 {
		return false
	}
	for _, p := range paths {
		p = strings.TrimPrefix(p, "/")
		if p == "" {
			continue
		}
		segs := strings.Split(p, "/")
		owned := false
		for _, r := range rules {
			if r.matches(segs) {
				owned = r.owned
			}
		}
		if owned {
			return true
		}
	}
	return false
}

func parseCodeowners(data []byte) []codeownersRule {
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	var rules []codeownersRule
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		line = strings.TrimLeft(line, " \t")
		if line == "" || line[0] == '#' || line[0] == '!' {
			continue
		}
		pat, rest := splitCodeownersPattern(line)
		if pat == "" {
			continue
		}
		owned := false
		for _, tok := range strings.Fields(rest) {
			if strings.HasPrefix(tok, "#") {
				break
			}
			owned = true
			break
		}
		if r, ok := compileCodeownersRule(pat, owned); ok {
			rules = append(rules, r)
		}
	}
	return rules
}

// splitCodeownersPattern splits a CODEOWNERS line into its pattern (keeping backslash escapes,
// including escaped spaces) and the remainder holding owners and any inline comment.
func splitCodeownersPattern(line string) (pat, rest string) {
	escaped := false
	for i := 0; i < len(line); i++ {
		if escaped {
			escaped = false
			continue
		}
		switch line[i] {
		case '\\':
			escaped = true
		case ' ', '\t':
			return line[:i], line[i:]
		}
	}
	return line, ""
}

func compileCodeownersRule(pat string, owned bool) (codeownersRule, bool) {
	dirOnly := false
	if endsWithUnescapedSlash(pat) {
		dirOnly = true
		pat = pat[:len(pat)-1]
	}
	if pat == "" {
		return codeownersRule{}, false
	}
	anchored := strings.Contains(pat, "/")
	pat = strings.TrimPrefix(pat, "/")
	if pat == "" {
		return codeownersRule{}, false
	}
	var segs []string
	for _, s := range strings.Split(pat, "/") {
		if s != "" {
			segs = append(segs, s)
		}
	}
	if len(segs) == 0 {
		return codeownersRule{}, false
	}
	if !anchored {
		segs = append([]string{"**"}, segs...)
	}
	last := segs[len(segs)-1]
	dirPrefix := !dirOnly && !hasUnescapedWildcard(last)
	return codeownersRule{patSegs: segs, dirOnly: dirOnly, dirPrefix: dirPrefix, owned: owned}, true
}

func endsWithUnescapedSlash(s string) bool {
	if !strings.HasSuffix(s, "/") {
		return false
	}
	bs := 0
	for i := len(s) - 2; i >= 0 && s[i] == '\\'; i-- {
		bs++
	}
	return bs%2 == 0
}

func hasUnescapedWildcard(s string) bool {
	escaped := false
	for i := 0; i < len(s); i++ {
		if escaped {
			escaped = false
			continue
		}
		switch s[i] {
		case '\\':
			escaped = true
		case '*', '?':
			return true
		}
	}
	return false
}

func (r codeownersRule) matches(segs []string) bool {
	if r.dirOnly {
		for k := 1; k < len(segs); k++ {
			if matchSegments(r.patSegs, segs[:k]) {
				return true
			}
		}
		return false
	}
	if r.dirPrefix {
		for k := 1; k <= len(segs); k++ {
			if matchSegments(r.patSegs, segs[:k]) {
				return true
			}
		}
		return false
	}
	return matchSegments(r.patSegs, segs)
}

func matchSegments(pat, segs []string) bool {
	m, n := len(pat), len(segs)
	dp := make([][]bool, m+1)
	for i := range dp {
		dp[i] = make([]bool, n+1)
	}
	dp[0][0] = true
	for i := 0; i < m; i++ {
		if pat[i] == "**" {
			trailing := i == m-1
			for j := 0; j <= n; j++ {
				if !dp[i][j] {
					continue
				}
				start := j
				if trailing {
					start = j + 1
				}
				for k := start; k <= n; k++ {
					dp[i+1][k] = true
				}
			}
			continue
		}
		for j := 0; j < n; j++ {
			if dp[i][j] && matchSeg(pat[i], segs[j]) {
				dp[i+1][j+1] = true
			}
		}
	}
	return dp[m][n]
}

type segTok struct {
	kind byte // 0=literal, '*', '?'
	r    rune
}

func matchSeg(pat, seg string) bool {
	var toks []segTok
	for i := 0; i < len(pat); {
		r, w := utf8.DecodeRuneInString(pat[i:])
		i += w
		switch r {
		case '\\':
			if i < len(pat) {
				nr, nw := utf8.DecodeRuneInString(pat[i:])
				i += nw
				toks = append(toks, segTok{r: nr})
			} else {
				toks = append(toks, segTok{r: '\\'})
			}
		case '*':
			if len(toks) == 0 || toks[len(toks)-1].kind != '*' {
				toks = append(toks, segTok{kind: '*'})
			}
		case '?':
			toks = append(toks, segTok{kind: '?'})
		default:
			toks = append(toks, segTok{r: r})
		}
	}
	runes := []rune(seg)
	ti, si, star, match := 0, 0, -1, 0
	for si < len(runes) {
		switch {
		case ti < len(toks) && (toks[ti].kind == '?' || (toks[ti].kind == 0 && toks[ti].r == runes[si])):
			ti++
			si++
		case ti < len(toks) && toks[ti].kind == '*':
			star = ti
			match = si
			ti++
		case star >= 0:
			ti = star + 1
			match++
			si = match
		default:
			return false
		}
	}
	for ti < len(toks) && toks[ti].kind == '*' {
		ti++
	}
	return ti == len(toks)
}

// gitRaw runs one git plumbing command in dir with env and returns its raw standard output.
func gitRaw(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, clonedir.Args(dir, args...)...)...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// readCodeownersAt reads the repository's CODEOWNERS file at commit baseSHA, searching
// GitHub's three locations in order of precedence and ignoring non-regular files.
func readCodeownersAt(ctx context.Context, repoDir string, env []string, baseSHA string) ([]byte, bool, error) {
	for _, rel := range codeownersPaths {
		out, err := gitRaw(ctx, repoDir, env, "ls-tree", "-z", baseSHA, "--", rel)
		if err != nil {
			return nil, false, err
		}
		entry := strings.TrimRight(string(out), "\x00")
		if entry == "" {
			continue
		}
		meta, _, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) != 3 || fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") {
			continue
		}
		data, err := gitRaw(ctx, repoDir, env, "cat-file", "blob", fields[2])
		if err != nil {
			return nil, false, err
		}
		return data, true, nil
	}
	return nil, false, nil
}

// diffPathsAt returns the repository-relative paths changed between baseRef and head using
// three-dot semantics (merge-base(baseRef, head)..head) with --no-renames so renames into
// or out of sensitive paths always appear.
func diffPathsAt(ctx context.Context, repoDir string, env []string, baseRef, head string) ([]string, error) {
	mb, err := push.Git(ctx, repoDir, env, "merge-base", baseRef, head)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		mb = baseRef
	}
	out, err := gitRaw(ctx, repoDir, env, "diff-tree", "-r", "--no-commit-id", "--name-only", "--no-renames", "-z", mb, head)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, b := range bytes.Split(out, []byte{0}) {
		if len(b) > 0 {
			paths = append(paths, string(b))
		}
	}
	return paths, nil
}

// readAdapterAt reads and parses .hyperion.toml at commit ref, ignoring non-regular files
// (such as symlinks). Returns (nil, false, nil) when ref has no .hyperion.toml.
func readAdapterAt(ctx context.Context, repoDir string, env []string, ref string) (*adapter.Adapter, bool, error) {
	out, err := gitRaw(ctx, repoDir, env, "ls-tree", "-z", ref, "--", adapter.FileName)
	if err != nil {
		return nil, false, err
	}
	entry := strings.TrimRight(string(out), "\x00")
	if entry == "" {
		return nil, false, nil
	}
	meta, _, ok := strings.Cut(entry, "\t")
	if !ok {
		return nil, false, nil
	}
	fields := strings.Fields(meta)
	if len(fields) != 3 || fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") {
		return nil, false, nil
	}
	data, err := gitRaw(ctx, repoDir, env, "cat-file", "blob", fields[2])
	if err != nil {
		return nil, false, err
	}
	a, err := adapter.Parse(data, "/repo/"+adapter.FileName)
	if err != nil {
		return nil, true, err
	}
	return a, true, nil
}

// matchContextFiles returns the sorted, unique subset of paths that match Hyperion's
// built-in agent-context globs plus extra (ADR 0017 ruling 3).
func matchContextFiles(paths, extra []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	m, err := agentctx.NewMatcher(extra)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var matched []string
	for _, p := range paths {
		if !seen[p] && m.Match(p) {
			seen[p] = true
			matched = append(matched, p)
		}
	}
	sort.Strings(matched)
	return matched, nil
}

// contextGateAt checks whether the three-dot diff between baseRef and head touches any
// agent-context file (built-in globs plus [context] extra read from baseRef's adapter, or
// the governing adapter when baseRef has none) and returns the matched paths and the first
// gates.human label to apply.
func contextGateAt(ctx context.Context, repoDir string, env []string, baseRef, head, dir string, stderr io.Writer) ([]string, string, error) {
	paths, err := diffPathsAt(ctx, repoDir, env, baseRef, head)
	if err != nil || len(paths) == 0 {
		return nil, "", err
	}
	baseAdapter, hasBaseAdapter, aerr := readAdapterAt(ctx, repoDir, env, baseRef)
	if aerr != nil {
		fmt.Fprintf(stderr, "push: warning: ignoring invalid %s on base %s: %v\n", adapter.FileName, baseRef, aerr)
	}
	govAdapter, _, _ := governingAdapter(dir)
	var extra []string
	if baseAdapter != nil {
		extra = baseAdapter.Context.Extra
	} else if !hasBaseAdapter && govAdapter != nil {
		extra = govAdapter.Context.Extra
	}
	matched, err := matchContextFiles(paths, extra)
	if err != nil || len(matched) == 0 {
		return nil, "", err
	}
	var gateLabel string
	if baseAdapter != nil && len(baseAdapter.Gates.Human) > 0 {
		gateLabel = baseAdapter.Gates.Human[0]
	} else if govAdapter != nil && len(govAdapter.Gates.Human) > 0 {
		gateLabel = govAdapter.Gates.Human[0]
	}
	return matched, gateLabel, nil
}

// pushContextGate inspects the pushed diff against the remote default branch base on url
// without modifying dir, returning any touched agent-context files and the project's first
// gates.human label (ADR 0017 ruling 2).
func pushContextGate(ctx context.Context, dir string, stage *push.Stage, url, authHeader, base, head string, stderr io.Writer) ([]string, string, error) {
	baseStage, err := push.NewFetchStage(ctx, dir, base)
	if err != nil {
		return nil, "", err
	}
	defer baseStage.Close()
	baseSHA, err := baseStage.RemoteHead(ctx, url, authHeader)
	if err != nil {
		return nil, "", err
	}
	if baseSHA == "" {
		return nil, "", nil
	}
	clean := push.Env(os.Environ(), [2]string{"core.hooksPath", "/dev/null"}, [2]string{"core.fsmonitor", "false"})
	if _, err := push.Git(ctx, dir, clean, "cat-file", "-e", baseSHA+"^{commit}"); err == nil {
		return contextGateAt(ctx, dir, clean, baseSHA, head, dir, stderr)
	}
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	if err := baseStage.Fetch(ctx, url, authHeader); err != nil {
		return nil, "", err
	}
	tmp, err := os.MkdirTemp("", "hyp-ctx-")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(tmp)
	format, err := push.Git(ctx, dir, clean, "rev-parse", "--show-object-format")
	if err != nil {
		return nil, "", err
	}
	if _, err := push.Git(ctx, tmp, clean, "init", "--quiet", "--bare", "--template=", "--object-format="+format); err != nil {
		return nil, "", err
	}
	if err := baseStage.Deliver(ctx, tmp); err != nil {
		return nil, "", err
	}
	if err := stage.Deliver(ctx, tmp); err != nil {
		return nil, "", err
	}
	return contextGateAt(ctx, tmp, clean, "refs/remotes/origin/"+base, head, dir, stderr)
}

// applyContextGate adds gateLabel (the first of gates.human) to pull request number when
// configured, recording any failure on stderr and in p without undoing the push.
func applyContextGate(ctx context.Context, gh *ghapp.Client, remote push.Remote, number int, files []string, gateLabel string, p *pushRecord, stdout, stderr io.Writer) {
	if gateLabel == "" {
		fmt.Fprintf(stdout, "push: context-gated #%d (no gates.human label configured; files: %s)\n", number, strings.Join(files, ", "))
		return
	}
	if err := gh.AddLabels(ctx, remote.Owner, remote.Repo, number, []string{gateLabel}); err != nil {
		p.contextGateErr = err.Error()
		fmt.Fprintf(stderr, "push: warning: human-gate label %q was not added to #%d: %v\n", gateLabel, number, err)
		return
	}
	p.contextGateLabel = gateLabel
	fmt.Fprintf(stdout, "push: context-gated #%d (label %s; files: %s)\n", number, gateLabel, strings.Join(files, ", "))
}

// ownedAt reports whether the pull request diff between baseSHA and head in repoDir touches a
// path with a code owner, evaluating CODEOWNERS from baseSHA against the three-dot diff paths.
func ownedAt(ctx context.Context, repoDir string, env []string, baseSHA, head string) (bool, error) {
	paths, err := diffPathsAt(ctx, repoDir, env, baseSHA, head)
	if err != nil {
		return false, err
	}
	if len(paths) == 0 {
		return false, nil
	}
	co, ok, err := readCodeownersAt(ctx, repoDir, env, baseSHA)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	return codeownersOwn(co, paths), nil
}

// pushOwned reports whether the pushed pull request diff touches a path with a code owner, for
// the diff between remote branch base on url and head, evaluating CODEOWNERS from base without
// modifying dir. If dir already holds base's commit, the diff and CODEOWNERS are read
// locally; otherwise base and the staged branch are delivered into a throwaway bare
// repository so both are read against the real remote tip.
func pushOwned(ctx context.Context, dir string, stage *push.Stage, url, authHeader, base, head string) (bool, error) {
	baseStage, err := push.NewFetchStage(ctx, dir, base)
	if err != nil {
		return false, err
	}
	defer baseStage.Close()
	baseSHA, err := baseStage.RemoteHead(ctx, url, authHeader)
	if err != nil {
		return false, err
	}
	if baseSHA == "" {
		return false, nil
	}
	clean := push.Env(os.Environ(), [2]string{"core.hooksPath", "/dev/null"}, [2]string{"core.fsmonitor", "false"})
	if _, err := push.Git(ctx, dir, clean, "cat-file", "-e", baseSHA+"^{commit}"); err == nil {
		return ownedAt(ctx, dir, clean, baseSHA, head)
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err := baseStage.Fetch(ctx, url, authHeader); err != nil {
		return false, err
	}
	tmp, err := os.MkdirTemp("", "hyp-tier-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	format, err := push.Git(ctx, dir, clean, "rev-parse", "--show-object-format")
	if err != nil {
		return false, err
	}
	if _, err := push.Git(ctx, tmp, clean, "init", "--quiet", "--bare", "--template=", "--object-format="+format); err != nil {
		return false, err
	}
	if err := baseStage.Deliver(ctx, tmp); err != nil {
		return false, err
	}
	if err := stage.Deliver(ctx, tmp); err != nil {
		return false, err
	}
	return ownedAt(ctx, tmp, clean, "refs/remotes/origin/"+base, head)
}

// prePRFailure is a commands.pre_pr that did not pass, or a head SHA whose verify verdict
// is not pass, for the journal and the error.
type prePRFailure struct {
	sha, command, why, output string
	exit                      int
	timedOut                  bool
	verdict                   string         // non-empty when refused by verdictGate rather than commands.pre_pr
	slot                      map[string]any // the wait for a verify slot, for the journal
}

// slotError is a check that did not run because no verify slot came free (host.verify_slots).
// It is not a failed check.
type slotError struct {
	what   string // the adapter's key of the check
	err    error
	fields map[string]any // the wait, for the journal
}

func (e *slotError) Error() string {
	return fmt.Sprintf("%s did not run: %v; nothing was pushed", e.what, e.err)
}

func (e *slotError) Unwrap() error { return e.err }

// journalFields is the journal's push_failed entry for a check that did not run.
func (e *slotError) journalFields() map[string]any {
	fields := map[string]any{"reason": e.Error(), "output": e.Error()}
	maps.Copy(fields, e.fields)
	return fields
}

// takeVerifySlot takes one of the host's verify slots for the check what, whose own time limit
// is limit and starts once this returns (hook.TakeSlot). who is the command that says it
// waits. A wait that runs out is a *slotError.
func takeVerifySlot(ctx context.Context, jr *journal.Journal, n int, who, what string, limit time.Duration, stdout io.Writer) (release func(), fields map[string]any, waited bool, err error) {
	release, fields, err = hook.TakeSlot(ctx, jr.Root, n, limit, func() {
		waited = true
		fmt.Fprintf(stdout, "%s: waiting for a verify slot to run %s (host.verify_slots = %d)\n", who, what, n)
	})
	if err != nil && ctx.Err() == nil {
		err = &slotError{what: what, err: err, fields: fields}
	}
	return release, fields, waited, err
}

// Output limits, as the Stop hook's verify has them: what the journal keeps, what the error
// shows. Both keep the end of the output, where a check says why it failed.
const (
	prePRJournalOutput = 8000
	prePRErrorOutput   = 4000
)

func (f *prePRFailure) reason() string {
	if f.verdict != "" {
		return fmt.Sprintf("the verdict at %s is %s, not pass: run commands.verify on a clean tree, commit, and end your turn", f.sha, f.verdict)
	}
	return fmt.Sprintf("`%s` failed before the pull request was opened (%s): run it in the worktree, fix what it reports, commit, and end your turn", oneLine(f.command, 200), f.why)
}

func (f *prePRFailure) message() string {
	if f.verdict != "" {
		return "refusing to push, so nothing was pushed: " + f.reason()
	}
	return fmt.Sprintf("commands.pre_pr failed, so nothing was pushed: %s\nthe end of its output:\n%s", f.reason(), tailText(f.output, prePRErrorOutput))
}

// runPrePR runs the adapter's commands.pre_pr for the lane that holds dir, in its worktree.
// Outside a lane, or for a project that leaves pre_pr out, it does nothing. Like verify, it
// is Hyperion's check and not the lane's: the adapter is read from the project's main
// checkout named by the record in the state directory, never from the worktree the agent
// controls, and the command runs with no GitHub credential and no HYPERION_ variable in its
// environment (cmdenv.Adapter), so it behaves as it does in CI. On a host that sandboxes its
// lanes it runs in a sandbox of its own (commandRunner). A failed
// check returns a *prePRFailure; an error is a check that could not be set up, which stops
// the push too.
func runPrePR(ctx context.Context, dir string, stdout io.Writer) (*prePRFailure, error) {
	jr, err := journal.New("")
	if err != nil {
		return nil, err
	}
	rec, err := lanerec.FindState(jr, dir)
	if errors.Is(err, lanerec.ErrNoLane) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if rec.Root == "" {
		return nil, errors.New("the lane record has no project root, so commands.pre_pr cannot be read; claim the lane again")
	}
	a, _, err := adapter.Load(rec.Root)
	if err != nil {
		return nil, fmt.Errorf("the adapter cannot be loaded, so commands.pre_pr cannot be read: %w", err)
	}
	command := a.Commands.PrePR
	if command == "" {
		return nil, nil
	}
	command, err = adapter.ExpandRoot(command, rec.Root)
	if err != nil {
		return nil, fmt.Errorf("commands.pre_pr: %w", err)
	}
	env := cmdenv.Adapter(lane.LaneEnv(os.Environ()))
	sha, err := push.Git(ctx, rec.Worktree, push.Env(os.Environ()), "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	skipped, err := skipPrePR(ctx, jr, rec, sha, command, stdout)
	if err != nil || skipped {
		return nil, err
	}
	timeout := time.Duration(a.Deadlines.LaneTurnMinutes) * minuteUnit
	run, err := commandRunner(ctx, a, rec, a.Commands.PrePR, nil, func(ctx context.Context, dir, command string, timeout time.Duration) (string, int, bool) {
		return hook.ShellEnv(ctx, dir, command, env, timeout)
	})
	if err != nil {
		return nil, needsSandbox(ctx, rec, err)
	}
	release, slot, waited, err := takeVerifySlot(ctx, jr, a.Host.VerifySlots, "push", "commands.pre_pr", timeout, stdout)
	if err != nil {
		return nil, err
	}
	defer release()
	if waited {
		// The head may have moved during the wait: the verdict is for what the command sees.
		if sha, err = push.Git(ctx, rec.Worktree, push.Env(os.Environ()), "rev-parse", "HEAD"); err != nil {
			return nil, err
		}
	}
	fmt.Fprintf(stdout, "push: running commands.pre_pr: %s\n", oneLine(command, 200))
	dirtyBefore := worktreeDirty(ctx, rec.Worktree)
	out, code, timedOut := run(ctx, rec.Worktree, command, timeout)
	release()
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("commands.pre_pr was stopped: %w", err)
	}
	if code == 0 && !timedOut {
		// A pass at the head journals a pass verdict so a lane without a Stop hook (such as
		// an operator-run lane or agy) can push. Like hook.Verify, dirty marks whether the
		// tree had uncommitted/untracked changes or HEAD moved during the run.
		after, aerr := push.Git(ctx, rec.Worktree, push.Env(os.Environ()), "rev-parse", "HEAD")
		dirty := dirtyBefore || worktreeDirty(ctx, rec.Worktree) || aerr != nil || after != sha
		fields := map[string]any{"state": lanerec.VerdictPass, "sha": sha, "dirty": dirty, "command": command, "source": "pre_pr"}
		maps.Copy(fields, slot)
		if _, err := jr.Append(rec.Project, rec.Item, lanerec.KindVerifyPassed, fields); err != nil {
			return nil, fmt.Errorf("the journal cannot be written, so the verdict at %s is lost: %w", sha, err)
		}
		return nil, nil
	}
	why := fmt.Sprintf("exit code %d", code)
	if timedOut {
		why = "it did not finish within " + timeout.String()
	} else if limit := sandbox.LimitIn(out); code == -1 && limit != "" {
		why = limit
	}
	return &prePRFailure{sha: sha, command: command, why: why, output: strings.TrimRight(out, "\n"), exit: code, timedOut: timedOut, slot: slot}, nil
}

// skipPrePR reports whether command need not run: the worktree is clean and the journal holds
// a pass for exactly this command at sha in the current claim (lanerec.PassedInClaim). It
// prints the skip and journals it with the entry it relied on. A journal that cannot be read
// shows no pass, so the command runs.
func skipPrePR(ctx context.Context, jr *journal.Journal, rec lanerec.Info, sha, command string, stdout io.Writer) (bool, error) {
	entries, err := jr.Read(rec.Project, rec.Item)
	if err != nil {
		return false, nil
	}
	pass, ok := lanerec.PassedInClaim(entries, sha, command)
	if !ok || worktreeDirty(ctx, rec.Worktree) {
		return false, nil
	}
	source, _ := pass.Fields["source"].(string)
	if source == "" {
		source = "stop_hook"
	}
	at := pass.Time.Format(time.RFC3339Nano)
	if _, err := jr.Append(rec.Project, rec.Item, lanerec.KindPrePRSkipped, map[string]any{
		"sha": sha, "command": command,
		"relied_on": map[string]any{"time": at, "kind": pass.Kind, "source": source},
	}); err != nil {
		return false, fmt.Errorf("the journal cannot be written, so commands.pre_pr cannot be skipped at %s: %w", sha, err)
	}
	fmt.Fprintf(stdout, "push: skipping commands.pre_pr: it passed at %s (%s, %s): %s\n", sha, source, at, oneLine(command, 200))
	return true, nil
}

// worktreeDirty reports whether dir has modified or untracked files. A tree whose status
// cannot be read counts as dirty, so nothing unverified is treated as clean.
func worktreeDirty(ctx context.Context, dir string) bool {
	out, err := push.Git(ctx, dir, push.Env(os.Environ(), [2]string{"core.fsmonitor", "false"}), "status", "--porcelain", "--untracked-files=normal")
	return err != nil || strings.TrimSpace(out) != ""
}

// verdictGate refuses a lane's push unless the journal holds a passing verdict for the head
// SHA it is about to push (lanerec.VerdictAt == lanerec.VerdictPass). Outside a lane it
// returns ("", nil, nil). A refusal is a *prePRFailure so journalPush records pre_pr_failed
// at that SHA, which the foreman already knows how to wake for.
func verdictGate(ctx context.Context, dir string) (string, *prePRFailure, error) {
	jr, err := journal.New("")
	if err != nil {
		return "", nil, err
	}
	rec, err := lanerec.FindState(jr, dir)
	if errors.Is(err, lanerec.ErrNoLane) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	sha, err := push.Git(ctx, rec.Worktree, push.Env(os.Environ()), "rev-parse", "HEAD")
	if err != nil {
		return "", nil, err
	}
	entries, err := jr.Read(rec.Project, rec.Item)
	if err != nil {
		return "", nil, fmt.Errorf("the journal cannot be read, so the verdict at %s is unknown: %w", sha, err)
	}
	state := lanerec.VerdictAt(entries, sha)
	if state == lanerec.VerdictPass {
		return sha, nil, nil
	}
	return "", &prePRFailure{sha: sha, verdict: state}, nil
}

// checkBranchPRs refuses a branch whose pull request already merged (always) or closed
// without merging (unless reopenPR is set, or an open pull request already exists).
func checkBranchPRs(branch string, prs []ghapp.PR, reopenPR bool) error {
	var open, closed *ghapp.PR
	for i := range prs {
		p := &prs[i]
		if p.Merged() {
			return fmt.Errorf("refusing to push %s: pull request #%d (%s) already merged; the work is merged, start a new branch from a fresh base", branch, p.Number, p.URL)
		}
		if p.State == "open" && open == nil {
			open = p
		}
		if p.State != "open" && closed == nil {
			closed = p
		}
	}
	if open == nil && closed != nil && !reopenPR {
		return fmt.Errorf("refusing to push %s: pull request #%d (%s) was closed without merging; pass --reopen-pr to push and open a new pull request", branch, closed.Number, closed.URL)
	}
	return nil
}

// addsToBase reports whether head adds at least one commit to remote branch base on url. It
// checks against GitHub's tip of base without modifying dir: equal SHAs are empty at once;
// if dir already holds base's commit, ancestry is read locally; otherwise base is fetched
// into a throwaway bare repository so ancestry is read against the real remote tip.
func addsToBase(ctx context.Context, dir, url, authHeader, base, head string) (bool, error) {
	baseStage, err := push.NewFetchStage(ctx, dir, base)
	if err != nil {
		return false, err
	}
	defer baseStage.Close()
	baseSHA, err := baseStage.RemoteHead(ctx, url, authHeader)
	if err != nil {
		return false, err
	}
	if baseSHA == "" {
		return true, nil
	}
	if head == baseSHA {
		return false, nil
	}
	clean := push.Env(os.Environ(), [2]string{"core.hooksPath", "/dev/null"}, [2]string{"core.fsmonitor", "false"})
	if _, err := push.Git(ctx, dir, clean, "cat-file", "-e", baseSHA+"^{commit}"); err == nil {
		if _, err := push.Git(ctx, dir, clean, "merge-base", "--is-ancestor", head, baseSHA); err == nil {
			return false, nil
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return true, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err := baseStage.Fetch(ctx, url, authHeader); err != nil {
		return false, err
	}
	tmp, err := os.MkdirTemp("", "hyp-base-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	format, err := push.Git(ctx, dir, clean, "rev-parse", "--show-object-format")
	if err != nil {
		return false, err
	}
	if _, err := push.Git(ctx, tmp, clean, "init", "--quiet", "--bare", "--template=", "--object-format="+format); err != nil {
		return false, err
	}
	if err := baseStage.Deliver(ctx, tmp); err != nil {
		return false, err
	}
	if _, err := push.Git(ctx, tmp, clean, "cat-file", "-e", head+"^{commit}"); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return true, nil
	}
	if _, err := push.Git(ctx, tmp, clean, "merge-base", "--is-ancestor", head, "refs/remotes/origin/"+base); err == nil {
		return false, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	return true, nil
}

// publishedText is a text the push publishes beside the commits, and what an error calls it.
type publishedText struct{ what, text string }

// denyUnchecked is a push refused because the deny list could not be applied: whether the
// project asks for it is unknown, or it does and the host's list cannot be used.
type denyUnchecked struct{ err error }

func (e *denyUnchecked) Error() string {
	return "refusing to push, so nothing was pushed: " + e.err.Error()
}

func (e *denyUnchecked) Unwrap() error { return e.err }

// denyListApplies reads push.deny_list from the adapter on branch defBranch through GitHub,
// never from the lane or a local checkout, so a lane cannot turn the list off. No adapter
// there means the list does not apply.
func denyListApplies(ctx context.Context, gh *ghapp.Client, remote push.Remote, defBranch string) (bool, error) {
	data, err := gh.FileAt(ctx, remote.Owner, remote.Repo, adapter.FileName, defBranch)
	if errors.Is(err, ghapp.ErrNotFound) {
		return false, nil
	}
	var on bool
	if err == nil {
		on, err = adapter.DenyListOn(data)
	}
	if err != nil {
		return false, fmt.Errorf("whether the deny list applies cannot be read from %s on %s: %w", adapter.FileName, defBranch, err)
	}
	return on, nil
}

// projectDenyList is the host's deny list when the project asks for it, and nil when it does
// not, in which case the list is not read. It is read on the host, outside any sandbox.
func projectDenyList(ctx context.Context, gh *ghapp.Client, remote push.Remote, defBranch string) (*push.DenyList, error) {
	on, err := denyListApplies(ctx, gh, remote, defBranch)
	if err != nil {
		return nil, &denyUnchecked{err}
	}
	if !on {
		return nil, nil
	}
	deny, err := push.LoadDenyList(home.This())
	if err != nil {
		return nil, &denyUnchecked{err}
	}
	return deny, nil
}

// checkDeniedTexts refuses a branch name or a published text that holds a word of deny.
func checkDeniedTexts(deny *push.DenyList, branch string, shown []publishedText) error {
	var where []string
	if deny.Holds(branch) {
		where = append(where, "the branch name")
	}
	for _, t := range shown {
		if deny.Holds(t.text) {
			where = append(where, t.what)
		}
	}
	if len(where) > 0 {
		return &push.DeniedError{Where: where}
	}
	return nil
}

// pushBranch pushes the staged branch with a token that can write contents and read pull
// requests, revoked as soon as the push is done, and returns the repository's default branch
// and the commit pushed. Before pushing it checks every pull request on the branch (merged,
// or closed without --reopen-pr) and, when a pull request will be opened, that the branch
// adds commits to the default branch. With force, the lease is the commit hyp last pushed
// from this branch, so a commit someone else added to the pull request since is never
// dropped.
func pushBranch(ctx context.Context, app *ghapp.App, inst int64, remote push.Remote, dir, branch string, stage *push.Stage, shown []publishedText, force, noPR, reopenPR bool, stderr io.Writer) (defaultBranch, head string, ctxFiles []string, gateLabel string, err error) {
	gh, err := app.Mint(ctx, inst, remote.Repo, map[string]string{"contents": "write", "pull_requests": "read", "metadata": "read"})
	if err != nil {
		return "", "", nil, "", err
	}
	defer revoke(gh, "push", stderr)
	repo, err := gh.Repo(ctx, remote.Owner, remote.Repo)
	if err != nil {
		return "", "", nil, "", err
	}
	if branch == repo.DefaultBranch {
		return "", "", nil, "", fmt.Errorf("refusing to push %s, the default branch: a lane pushes only its own branch", branch)
	}
	prs, err := gh.BranchPRs(ctx, remote.Owner, remote.Repo, branch)
	if err != nil {
		return "", "", nil, "", err
	}
	if err := checkBranchPRs(branch, prs, reopenPR); err != nil {
		return "", "", nil, "", err
	}
	head, err = stage.Head(ctx)
	if err != nil {
		return "", "", nil, "", err
	}
	url := pushURL(remote)
	deny, err := projectDenyList(ctx, gh, remote, repo.DefaultBranch)
	if err != nil {
		return "", "", nil, "", err
	}
	if err := checkDeniedTexts(deny, branch, shown); err != nil {
		return "", "", nil, "", err
	}
	// Read in the stage, against GitHub's default branch: nothing of the lane runs or says
	// what is new.
	if err := stage.CheckDenied(ctx, deny, url, gh.GitAuthHeader(), repo.DefaultBranch); err != nil {
		return "", "", nil, "", err
	}
	if !noPR {
		adds, err := addsToBase(ctx, dir, url, gh.GitAuthHeader(), repo.DefaultBranch, head)
		if err != nil {
			return "", "", nil, "", err
		}
		if !adds {
			return "", "", nil, "", fmt.Errorf("refusing to push %s: it adds no commits to %s (a pull request would be empty)", branch, repo.DefaultBranch)
		}
	}
	var lease string
	if force {
		at, err := stage.RemoteHead(ctx, url, gh.GitAuthHeader())
		if err != nil {
			return "", "", nil, "", err
		}
		if at != "" {
			if lease = push.Pushed(ctx, dir, branch); lease == "" {
				return "", "", nil, "", fmt.Errorf("%s exists on GitHub but hyp has no record of pushing it: fetch it and check before forcing", branch)
			}
		}
	}
	if err := stage.Push(ctx, url, gh.GitAuthHeader(), lease); err != nil {
		if lease != "" {
			return "", "", nil, "", fmt.Errorf("%w\n(the branch moved on GitHub since hyp last pushed it: someone added a commit; fetch it before forcing)", err)
		}
		return "", "", nil, "", err
	}
	if err := push.RecordPushed(ctx, dir, branch, head); err != nil {
		return "", "", nil, "", err
	}
	if !noPR {
		ctxFiles, gateLabel, err = pushContextGate(ctx, dir, stage, url, gh.GitAuthHeader(), repo.DefaultBranch, head, stderr)
		if err != nil {
			return "", "", nil, "", err
		}
	}
	return repo.DefaultBranch, head, ctxFiles, gateLabel, nil
}

// appID returns the GitHub App's ID: HYPERION_APP_ID, else the contents of the app-id file
// in the config directory, trimmed. "" with no error means no App is configured (the env
// var is unset or empty and the file does not exist); every caller that asks whether an App
// is configured asks here. A value that is not a positive integer, or a file that cannot be
// read, is an error naming its source, never a silent "no App".
//
// The ID is not a secret. The file is readable on the host like app.pem, so lanes dropping
// HYPERION_APP_ID from their environment (internal/lane) is not the boundary; the key file
// never was either.
func appID() (string, error) {
	if v := strings.TrimSpace(os.Getenv("HYPERION_APP_ID")); v != "" {
		if !validAppID(v) {
			return "", fmt.Errorf("HYPERION_APP_ID %q is not a positive integer (the App ID from the App's settings page)", v)
		}
		return v, nil
	}
	path, err := home.ConfigFile("app-id")
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading the App ID: %w", err)
	}
	v := strings.TrimSpace(string(b))
	if !validAppID(v) {
		return "", fmt.Errorf("%s must hold the App ID, a positive integer (the App ID from the App's settings page)", path)
	}
	return v, nil
}

// validAppID reports whether s is digits only and not zero.
func validAppID(s string) bool {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return false
	}
	return strings.Trim(s, "0") != ""
}

func loadApp() (*ghapp.App, error) {
	id, err := appID()
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, fmt.Errorf("no GitHub App: HYPERION_APP_ID is not set and there is no app-id file in the config directory (the App ID is on the App's settings page)")
	}
	path := os.Getenv("HYPERION_APP_KEY")
	if path == "" {
		if path, err = home.ConfigFile("app.pem"); err != nil {
			return nil, err
		}
	}
	key, err := ghapp.LoadKey(path)
	if err != nil {
		return nil, err
	}
	return &ghapp.App{ID: id, Key: key, API: apiBase}, nil
}

// revoke ends a token as soon as its act is done; a failure is reported, not fatal, since
// the token expires within the hour anyway.
func revoke(c *ghapp.Client, cmd string, stderr io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := c.Revoke(ctx); err != nil {
		fmt.Fprintln(stderr, cmd+": warning:", err)
	}
}

// maxReviewReplyBytes bounds .hyperion/review-reply.md to GitHub's comment size limit.
const maxReviewReplyBytes = 65536

// readReviewReply reads .hyperion/review-reply.md for dir (using the lane's worktree from
// the state directory when inside a lane). Missing or empty files return ("", "", nil).
// Symlinks and non-regular files are refused so an agent cannot exfiltrate files outside
// the worktree into a pull-request comment.
func readReviewReply(dir string) (text, path string, err error) {
	baseDir := dir
	if jr, jerr := journal.New(""); jerr == nil {
		if rec, rerr := lanerec.FindState(jr, dir); rerr == nil && rec.Worktree != "" {
			baseDir = rec.Worktree
		}
	}
	hdir := filepath.Join(baseDir, lanerec.Dir)
	hst, err := os.Lstat(hdir)
	if errors.Is(err, os.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if hst.Mode()&os.ModeSymlink != 0 {
		return "", "", fmt.Errorf("%s is a symlink; refusing to read %s through it", hdir, lanerec.FileReviewReply)
	}
	if !hst.IsDir() {
		return "", "", nil
	}
	p := filepath.Join(hdir, lanerec.FileReviewReply)
	st, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return "", "", fmt.Errorf("%s is a symlink; refusing to read review reply through it", p)
	}
	if !st.Mode().IsRegular() {
		return "", "", fmt.Errorf("%s is not a regular file", p)
	}
	if st.Size() > maxReviewReplyBytes {
		return "", "", fmt.Errorf("%s exceeds %d bytes", p, maxReviewReplyBytes)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", "", err
	}
	text = strings.TrimSpace(string(b))
	if text == "" {
		return "", "", nil
	}
	return text, p, nil
}

// hasReviewReply reports whether worktree holds a regular, non-empty .hyperion/review-reply.md.
// Any error or symlink returns false (fail closed).
func hasReviewReply(worktree string) bool {
	if worktree == "" {
		return false
	}
	hdir := filepath.Join(worktree, lanerec.Dir)
	hst, err := os.Lstat(hdir)
	if err != nil || hst.Mode()&os.ModeSymlink != 0 || !hst.IsDir() {
		return false
	}
	p := filepath.Join(hdir, lanerec.FileReviewReply)
	st, err := os.Lstat(p)
	if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > maxReviewReplyBytes {
		return false
	}
	b, err := os.ReadFile(p)
	return err == nil && strings.TrimSpace(string(b)) != ""
}

func removeReviewReply(path string) error {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	return os.Remove(path)
}

// pushRecord is what a push did, for the journal.
type pushRecord struct {
	sha, branch, url string
	pr               int
	prePR            *prePRFailure // commands.pre_pr stopped the push
	reviewers        []string      // who review was requested from, users and "team <slug>"
	reviewErr        string        // why review was not requested, when it was wanted and failed
	reviewReply      bool          // .hyperion/review-reply.md was posted as a pull-request comment
	reviewReplyErr   string        // why .hyperion/review-reply.md was not posted
	tier             string        // review tier derived for the lane ("S", "M", or "L")
	tierErr          string        // why tier was not set, when computing or writing it failed
	contextFiles     []string      // agent-context files touched by the pushed diff
	contextGateLabel string        // human-gate label added to the pull request
	contextGateErr   string        // why the human-gate label was not added, when adding it failed
	summary          string        // what the change is, in the lane's words or those of --body-file
	bodyHash         string        // hash of the pull request body this push wrote
	strays           []string      // files the pushed diff changed outside the item's predicted paths
}

// journalPush records a push in the lane's journal when dir is a lane: the commit pushed and
// its pull request (the foreman starts the deadlines from it and finds the pull request by
// it), or the failure, which the foreman counts. Outside a lane it does nothing, and a
// journal that cannot be written is a warning: the push itself is done.
func journalPush(dir string, p *pushRecord, pushErr error, stderr io.Writer) {
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "push: warning: the journal was not written:", err)
		return
	}
	// The worktree's lane.json only says which lane to look up; the record is the state
	// directory's, so an agent cannot aim a push entry at another lane's journal.
	rec, err := lanerec.FindState(jr, dir)
	if errors.Is(err, lanerec.ErrNoLane) {
		return
	}
	if err == nil && p.sha != "" {
		fields := map[string]any{"sha": p.sha, "branch": p.branch, "pr": p.pr, "url": p.url}
		if len(p.reviewers) > 0 {
			fields["reviewers"] = p.reviewers
		}
		if p.reviewErr != "" {
			fields["review_error"] = clipText(p.reviewErr, 500)
		}
		if p.reviewReply {
			fields["review_reply"] = true
		}
		if p.reviewReplyErr != "" {
			fields["review_reply_error"] = clipText(p.reviewReplyErr, 500)
		}
		if p.summary != "" {
			fields["summary"] = p.summary
		}
		if p.bodyHash != "" {
			fields["body_hash"] = p.bodyHash
		}
		if p.tier != "" {
			fields["tier"] = p.tier
		}
		if len(p.strays) > 0 {
			fields["stray_files"] = p.strays
		}
		if p.tierErr != "" {
			fields["tier_error"] = clipText(p.tierErr, 500)
		}
		_, err = jr.Append(rec.Project, rec.Item, lanerec.KindPush, fields)
		if err == nil && len(p.contextFiles) > 0 && p.pr > 0 {
			cg := map[string]any{
				"sha":    p.sha,
				"branch": p.branch,
				"pr":     p.pr,
				"url":    p.url,
				"files":  p.contextFiles,
			}
			if p.contextGateLabel != "" {
				cg["label"] = p.contextGateLabel
			}
			if p.contextGateErr != "" {
				cg["label_error"] = clipText(p.contextGateErr, 500)
			}
			_, err = jr.Append(rec.Project, rec.Item, lanerec.KindContextGated, cg)
		}
	}
	switch f := p.prePR; {
	case err == nil && f != nil:
		// Not a push failure: the lane can fix it, so the foreman wakes it (and counts push_failed
		// only for a push that failed). The branch is recorded with the commit that was checked.
		fields := map[string]any{
			"sha": f.sha, "branch": p.branch, "reason": f.reason(),
		}
		if f.verdict != "" {
			fields["verdict"] = f.verdict
		} else {
			fields["command"] = f.command
			fields["exit"] = f.exit
			fields["timed_out"] = f.timedOut
			fields["output"] = tailText(f.output, prePRJournalOutput)
		}
		maps.Copy(fields, f.slot)
		_, err = jr.Append(rec.Project, rec.Item, lanerec.KindPrePRFailed, fields)
	case err == nil && pushErr != nil:
		fields := map[string]any{"reason": "push failed", "output": clipText(pushErr.Error(), 1500)}
		var se *slotError
		if errors.As(pushErr, &se) {
			fields = se.journalFields()
		}
		_, err = jr.Append(rec.Project, rec.Item, lanerec.KindPushFailed, fields)
	}
	if err != nil {
		fmt.Fprintln(stderr, "push: warning: the journal was not written:", err)
	}
}

// clipText keeps the first n bytes of s, cut at a rune boundary.
func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}

// tailText keeps the last n bytes of s, cut at a rune boundary and marked when cut.
func tailText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return "(cut)\n" + s
}

// maxStrayLines bounds the stray files a pull request body lists; the journal keeps them all.
const maxStrayLines = 50

// predictedPaths reads the predicted paths of the board item of the lane rec. It is a variable
// so a test needs no board. A nil result means the paths are unknown, and nothing is compared.
var predictedPaths = readPredictedPaths

func readPredictedPaths(ctx context.Context, rec lanerec.Info) ([]string, error) {
	a, _, err := loadProject(rec.Root)
	if err != nil {
		return nil, err
	}
	t, err := openTracker(ctx, a)
	if err != nil {
		return nil, err
	}
	items, err := t.List(ctx, "")
	if err != nil {
		return nil, err
	}
	item, err := board.Find(items, rec.Item)
	if err != nil {
		return nil, err
	}
	spec, _, err := lane.ParseSpec(item.Body)
	if err != nil {
		return nil, err
	}
	return spec.Paths, nil
}

// strayFiles returns the files the branch in dir changed outside its item's predicted paths,
// sorted, or nil outside a lane, for an item that predicts none, or when they cannot be read:
// the check never stops a push, so a failure is a warning.
func strayFiles(ctx context.Context, dir string, stderr io.Writer) []string {
	jr, err := journal.New("")
	if err != nil {
		return nil
	}
	rec, err := lanerec.FindState(jr, dir)
	if err != nil {
		return nil
	}
	warn := func(err error) []string {
		fmt.Fprintln(stderr, "push: warning: files outside the predicted paths were not checked:", err)
		return nil
	}
	want, err := predictedPaths(ctx, rec)
	if err != nil {
		return warn(err)
	}
	if len(want) == 0 {
		return nil
	}
	base := rec.Base
	if base == "" {
		base = "origin/main"
	}
	changed, err := diffPathsAt(ctx, dir, nil, base, "HEAD")
	if err != nil {
		return warn(err)
	}
	var out []string
	for _, f := range changed {
		if !slices.ContainsFunc(want, func(p string) bool { return p == "." || f == p || strings.HasPrefix(f, p+"/") }) {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

// withStrays adds one fixed line per stray file to a pull request body. A file name is the
// branch's text, so it is shown quoted inside a code span and cannot start markup.
func withStrays(body string, strays []string) string {
	if len(strays) == 0 {
		return body
	}
	var b strings.Builder
	b.WriteString(strings.TrimRight(body, "\n"))
	fmt.Fprintf(&b, "\n\nFiles outside the predicted paths (%d):\n\n", len(strays))
	for i, f := range strays {
		if i == maxStrayLines {
			fmt.Fprintf(&b, "- and %d more\n", len(strays)-i)
			break
		}
		if q := strconv.QuoteToGraphic(f); q != `"`+f+`"` { // only a name with odd characters needs quotes
			f = q
		}
		fmt.Fprintf(&b, "- `%s`\n", strings.ReplaceAll(f, "`", "'"))
	}
	return b.String()
}

// strayCount is how many files the lane's latest push in its current run changed outside the
// item's predicted paths.
func strayCount(entries []journal.Entry) int {
	run := foreman.Run(entries)
	for i := len(run) - 1; i >= 0; i-- {
		if run[i].Kind != lanerec.KindPush {
			continue
		}
		switch v := run[i].Fields["stray_files"].(type) {
		case []string:
			return len(v)
		case []any:
			return len(v)
		}
		return 0
	}
	return 0
}
