package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

const nextUsage = `  gh-hyperion next [-C dir] [--json]
      Reads the board, the journal, open pull requests on origin's repository (as the GitHub
      App's read-only token, else the board token; no gh login) and whether a foreman runs,
      and prints what should happen next and why. Covers running lanes and their last sign of
      life, pull requests ready for review or waiting on CI, items in Needs you and why,
      whether a foreman runs, and the head of Ready. Changes nothing. Exit 0 on success, 1 on
      an error, 2 on bad usage.`

// nextReadyLimit caps how many Ready items appear in the brief so it stays short at session
// start.
const nextReadyLimit = 5

// nextOpenPRLimit caps how many open pull requests are read in one pass.
const nextOpenPRLimit = 20

// findForeman reports whether a foreman process is running for the project; tests replace it.
var findForeman = detectForeman

// openPRsQuery lists open pull requests on the repository, newest activity first.
const openPRsQuery = `query($owner: String!, $name: String!, $first: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequests(states: OPEN, first: $first, orderBy: {field: UPDATED_AT, direction: DESC}) {
      nodes {
        number
        title
        url
        isDraft
        headRefName
        headRefOid
        baseRefName
        mergeable
        reviewDecision
        createdAt
        author { login }
      }
    }
  }
}`

type openPR struct {
	Number         int
	Title          string
	URL            string
	IsDraft        bool
	HeadRefName    string
	HeadRefOid     string
	BaseRefName    string
	Mergeable      string
	ReviewDecision string
	CreatedAt      time.Time
	Author         string
}

type nextReport struct {
	Project      string         `json:"project"`
	Repo         string         `json:"repo,omitempty"`
	GeneratedAt  string         `json:"generated_at"`
	Next         []nextAction   `json:"next"`
	Foreman      nextForeman    `json:"foreman"`
	Board        nextBoard      `json:"board"`
	Lanes        []nextLane     `json:"lanes"`
	PullRequests []nextPR       `json:"pull_requests"`
	NeedsYou     []nextNeedsYou `json:"needs_you"`
	StaleLocks   []staleLock    `json:"stale_locks,omitempty"`
	Ready        []nextReady    `json:"ready"`
	ReadyTotal   int            `json:"ready_total"`
	Errors       []string       `json:"errors,omitempty"`
}

type nextAction struct {
	Kind    string `json:"kind"`
	Summary string `json:"summary"`
	Why     string `json:"why"`
	Item    string `json:"item,omitempty"`
	Ref     string `json:"ref,omitempty"`
	PR      int    `json:"pr,omitempty"`
	Lane    string `json:"lane,omitempty"`
	Command string `json:"command,omitempty"`
}

type nextForeman struct {
	Running bool   `json:"running"`
	PID     int    `json:"pid,omitempty"`
	Since   string `json:"since,omitempty"`
	AgeSecs int    `json:"age_seconds,omitempty"`
	// Halted is the project's halt (`hyp foreman halt`), when one is set: no claims and no wakes.
	Halted *foreman.Pause `json:"halted,omitempty"`
}

type nextBoard struct {
	MaxLanes   int `json:"max_lanes"`
	Inbox      int `json:"inbox"`
	Ready      int `json:"ready"`
	InProgress int `json:"in_progress"`
	InReview   int `json:"in_review"`
	NeedsYou   int `json:"needs_you"`
	Done       int `json:"done"`
}

type nextLane struct {
	Item            string `json:"item"`
	Ref             string `json:"ref,omitempty"`
	Status          string `json:"status"`
	Lane            string `json:"lane"`
	Host            string `json:"host"`
	Activity        string `json:"activity"`
	LastEvent       string `json:"last_event,omitempty"`
	LastTool        string `json:"last_tool,omitempty"`
	LastSeen        string `json:"last_seen,omitempty"`
	LastAgeSecs     int    `json:"last_age_seconds,omitempty"`
	UnpushedCommits int    `json:"unpushed_commits,omitempty"`
	StrayFiles      int    `json:"stray_files,omitempty"`
	Branch          string `json:"branch,omitempty"`
	Worktree        string `json:"worktree,omitempty"`
	PR              int    `json:"pr,omitempty"`
	Verdict         string `json:"verdict,omitempty"`
	VerdictReason   string `json:"verdict_reason,omitempty"`
	Review          string `json:"review,omitempty"`
	Gated           string `json:"gated,omitempty"`
	Title           string `json:"title"`
	AutoMergeError  string `json:"automerge_error,omitempty"`
	Error           string `json:"error,omitempty"`
}

type nextPR struct {
	Number  int      `json:"number"`
	Title   string   `json:"title"`
	URL     string   `json:"url"`
	Author  string   `json:"author,omitempty"`
	Branch  string   `json:"branch,omitempty"`
	Draft   bool     `json:"draft,omitempty"`
	State   string   `json:"state"`
	Verdict string   `json:"verdict,omitempty"`
	Kind    string   `json:"kind,omitempty"`
	Reason  string   `json:"reason,omitempty"`
	Review  string   `json:"review,omitempty"`
	Pending []string `json:"pending,omitempty"`
	Failing []string `json:"failing,omitempty"`
	Lane    string   `json:"lane,omitempty"`
	Item    string   `json:"item,omitempty"`
	Ref     string   `json:"ref,omitempty"`
	Gated   string   `json:"gated,omitempty"`
	Error   string   `json:"error,omitempty"`
}

type nextNeedsYou struct {
	Item    string `json:"item"`
	Ref     string `json:"ref,omitempty"`
	Title   string `json:"title"`
	Lane    string `json:"lane,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Reason  string `json:"reason"`
	Since   string `json:"since,omitempty"`
	AgeSecs int    `json:"age_seconds,omitempty"`
	Screen  string `json:"screen,omitempty"`
	PR      int    `json:"pr,omitempty"`
	Gated   string `json:"gated,omitempty"`
}

type nextReady struct {
	Item      string `json:"item"`
	Ref       string `json:"ref,omitempty"`
	Priority  string `json:"priority,omitempty"`
	Size      string `json:"size,omitempty"`
	Title     string `json:"title"`
	Gated     string `json:"gated,omitempty"`
	Claimable bool   `json:"claimable"`
	Blocked   string `json:"blocked,omitempty"`
}

func nextCmd(args []string, stdout, stderr io.Writer) int {
	var dir string
	var asJSON bool
	fs := flag.NewFlagSet("next", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+nextUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), foremanWait)
	defer cancel()
	rep, err := doNext(ctx, dir, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "next:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "next", rep)
	}
	printNext(stdout, rep)
	return 0
}

func doNext(ctx context.Context, dir string, stderr io.Writer) (nextReport, error) {
	e, err := openLaneEnv(ctx, dir)
	if err != nil {
		return nextReport{}, err
	}
	items, err := e.t.List(ctx, "")
	if err != nil {
		return nextReport{}, err
	}
	return doNextOn(ctx, e, items, stderr)
}

// doNextOn is doNext for a caller that has opened the project and read the board already.
func doNextOn(ctx context.Context, e *laneEnv, items []board.Item, stderr io.Writer) (nextReport, error) {
	halted, err := foreman.ReadHalt(e.jr, e.a.Project.Name)
	if err != nil {
		return nextReport{}, err
	}
	rep := nextReport{
		Project:      e.a.Project.Name,
		GeneratedAt:  e.now.UTC().Format(time.RFC3339),
		Foreman:      findForeman(e.root, e.a.Project.Name, e.now),
		Board:        countBoard(items, e.a.Project.MaxLanes),
		Lanes:        []nextLane{},
		PullRequests: []nextPR{},
		NeedsYou:     []nextNeedsYou{},
		Ready:        []nextReady{},
	}
	rep.Foreman.Halted = halted

	owner, repoName := resolveRepo(ctx, e.root, items)
	if owner != "" && repoName != "" {
		rep.Repo = owner + "/" + repoName
	}

	// Read local state for running lanes (read-only: never creates files or directories).
	running := lane.Running(items)
	sort.SliceStable(running, func(i, j int) bool { return laneRank(running[i].Lane) < laneRank(running[j].Lane) })
	type laneCtx struct {
		item  board.Item
		local localLane
		prNum int
		err   error
	}
	laneStates := make([]laneCtx, len(running))
	laneByPR := map[int]int{}
	laneByBranch := map[string]int{}
	var localItems []string
	turns := map[string]string{} // the headless lanes' states
	for i, it := range running {
		turn, terr := lane.TurnRunning(e.jr, e.a.Project.Name, it.ID) // before the journal, as in status
		l, lerr := readLocalReadOnly(e.jr, e.a.Project.Name, it)
		if lerr == nil && l.Headless {
			lerr = terr
			turns[it.ID] = turnState(turn)
		}
		prNum := foreman.PRNumber(l.Entries)
		laneStates[i] = laneCtx{item: it, local: l, prNum: prNum, err: lerr}
		if lerr == nil && l.Local && !l.Headless && !foreman.Operator(l.Entries) {
			localItems = append(localItems, it.ID)
		}
		if prNum > 0 {
			laneByPR[prNum] = i
		}
		if l.Local && l.Branch != "" {
			laneByBranch[l.Branch] = i
		}
	}
	panes := probePanes(ctx, localItems)
	turnLimit := time.Duration(e.a.Deadlines.LaneTurnMinutes)*time.Minute + 2*time.Minute

	// Open one read-only GitHub client for origin's repository (App token when configured,
	// else board token) and read open pull requests plus verdicts.
	var gh *gitHub
	verdicts := map[int]*watch.Verdict{}
	if owner != "" && repoName != "" {
		gh, err = openGitHub(ctx, owner, repoName, readPerms, stderr)
		if err != nil {
			rep.Errors = append(rep.Errors, "pull requests: "+err.Error())
		} else {
			defer gh.Close()
			openPRs, perr := fetchOpenPRs(ctx, gh.Client, owner, repoName, nextOpenPRLimit)
			if perr != nil {
				rep.Errors = append(rep.Errors, "pull requests: "+perr.Error())
			} else {
				for _, op := range openPRs {
					idx := -1
					if i, ok := laneByPR[op.Number]; ok {
						idx = i
					} else if i, ok := laneByBranch[op.HeadRefName]; ok {
						idx = i
						if laneStates[i].prNum == 0 {
							laneStates[i].prNum = op.Number
							laneByPR[op.Number] = i
						}
					}
					var since watch.Since
					if idx >= 0 {
						since, _ = foreman.SinceFor(laneStates[idx].local.Entries, op.HeadRefOid)
					}
					prRow := nextPR{
						Number: op.Number,
						Title:  oneLine(op.Title, 160),
						URL:    op.URL,
						Author: oneLine(op.Author, 80),
						Branch: oneLine(op.HeadRefName, 120),
						Draft:  op.IsDraft,
						Review: strings.ToLower(op.ReviewDecision),
					}
					if idx >= 0 {
						it := laneStates[idx].item
						prRow.Lane = it.Lane
						prRow.Item = it.ID
						prRow.Ref = it.Ref()
						prRow.Gated = lane.Gated(it, e.a.Gates.Human)
					} else if it, ok := findPRItem(items, owner+"/"+repoName, op.Number); ok {
						prRow.Item = it.ID
						prRow.Ref = it.Ref()
						prRow.Gated = lane.Gated(it, e.a.Gates.Human)
					}
					snap, ferr := watch.Fetch(ctx, gh.Client, owner, repoName, op.Number)
					if ferr != nil {
						prRow.State = "error"
						prRow.Error = oneLine(ferr.Error(), 200)
					} else {
						v := watch.Evaluate(snap, limitsOf(e.a), since, e.now)
						verdicts[op.Number] = &v
						prRow.Verdict = v.Verdict
						prRow.Kind = v.Kind
						prRow.Reason = oneLine(v.Reason, 200)
						prRow.Review = v.Review
						prRow.State = classifyPR(snap.Draft, v)
						prRow.Pending = v.Pending
						for _, f := range v.Failing {
							prRow.Failing = append(prRow.Failing, f.Name+" ("+f.Conclusion+")")
						}
					}
					rep.PullRequests = append(rep.PullRequests, prRow)
				}
			}
		}
	}
	sort.SliceStable(rep.PullRequests, func(i, j int) bool {
		ri, rj := prRank(rep.PullRequests[i].State), prRank(rep.PullRequests[j].State)
		if ri != rj {
			return ri < rj
		}
		return rep.PullRequests[i].Number < rep.PullRequests[j].Number
	})

	// Claim locks left on items with no lane (ADR 0019). Reported, never deleted here.
	if locks, err := staleLocksFor(ctx, e, gh, owner, repoName, items, stderr); err != nil {
		rep.Errors = append(rep.Errors, "claim locks: "+oneLine(err.Error(), 200))
	} else {
		rep.StaleLocks = locks
	}

	// Build running lane summaries; check a lane's journaled PR even if it merged or closed.
	prByItem := map[string]nextPR{}
	for _, pr := range rep.PullRequests {
		if pr.Item != "" {
			prByItem[pr.Item] = pr
		}
	}
	for i := range laneStates {
		ls := &laneStates[i]
		it := ls.item
		nl := nextLane{
			Item:     it.ID,
			Ref:      it.Ref(),
			Status:   it.Status,
			Lane:     it.Lane,
			Host:     "other",
			Activity: "other-host",
			Gated:    lane.Gated(it, e.a.Gates.Human),
			Title:    oneLine(it.Title, 160),
		}
		if ls.err != nil {
			nl.Error = ls.err.Error()
			rep.Lanes = append(rep.Lanes, nl)
			continue
		}
		if ls.local.Local {
			nl.Host = "local"
			nl.Branch = ls.local.Branch
			nl.Worktree = ls.local.Worktree
			pane := panes[it.ID]
			if ls.local.Headless {
				pane = turns[it.ID]
			}
			choke := foreman.Detect(foreman.ChokeInput{
				Beat:      ls.local.Beat,
				Entries:   ls.local.Entries,
				Screen:    ls.local.Screen,
				Pane:      pane,
				Headless:  ls.local.Headless,
				Now:       e.now,
				TurnLimit: turnLimit,
			})
			nl.Activity = choke.State
			fillLastSign(&nl, ls.local, e.now)
			if nl.Activity == foreman.StateTurnEnded || nl.Activity == foreman.StateStale || nl.Activity == foreman.StateChoked {
				base := ls.local.Base
				if base == "" {
					base = e.a.Project.Base
				}
				nl.UnpushedCommits = countUnpushed(ctx, ls.local.Worktree, base, ls.local.Entries)
			}
			nl.StrayFiles = strayCount(ls.local.Entries)
			if ls.prNum > 0 {
				nl.PR = ls.prNum
				if amErr := foreman.AutoMergeError(ls.local.Entries, ls.prNum); amErr != "" {
					nl.AutoMergeError = oneLine(amErr, 200)
				}
				if v, ok := verdicts[ls.prNum]; ok {
					nl.Verdict, nl.VerdictReason, nl.Review = v.Verdict, oneLine(v.Reason, 200), v.Review
				} else if v, verr := fetchLaneVerdict(ctx, e, gh, owner+"/"+repoName, it, ls.local, ls.prNum, stderr); verr != nil {
					nl.Error = oneLine(verr.Error(), 200)
				} else if v != nil {
					verdicts[ls.prNum] = v
					nl.Verdict, nl.VerdictReason, nl.Review = v.Verdict, oneLine(v.Reason, 200), v.Review
				}
			}
		}
		rep.Lanes = append(rep.Lanes, nl)
	}

	// Items in Needs you and why.
	for _, it := range items {
		if it.Status != board.NeedsYou {
			continue
		}
		rep.NeedsYou = append(rep.NeedsYou, buildNeedsYou(e.jr, e.a, it, prByItem, e.now))
	}

	// Head of Ready, in claim order.
	rep.Ready, rep.ReadyTotal = buildReady(items, e.a, len(running))

	// Decide what should happen next and why.
	rep.Next = decideNext(rep, items, e.a)
	return rep, nil
}

// readLocalReadOnly reads a lane's journal and (when claimed locally) its heartbeat and
// last screen observation without creating any state directories or files.
func readLocalReadOnly(jr *journal.Journal, project string, item board.Item) (localLane, error) {
	l := localLane{}
	var err error
	if l.Entries, err = jr.Read(project, item.ID); err != nil {
		return l, err
	}
	if claim, open := openClaim(l.Entries); open {
		l.Local = true
		l.Worktree, _ = claim.Fields["worktree"].(string)
		l.Branch, _ = claim.Fields["branch"].(string)
		l.Base, _ = claim.Fields["base"].(string)
		if rec, err := lanerec.ReadState(jr, project, item.ID); err == nil {
			l.Headless = rec.Runner == lanerec.RunnerHeadless
		}
		switch b, err := hook.ReadBeat(jr, project, item.ID); {
		case err == nil:
			l.Beat = &b
		case !errors.Is(err, fs.ErrNotExist):
			return l, err
		}
		if p, err := jr.File(project, item.ID, ".choke"); err == nil {
			if scr, serr := foreman.ReadScreen(p); serr != nil {
				return l, serr
			} else {
				l.Screen = scr
			}
		}
	}
	return l, nil
}

func fillLastSign(nl *nextLane, l localLane, now time.Time) {
	var baseline time.Time
	for i := len(l.Entries) - 1; i >= 0; i-- {
		switch l.Entries[i].Kind {
		case lanerec.KindClaim, lanerec.KindWake, lanerec.KindReviewWake, lanerec.KindResumed, lanerec.KindEscalate:
			baseline = l.Entries[i].Time
		}
		if !baseline.IsZero() {
			break
		}
	}
	var bestTime time.Time
	if len(l.Entries) > 0 {
		last := l.Entries[len(l.Entries)-1]
		bestTime = last.Time
		nl.LastEvent = last.Kind
		nl.LastSeen = last.Time.UTC().Format(time.RFC3339)
		nl.LastAgeSecs = nonNegSecs(now.Sub(last.Time))
	}
	if l.Beat != nil && !l.Beat.IsIdlePrompt() && (baseline.IsZero() || !l.Beat.Time.Before(baseline)) && !l.Beat.Time.Before(bestTime) {
		ev := l.Beat.Event
		if ev == "Notification" && l.Beat.NotificationType != "" {
			ev = l.Beat.NotificationType
		}
		bestTime = l.Beat.Time
		nl.LastEvent = ev
		nl.LastTool = l.Beat.Tool
		nl.LastSeen = l.Beat.Time.UTC().Format(time.RFC3339)
		nl.LastAgeSecs = nonNegSecs(now.Sub(l.Beat.Time))
	}
	if l.Screen.Hash != "" && !l.Screen.Seen.IsZero() && (baseline.IsZero() || !l.Screen.Seen.Before(baseline)) && l.Screen.Seen.After(bestTime) {
		nl.LastEvent = "screen"
		nl.LastTool = ""
		nl.LastSeen = l.Screen.Seen.UTC().Format(time.RFC3339)
		nl.LastAgeSecs = nonNegSecs(now.Sub(l.Screen.Seen))
	}
}

func countUnpushed(ctx context.Context, worktree, base string, entries []journal.Entry) int {
	if worktree == "" {
		return 0
	}
	if _, err := os.Stat(worktree); err != nil {
		return 0
	}
	head, err := lane.Git(ctx, worktree, "rev-parse", "HEAD")
	if err != nil || head == "" || head == foreman.Pushed(entries) {
		return 0
	}
	out, err := lane.Git(ctx, worktree, "rev-list", "--count", base+"..HEAD")
	if err != nil {
		return 0
	}
	n := 0
	fmt.Sscanf(out, "%d", &n)
	return n
}

func fetchLaneVerdict(ctx context.Context, e *laneEnv, shared *gitHub, sharedRepo string, item board.Item, l localLane, prNum int, stderr io.Writer) (*watch.Verdict, error) {
	owner, name, ok := strings.Cut(item.Repo, "/")
	if !ok {
		owner, name, ok = strings.Cut(sharedRepo, "/")
		if !ok {
			return nil, nil
		}
	}
	gh := shared
	if gh == nil || !strings.EqualFold(owner+"/"+name, sharedRepo) {
		var err error
		gh, err = openGitHub(ctx, owner, name, readPerms, stderr)
		if err != nil {
			return nil, err
		}
		defer gh.Close()
	}
	snap, err := watch.Fetch(ctx, gh.Client, owner, name, prNum)
	if err != nil {
		return nil, err
	}
	since, _ := foreman.SinceFor(l.Entries, snap.Head)
	v := watch.Evaluate(snap, limitsOf(e.a), since, e.now)
	return &v, nil
}

func fetchOpenPRs(ctx context.Context, d watch.Doer, owner, name string, limit int) ([]openPR, error) {
	var data struct {
		Repository *struct {
			PullRequests struct {
				Nodes []struct {
					Number         int
					Title          string
					URL            string
					IsDraft        bool
					HeadRefName    string
					HeadRefOid     string
					BaseRefName    string
					Mergeable      string
					ReviewDecision string
					CreatedAt      time.Time
					Author         *struct {
						Login string
					}
				}
			}
		}
	}
	vars := map[string]any{"owner": owner, "name": name, "first": limit}
	if err := d.GraphQL(ctx, openPRsQuery, vars, &data); err != nil {
		return nil, err
	}
	if data.Repository == nil {
		return nil, fmt.Errorf("no repository %s/%s", owner, name)
	}
	out := make([]openPR, 0, len(data.Repository.PullRequests.Nodes))
	for _, n := range data.Repository.PullRequests.Nodes {
		p := openPR{
			Number:         n.Number,
			Title:          n.Title,
			URL:            n.URL,
			IsDraft:        n.IsDraft,
			HeadRefName:    n.HeadRefName,
			HeadRefOid:     n.HeadRefOid,
			BaseRefName:    n.BaseRefName,
			Mergeable:      n.Mergeable,
			ReviewDecision: n.ReviewDecision,
			CreatedAt:      n.CreatedAt,
		}
		if n.Author != nil {
			p.Author = n.Author.Login
		}
		out = append(out, p)
	}
	return out, nil
}

func resolveRepo(ctx context.Context, root string, items []board.Item) (owner, repo string) {
	if r, err := push.Origin(ctx, root); err == nil {
		return r.Owner, r.Repo
	}
	for _, it := range items {
		if o, n, ok := strings.Cut(it.Repo, "/"); ok && o != "" && n != "" {
			return o, n
		}
	}
	return "", ""
}

func findPRItem(items []board.Item, repo string, number int) (board.Item, bool) {
	for _, it := range items {
		if it.Kind == board.KindPullRequest && it.Number == number && strings.EqualFold(it.Repo, repo) {
			return it, true
		}
	}
	return board.Item{}, false
}

func countBoard(items []board.Item, maxLanes int) nextBoard {
	b := nextBoard{MaxLanes: maxLanes}
	for _, it := range items {
		switch it.Status {
		case board.Inbox:
			b.Inbox++
		case board.Ready:
			b.Ready++
		case board.InProgress:
			b.InProgress++
		case board.InReview:
			b.InReview++
		case board.NeedsYou:
			b.NeedsYou++
		case board.Done:
			b.Done++
		}
	}
	return b
}

func classifyPR(draft bool, v watch.Verdict) string {
	if draft {
		return "draft"
	}
	switch v.Verdict {
	case watch.Red:
		if v.Kind == watch.KindConflict {
			return "conflict"
		}
		return "ci-failed"
	case watch.NoStart, watch.Deadline:
		return "ci-stalled"
	case watch.Pending:
		return "waiting-on-ci"
	case watch.Green:
		switch v.Review {
		case "approved":
			return "ready-to-merge"
		case "changes_requested":
			return "changes-requested"
		default:
			return "awaiting-review"
		}
	default:
		return v.Verdict
	}
}

func prRank(state string) int {
	switch state {
	case "ready-to-merge":
		return 1
	case "awaiting-review":
		return 2
	case "changes-requested":
		return 3
	case "conflict":
		return 4
	case "ci-failed":
		return 5
	case "ci-stalled":
		return 6
	case "waiting-on-ci":
		return 7
	case "draft":
		return 8
	default:
		return 9
	}
}

func buildNeedsYou(jr *journal.Journal, a *adapter.Adapter, it board.Item, prByItem map[string]nextPR, now time.Time) nextNeedsYou {
	ny := nextNeedsYou{
		Item:  it.ID,
		Ref:   it.Ref(),
		Title: oneLine(it.Title, 160),
		Lane:  it.Lane,
		Gated: lane.Gated(it, a.Gates.Human),
	}
	if pr, ok := prByItem[it.ID]; ok {
		ny.PR = pr.Number
	}
	entries, err := jr.Read(a.Project.Name, it.ID)
	if err == nil {
		if ny.PR == 0 {
			ny.PR = foreman.PRNumber(entries)
		}
		if e, ok := lastEntry(entries, lanerec.KindNeedsYou); ok {
			ny.Kind = strField(e, "failure_kind")
			ny.Reason = oneLine(strField(e, "reason"), 240)
			ny.Screen = strField(e, "screen")
			ny.Since = e.Time.UTC().Format(time.RFC3339)
			ny.AgeSecs = nonNegSecs(now.Sub(e.Time))
		}
		if ny.Reason == "" {
			for i := len(entries) - 1; i >= 0; i-- {
				e := entries[i]
				switch e.Kind {
				case lanerec.KindFailure, lanerec.KindPrePRFailed, lanerec.KindRebaseFailed, lanerec.KindPushFailed:
					ny.Kind = strField(e, "failure_kind")
					if ny.Kind == "" {
						ny.Kind = e.Kind
					}
					ny.Reason = oneLine(strField(e, "reason"), 240)
					if ny.Reason == "" {
						ny.Reason = oneLine(strField(e, "error"), 240)
					}
					ny.Since = e.Time.UTC().Format(time.RFC3339)
					ny.AgeSecs = nonNegSecs(now.Sub(e.Time))
				}
				if ny.Reason != "" {
					break
				}
			}
		}
	}
	if ny.Reason == "" {
		switch {
		case ny.Gated != "":
			ny.Kind = foreman.KindGate
			ny.Reason = fmt.Sprintf("under human gate %q", ny.Gated)
		case prByItem[it.ID].Reason != "" && (prByItem[it.ID].Verdict == watch.Red || prByItem[it.ID].Verdict == watch.NoStart || prByItem[it.ID].Verdict == watch.Deadline):
			ny.Kind = prByItem[it.ID].Kind
			ny.Reason = prByItem[it.ID].Reason
		default:
			ny.Reason = "no reason recorded in local journal"
		}
	}
	return ny
}

func strField(e journal.Entry, key string) string {
	s, _ := e.Fields[key].(string)
	return s
}

func buildReady(items []board.Item, a *adapter.Adapter, runningCount int) ([]nextReady, int) {
	var cands []board.Item
	for _, it := range items {
		if it.Status == board.Ready {
			cands = append(cands, it)
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		return lane.PriorityRank(cands[i].Priority) < lane.PriorityRank(cands[j].Priority)
	})
	total := len(cands)
	if len(cands) > nextReadyLimit {
		cands = cands[:nextReadyLimit]
	}

	full := runningCount >= a.Project.MaxLanes
	out := make([]nextReady, 0, len(cands))
	for _, it := range cands {
		nr := nextReady{
			Item:     it.ID,
			Ref:      it.Ref(),
			Priority: it.Priority,
			Size:     it.Size,
			Title:    oneLine(it.Title, 160),
			Gated:    lane.Gated(it, a.Gates.Human),
		}
		if full {
			nr.Blocked = fmt.Sprintf("all %d lane slots are full", a.Project.MaxLanes)
		} else {
			_, err := lane.Pick(lane.PickInput{
				Items:    items,
				MaxLanes: a.Project.MaxLanes,
				Gates:    a.Gates.Human,
				Only:     it.ID,
			})
			if err == nil {
				nr.Claimable = true
			} else {
				// lane.Pick prefixes Only errors with "<desc>: <reason>"; strip it when present.
				msg := err.Error()
				if prefix := lane.Describe(it) + ": "; strings.HasPrefix(msg, prefix) {
					msg = strings.TrimPrefix(msg, prefix)
				}
				nr.Blocked = oneLine(msg, 200)
			}
		}
		out = append(out, nr)
	}
	return out, total
}

// decideNext turns the gathered state into a short, priority-ordered list of what should
// happen next and why. Always returns at least one action.
func decideNext(rep nextReport, items []board.Item, a *adapter.Adapter) []nextAction {
	var acts []nextAction

	needsYouItem := map[string]bool{}
	for _, ny := range rep.NeedsYou {
		needsYouItem[ny.Item] = true
		label := labelOf(ny.Ref, ny.Item)
		why := ny.Reason
		if ny.Kind != "" {
			why = fmt.Sprintf("Needs you (%s): %s", ny.Kind, ny.Reason)
		} else {
			why = "Needs you: " + ny.Reason
		}
		acts = append(acts, nextAction{
			Kind:    "unblock",
			Summary: fmt.Sprintf("unblock %s (%s)", label, ny.Title),
			Why:     why,
			Item:    ny.Item,
			Ref:     ny.Ref,
			PR:      ny.PR,
			Lane:    ny.Lane,
		})
	}

	// Local running lanes needing immediate attention: permission prompts, merged/closed PRs,
	// or unpushed commits when no foreman runs.
	activeLocal := 0
	laneByPR := map[int]nextLane{}
	for _, l := range rep.Lanes {
		if l.PR > 0 {
			laneByPR[l.PR] = l
		}
		if l.Host != "local" {
			continue
		}
		if !needsYouItem[l.Item] && l.Verdict != watch.Merged && l.Verdict != watch.Closed {
			activeLocal++
		}
		label := labelOf(l.Ref, l.Item)
		switch {
		case l.Verdict == watch.Merged && !rep.Foreman.Running:
			acts = append(acts, nextAction{
				Kind:    "close-lane",
				Summary: fmt.Sprintf("close lane %s (%s)", l.Lane, label),
				Why:     fmt.Sprintf("PR #%d merged and no foreman is running to free the slot", l.PR),
				Item:    l.Item,
				Ref:     l.Ref,
				PR:      l.PR,
				Lane:    l.Lane,
				Command: fmt.Sprintf("hyp board move %s Done && hyp lane done %s", l.Item, l.Item),
			})
		case l.Verdict == watch.Closed && !needsYouItem[l.Item]:
			acts = append(acts, nextAction{
				Kind:    "unblock",
				Summary: fmt.Sprintf("decide on lane %s (%s)", l.Lane, label),
				Why:     fmt.Sprintf("PR #%d was closed without merging", l.PR),
				Item:    l.Item,
				Ref:     l.Ref,
				PR:      l.PR,
				Lane:    l.Lane,
			})
		case l.Activity == foreman.StatePermissionPrompt && !needsYouItem[l.Item]:
			acts = append(acts, nextAction{
				Kind:    "unblock",
				Summary: fmt.Sprintf("answer permission prompt in lane %s (%s)", l.Lane, label),
				Why:     "the harness is waiting for human approval",
				Item:    l.Item,
				Ref:     l.Ref,
				Lane:    l.Lane,
			})
		case l.Activity == foreman.StateTurnEnded && l.UnpushedCommits > 0 && !rep.Foreman.Running && !needsYouItem[l.Item]:
			acts = append(acts, nextAction{
				Kind:    "push-lane",
				Summary: fmt.Sprintf("push lane %s (%s)", l.Lane, label),
				Why:     fmt.Sprintf("turn ended with %d unpushed commit%s and no foreman is running", l.UnpushedCommits, plural(l.UnpushedCommits)),
				Item:    l.Item,
				Ref:     l.Ref,
				Lane:    l.Lane,
				Command: fmt.Sprintf("hyp push -C %s", l.Worktree),
			})
		case l.Activity == foreman.StateStale && l.UnpushedCommits > 0 && !needsYouItem[l.Item]:
			why := fmt.Sprintf("stale with %d unpushed commit%s", l.UnpushedCommits, plural(l.UnpushedCommits))
			if l.LastSeen != "" {
				why = fmt.Sprintf("stale (%s) with %d unpushed commit%s", ageSecs(l.LastAgeSecs), l.UnpushedCommits, plural(l.UnpushedCommits))
			}
			if !rep.Foreman.Running {
				why += " and no foreman is running"
			}
			acts = append(acts, nextAction{
				Kind:    "push-lane",
				Summary: fmt.Sprintf("push or resume lane %s (%s)", l.Lane, label),
				Why:     why,
				Item:    l.Item,
				Ref:     l.Ref,
				Lane:    l.Lane,
				Command: fmt.Sprintf("hyp push -C %s", l.Worktree),
			})
		}
	}

	// Open pull requests waiting on a person (or broken without a foreman waking their lane).
	for _, pr := range rep.PullRequests {
		if pr.Item != "" && needsYouItem[pr.Item] {
			continue // already listed under unblock
		}
		switch pr.State {
		case "ready-to-merge":
			acts = append(acts, nextAction{
				Kind:    "merge",
				Summary: fmt.Sprintf("merge PR #%d (%s)", pr.Number, pr.Title),
				Why:     fmt.Sprintf("CI is green (%s) and review is approved; only a human merges", pr.Reason),
				Item:    pr.Item,
				Ref:     pr.Ref,
				PR:      pr.Number,
				Lane:    pr.Lane,
			})
		case "awaiting-review":
			why := fmt.Sprintf("CI is green (%s), awaiting review", pr.Reason)
			if pr.Gated != "" {
				why += fmt.Sprintf(" (human gate %q)", pr.Gated)
			}
			acts = append(acts, nextAction{
				Kind:    "review",
				Summary: fmt.Sprintf("review PR #%d (%s)", pr.Number, pr.Title),
				Why:     why,
				Item:    pr.Item,
				Ref:     pr.Ref,
				PR:      pr.Number,
				Lane:    pr.Lane,
			})
		case "changes-requested":
			l, inLane := laneByPR[pr.Number]
			if inLane && l.Host == "local" && l.Activity != foreman.StateOperator && rep.Foreman.Running {
				continue
			}
			why := "changes were requested on the pull request"
			if inLane && l.Activity == foreman.StateOperator {
				why = "changes were requested on the pull request (operator lane)"
			}
			acts = append(acts, nextAction{
				Kind:    "changes-requested",
				Summary: fmt.Sprintf("address review feedback on PR #%d (%s)", pr.Number, pr.Title),
				Why:     why,
				Item:    pr.Item,
				Ref:     pr.Ref,
				PR:      pr.Number,
				Lane:    pr.Lane,
			})
		case "conflict", "ci-failed", "ci-stalled":
			// If a local lane owns this PR, the foreman is running, and the failure is wakeable,
			// the foreman handles waking the lane automatically: not an operator-run lane,
			// which the foreman never wakes.
			l, inLane := laneByPR[pr.Number]
			if inLane && l.Host == "local" && l.Activity != foreman.StateOperator && rep.Foreman.Running && foreman.IsWakeable(pr.Kind) {
				continue
			}
			acts = append(acts, nextAction{
				Kind:    "fix-ci",
				Summary: fmt.Sprintf("fix PR #%d (%s)", pr.Number, pr.Title),
				Why:     pr.Reason,
				Item:    pr.Item,
				Ref:     pr.Ref,
				PR:      pr.Number,
				Lane:    pr.Lane,
			})
		}
	}

	// Local lanes running with no foreman watching them.
	if activeLocal > 0 && !rep.Foreman.Running {
		acts = append(acts, nextAction{
			Kind:    "start-foreman",
			Summary: "start the foreman",
			Why:     fmt.Sprintf("%d local lane%s running with no foreman watching CI or wakes", activeLocal, plural(activeLocal)),
		})
	}

	// Free lane slot and Ready work.
	if len(rep.Lanes) < a.Project.MaxLanes && rep.ReadyTotal > 0 {
		free := a.Project.MaxLanes - len(rep.Lanes)
		plan, err := lane.Pick(lane.PickInput{
			Items:    items,
			MaxLanes: a.Project.MaxLanes,
			Gates:    a.Gates.Human,
		})
		if err == nil {
			label := labelOf(plan.Item.Ref(), plan.Item.ID)
			which := "head of Ready"
			if over := aboveSizeNote(plan.Skipped, ""); over != "" {
				which = "first in Ready the foreman may claim; " + over
			}
			acts = append(acts, nextAction{
				Kind:    "claim",
				Summary: fmt.Sprintf("claim %s (%s)", label, oneLine(plan.Item.Title, 120)),
				Why:     fmt.Sprintf("%d of %d lane slot%s free; %s", free, a.Project.MaxLanes, plural(free), which),
				Item:    plan.Item.ID,
				Ref:     plan.Item.Ref(),
				Command: "hyp claim " + plan.Item.ID,
			})
		} else if len(rep.Ready) > 0 {
			head := rep.Ready[0]
			label := labelOf(head.Ref, head.Item)
			why := fmt.Sprintf("%d of %d lane slot%s free, but every Ready item is blocked (%s)", free, a.Project.MaxLanes, plural(free), head.Blocked)
			var none *lane.NoneError
			if errors.As(err, &none) {
				// The head's own reason is already there.
				if over := aboveSizeNote(none.Skipped, head.Item); over != "" {
					why += "; " + over
				}
			}
			acts = append(acts, nextAction{
				Kind:    "unblock-ready",
				Summary: fmt.Sprintf("review Ready head %s (%s)", label, head.Title),
				Why:     why,
				Item:    head.Item,
				Ref:     head.Ref,
			})
		}
	}

	if len(acts) > 0 {
		return acts
	}

	// Nothing urgent: check if active work or CI is in flight.
	if len(rep.Lanes) > 0 {
		var parts []string
		for _, l := range rep.Lanes {
			parts = append(parts, fmt.Sprintf("lane %s (%s, %s)", l.Lane, l.Activity, laneSignText(l)))
		}
		why := strings.Join(parts, "; ")
		if rep.Foreman.Running {
			why += fmt.Sprintf("; foreman running (pid %d)", rep.Foreman.PID)
		}
		return []nextAction{{
			Kind:    "wait",
			Summary: fmt.Sprintf("let %d running lane%s finish", len(rep.Lanes), plural(len(rep.Lanes))),
			Why:     why,
		}}
	}
	for _, pr := range rep.PullRequests {
		if pr.State == "waiting-on-ci" {
			return []nextAction{{
				Kind:    "wait",
				Summary: fmt.Sprintf("wait for CI on PR #%d (%s)", pr.Number, pr.Title),
				Why:     pr.Reason,
				PR:      pr.Number,
			}}
		}
	}
	if rep.Board.Inbox > 0 {
		return []nextAction{{
			Kind:    "triage-inbox",
			Summary: fmt.Sprintf("triage Inbox (%d item%s)", rep.Board.Inbox, plural(rep.Board.Inbox)),
			Why:     "no lanes running, no open pull requests, and Ready is empty",
			Command: "hyp plan",
		}}
	}
	return []nextAction{{
		Kind:    "idle",
		Summary: "idle",
		Why:     "no running lanes, no open pull requests, no items in Needs you, and Ready is empty",
	}}
}

// aboveSizeNote names the items a foreman claim passes over for their Size, and why, leaving
// out the item except.
func aboveSizeNote(skipped []lane.Skip, except string) string {
	var notes []string
	for _, s := range skipped {
		if s.AboveSize && s.Item.ID != except {
			notes = append(notes, fmt.Sprintf("passed over %s: %s", labelOf(s.Item.Ref(), s.Item.ID), s.Reason))
		}
	}
	return strings.Join(notes, "; ")
}

// ---- plain-text formatting ----

func printNext(w io.Writer, r nextReport) {
	if len(r.Next) == 1 {
		a := r.Next[0]
		fmt.Fprintf(w, "Next: %s -- %s\n", a.Summary, a.Why)
		if a.Command != "" {
			fmt.Fprintf(w, "  run: %s\n", a.Command)
		}
	} else {
		fmt.Fprintln(w, "Next:")
		for _, a := range r.Next {
			line := fmt.Sprintf("  - %s -- %s", a.Summary, a.Why)
			if a.Command != "" {
				line += " (" + a.Command + ")"
			}
			fmt.Fprintln(w, line)
		}
	}

	fmt.Fprintln(w)
	if r.Repo != "" {
		fmt.Fprintf(w, "Project: %s (%s)\n", r.Project, r.Repo)
	} else {
		fmt.Fprintf(w, "Project: %s\n", r.Project)
	}
	if h := r.Foreman.Halted; h != nil {
		fmt.Fprintf(w, "Halt: %s\n", foreman.HaltNote(*h, time.Time{}))
	}
	if r.Foreman.Running {
		if r.Foreman.Since != "" {
			fmt.Fprintf(w, "Foreman: running (pid %d, up %s)\n", r.Foreman.PID, ageSecs(r.Foreman.AgeSecs))
		} else {
			fmt.Fprintf(w, "Foreman: running (pid %d)\n", r.Foreman.PID)
		}
	} else {
		fmt.Fprintln(w, "Foreman: not running")
	}
	fmt.Fprintf(w, "Board: %d Inbox, %d Ready, %d In progress, %d In review, %d Needs you\n",
		r.Board.Inbox, r.Board.Ready, r.Board.InProgress, r.Board.InReview, r.Board.NeedsYou)

	if len(r.Lanes) == 0 {
		fmt.Fprintf(w, "Lanes: none (0/%d slots)\n", r.Board.MaxLanes)
	} else {
		fmt.Fprintf(w, "Lanes (%d/%d):\n", len(r.Lanes), r.Board.MaxLanes)
		for _, l := range r.Lanes {
			parts := []string{
				"lane " + l.Lane,
				labelOf(l.Ref, l.Item),
				l.Status,
				l.Activity,
				laneSignText(l),
			}
			if l.PR > 0 {
				prPart := fmt.Sprintf("PR #%d", l.PR)
				switch {
				case l.Verdict != "" && l.Review == watch.ReviewChangesRequested:
					prPart += " (" + l.Verdict + ", changes requested)"
				case l.Verdict != "":
					prPart += " (" + l.Verdict + ")"
				case l.Review == watch.ReviewChangesRequested:
					prPart += " (changes requested)"
				}
				parts = append(parts, prPart)
			}
			if l.UnpushedCommits > 0 {
				parts = append(parts, fmt.Sprintf("%d unpushed", l.UnpushedCommits))
			}
			if l.Error != "" {
				parts = append(parts, "err: "+l.Error)
			}
			parts = append(parts, l.Title)
			fmt.Fprintf(w, "  %s\n", strings.Join(parts, "  "))
		}
	}

	if len(r.PullRequests) == 0 {
		if len(r.Errors) > 0 {
			fmt.Fprintf(w, "Pull requests: unavailable (%s)\n", strings.Join(r.Errors, "; "))
		} else {
			fmt.Fprintln(w, "Pull requests: none")
		}
	} else {
		fmt.Fprintf(w, "Pull requests (%d):\n", len(r.PullRequests))
		for _, pr := range r.PullRequests {
			parts := []string{fmt.Sprintf("#%d", pr.Number), pr.State}
			if pr.Verdict != "" {
				ci := "CI: " + pr.Verdict
				if pr.Reason != "" {
					ci += " (" + pr.Reason + ")"
				}
				parts = append(parts, ci)
			} else if pr.Error != "" {
				parts = append(parts, "err: "+pr.Error)
			}
			if pr.Lane != "" {
				parts = append(parts, "lane "+pr.Lane)
			}
			parts = append(parts, pr.Title)
			if pr.URL != "" {
				parts = append(parts, pr.URL)
			}
			fmt.Fprintf(w, "  %s\n", strings.Join(parts, "  "))
		}
	}

	if len(r.NeedsYou) == 0 {
		fmt.Fprintln(w, "Needs you: none")
	} else {
		fmt.Fprintf(w, "Needs you (%d):\n", len(r.NeedsYou))
		for _, ny := range r.NeedsYou {
			parts := []string{labelOf(ny.Ref, ny.Item)}
			if ny.Lane != "" {
				parts = append(parts, "lane "+ny.Lane)
			}
			if ny.Kind != "" {
				parts = append(parts, "["+ny.Kind+"] "+ny.Reason)
			} else {
				parts = append(parts, ny.Reason)
			}
			parts = append(parts, ny.Title)
			fmt.Fprintf(w, "  %s\n", strings.Join(parts, "  "))
		}
	}

	if len(r.StaleLocks) > 0 {
		fmt.Fprintf(w, "Stale claim locks (%d):\n", len(r.StaleLocks))
		for _, sl := range r.StaleLocks {
			fmt.Fprintf(w, "  %s (%s)\n", sl.line(), sl.Command)
		}
	}

	if r.ReadyTotal == 0 {
		fmt.Fprintln(w, "Ready: none")
	} else {
		if len(r.Ready) < r.ReadyTotal {
			fmt.Fprintf(w, "Ready (top %d of %d):\n", len(r.Ready), r.ReadyTotal)
		} else {
			fmt.Fprintf(w, "Ready (%d):\n", r.ReadyTotal)
		}
		for i, rd := range r.Ready {
			prio := ""
			if rd.Priority != "" {
				prio = " [" + rd.Priority + "]"
			}
			status := "(claimable)"
			if !rd.Claimable {
				status = "(blocked: " + rd.Blocked + ")"
			}
			fmt.Fprintf(w, "  %d. %s%s %s %s\n", i+1, labelOf(rd.Ref, rd.Item), prio, rd.Title, status)
		}
	}
}

func labelOf(ref, id string) string {
	if ref != "" {
		return ref
	}
	return id
}

func laneSignText(l nextLane) string {
	if l.Host != "local" {
		return "other host"
	}
	if l.LastEvent == "" {
		return "no sign of life"
	}
	ev := l.LastEvent
	if l.LastTool != "" {
		ev += " (" + l.LastTool + ")"
	}
	return fmt.Sprintf("last: %s %s ago", ev, ageSecs(l.LastAgeSecs))
}

func ageSecs(s int) string {
	if s < 0 {
		s = 0
	}
	base := time.Unix(0, 0)
	return foreman.Age(base.Add(time.Duration(s)*time.Second), base)
}

func nonNegSecs(d time.Duration) int {
	if d < 0 {
		return 0
	}
	return int(d / time.Second)
}

// ---- foreman process detection ----

// detectForeman checks whether a foreman runs for the project: `hyp foreman run`, by the lock
// it holds, else rex/foreman.lua for projectRoot (or a sibling worktree of the same project).
// For the latter it reads /proc directly on Linux; elsewhere it falls back to `ps`.
func detectForeman(projectRoot, projectName string, now time.Time) nextForeman {
	// A lock that cannot be read says nothing either way: the process list is still looked at.
	if jr, err := journal.New(""); err == nil && projectName != "" {
		if info, running, err := foreman.RunningForeman(jr, projectName); err == nil && running {
			f := nextForeman{Running: true, PID: info.PID}
			if !info.Since.IsZero() {
				f.Since = info.Since.UTC().Format(time.RFC3339)
				f.AgeSecs = nonNegSecs(now.Sub(info.Since))
			}
			return f
		}
	}
	if _, err := os.Stat("/proc/self"); err == nil {
		return detectForemanProc("/proc", projectRoot, projectName, os.Getpid(), now)
	}
	return detectForemanPS(projectRoot, projectName, os.Getpid())
}

// detectForemanProc scans a Linux-style /proc directory for a running foreman.lua process
// watching projectRoot (or a checkout with the same adapter project.name).
func detectForemanProc(procDir, projectRoot, projectName string, selfPID int, now time.Time) nextForeman {
	ents, err := os.ReadDir(procDir)
	if err != nil {
		return nextForeman{}
	}
	wantRoot := canonicalDir(projectRoot)
	var pids []int
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		if pid, err := strconv.Atoi(e.Name()); err == nil && pid > 0 && pid != selfPID {
			pids = append(pids, pid)
		}
	}
	sort.Ints(pids)

	var nameFallback *nextForeman
	for _, pid := range pids {
		pdir := filepath.Join(procDir, strconv.Itoa(pid))
		raw, err := os.ReadFile(filepath.Join(pdir, "cmdline"))
		if err != nil || len(raw) == 0 {
			continue
		}
		argv := splitCmdline(raw)
		if !isForemanArgv(argv) {
			continue
		}
		cwd, _ := os.Readlink(filepath.Join(pdir, "cwd"))
		procProj := foremanProjectDir(argv, cwd)
		matched := false
		if wantRoot != "" && procProj != "" && procProj == wantRoot {
			matched = true
		}
		info := nextForeman{Running: true, PID: pid}
		if st, err := os.Stat(pdir); err == nil {
			since := st.ModTime().UTC()
			info.Since = since.Format(time.RFC3339)
			info.AgeSecs = nonNegSecs(now.Sub(since))
		}
		if matched {
			return info
		}
		// A foreman started on the main checkout also watches a lane worktree of the same
		// project: check if procProj holds an adapter naming the same project.
		if nameFallback == nil && projectName != "" && procProj != "" {
			if a, _, err := adapter.Load(procProj); err == nil && a.Project.Name == projectName {
				copyInfo := info
				nameFallback = &copyInfo
			}
		}
	}
	if nameFallback != nil {
		return *nameFallback
	}
	return nextForeman{}
}

func detectForemanPS(projectRoot, projectName string, selfPID int) nextForeman {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-eo", "pid=,args=").Output()
	if err != nil {
		return nextForeman{}
	}
	wantRoot := canonicalDir(projectRoot)
	var nameFallback *nextForeman
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 || pid == selfPID {
			continue
		}
		argv := fields[1:]
		if !isForemanArgv(argv) {
			continue
		}
		procProj := foremanProjectDir(argv, "")
		if wantRoot != "" && procProj == wantRoot {
			return nextForeman{Running: true, PID: pid}
		}
		if nameFallback == nil && projectName != "" && procProj != "" {
			if a, _, err := adapter.Load(procProj); err == nil && a.Project.Name == projectName {
				nameFallback = &nextForeman{Running: true, PID: pid}
			}
		}
	}
	if nameFallback != nil {
		return *nameFallback
	}
	return nextForeman{}
}

func splitCmdline(raw []byte) []string {
	parts := strings.Split(string(raw), "\x00")
	for len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

var nonForemanPrograms = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "fish": true,
	"grep": true, "rg": true, "ag": true, "cat": true, "less": true,
	"head": true, "tail": true, "vim": true, "nvim": true, "vi": true,
	"nano": true, "git": true, "ps": true, "pkill": true, "pgrep": true,
}

func isForemanArgv(argv []string) bool {
	if len(argv) < 2 {
		return false
	}
	if nonForemanPrograms[filepath.Base(argv[0])] {
		return false
	}
	for _, a := range argv[1:] {
		if a == "foreman.lua" || (strings.HasSuffix(a, "/foreman.lua") && !strings.ContainsAny(a, " \t\n")) {
			return true
		}
	}
	return false
}

func foremanProjectDir(argv []string, cwd string) string {
	for _, a := range argv[1:] {
		if val, ok := strings.CutPrefix(a, "project="); ok && val != "" {
			if !filepath.IsAbs(val) && cwd != "" {
				val = filepath.Join(cwd, val)
			}
			return canonicalDir(val)
		}
	}
	if cwd != "" {
		return canonicalDir(cwd)
	}
	return ""
}

func canonicalDir(p string) string {
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	return filepath.Clean(p)
}
