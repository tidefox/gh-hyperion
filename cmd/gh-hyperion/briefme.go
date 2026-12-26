package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/opbrief"
)

const briefMeUsage = `  gh-hyperion brief --me [-C dir] [--json | --markdown] [--peek] [--max-lanes n]
      Briefs the operator on the project: what needs them (claims waiting because the
      agent-context files are not trusted or the default branch's CI is red, pull requests to
      review or merge,
      items in Needs you, human gates, closed quota gates, proposed ADRs referenced by open
      items, split parents whose parts are all Done, and Inbox items missing Ready contract
      fields), the lanes in flight with their pull request and CI state, host quota pace and
      lane headroom, what happened since the last brief (from the journals, plus new Inbox
      items), Ready in claim order with its blocks, the top of Inbox, and the next one to
      three acts.
      The slot count is the lane width hyp status shows: --max-lanes, else $HYPERION_MAX_LANES,
      else host.lanes of the host overlay, else project.max_lanes.
      It is hyp next and hyp status in one output, and changes nothing on GitHub or the board.
      The time of each brief is kept in the state directory, so a second brief shows only
      what changed since the first; --peek leaves that time alone. A brief taken from inside
      a lane's worktree never moves it. Text for a terminal (never coloured), --json for a
      skill, --markdown for a report to read on a phone or post. Exit 0 on success, 1 on an
      error, 2 on bad usage.`

// Caps that keep the brief readable in under a minute.
const (
	briefNextLimit     = 3
	briefInboxLimit    = 5
	briefNewInboxLimit = 8
	briefEventLimit    = 20
	briefFollowUpLimit = 5
)

type briefAttention struct {
	Kind    string   `json:"kind"` // agent-context, default-branch,pull-request, needs-you, stale-lock, gate, quota, proposed-adr, split-parent or inbox-incomplete
	Item    string   `json:"item,omitempty"`
	Ref     string   `json:"ref,omitempty"`
	Title   string   `json:"title"`
	Why     string   `json:"why"`
	Missing []string `json:"missing,omitempty"`
	PR      int      `json:"pr,omitempty"`
	URL     string   `json:"url,omitempty"`
	Command string   `json:"command,omitempty"`
}

type briefEvent struct {
	Time   string `json:"time"`
	Item   string `json:"item"`
	Ref    string `json:"ref,omitempty"`
	Title  string `json:"title,omitempty"`
	Kind   string `json:"kind"`
	PR     int    `json:"pr,omitempty"`
	Detail string `json:"detail,omitempty"`
}

type briefInbox struct {
	Item     string `json:"item"`
	Ref      string `json:"ref,omitempty"`
	Priority string `json:"priority,omitempty"`
	Title    string `json:"title"`
	Created  string `json:"created,omitempty"`
}

type briefSince struct {
	// First is true when no earlier brief is on record: there is nothing to compare with,
	// so nothing is listed.
	First         bool         `json:"first"`
	Since         string       `json:"since,omitempty"`
	Events        []briefEvent `json:"events"`
	EventsTotal   int          `json:"events_total"`
	NewInbox      []briefInbox `json:"new_inbox"`
	NewInboxTotal int          `json:"new_inbox_total"`
}

type operatorBrief struct {
	Project     string               `json:"project"`
	Repo        string               `json:"repo,omitempty"`
	GeneratedAt string               `json:"generated_at"`
	Foreman     nextForeman          `json:"foreman"`
	Board       nextBoard            `json:"board"`
	Quota       opbrief.QuotaSummary `json:"quota"`
	Attention   []briefAttention     `json:"needs_you"`
	Lanes       []nextLane           `json:"lanes"`
	Since       briefSince           `json:"since_last_brief"`
	Ready       []nextReady          `json:"ready"`
	ReadyTotal  int                  `json:"ready_total"`
	Inbox       []briefInbox         `json:"inbox"`
	InboxTotal  int                  `json:"inbox_total"`
	// FollowUps are what finished lanes suggest, newest first; the operator adds or drops each.
	FollowUps      []opbrief.FollowUp `json:"follow_ups"`
	FollowUpsTotal int                `json:"follow_ups_total"`
	Next           []nextAction       `json:"next"`
	Errors         []string           `json:"errors,omitempty"`
	Warnings       []string           `json:"warnings,omitempty"`
	// Saved says whether this brief moved the "since" mark for the next one.
	Saved bool `json:"saved"`
}

// wantsMe reports whether args name --me; hyp brief <item> is another command (the lane's
// brief) and goes on unchanged.
func wantsMe(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "-me" || a == "--me" || a == "-me=true" || a == "--me=true" {
			return true
		}
	}
	return false
}

func briefMeCmd(args []string, stdout, stderr io.Writer) int {
	var dir string
	var me, asJSON, asMD, peek, maxLanesSet bool
	var maxLanes int
	fs := flag.NewFlagSet("brief", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.BoolVar(&me, "me", false, "brief the operator on the project")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	fs.BoolVar(&asMD, "markdown", false, "print markdown")
	fs.BoolVar(&peek, "peek", false, "do not move the time the next brief counts from")
	fs.IntVar(&maxLanes, "max-lanes", 0, "effective lane width to show (1 to project.max_lanes; default $HYPERION_MAX_LANES, then host.lanes, then project.max_lanes)")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 0 || !me || (asJSON && asMD) {
		fmt.Fprintln(stderr, "usage:\n"+briefMeUsage)
		return 2
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "max-lanes" {
			maxLanesSet = true
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), foremanWait)
	defer cancel()
	b, st, err := doBriefMe(ctx, dir, maxLanes, maxLanesSet, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "brief:", err)
		return 1
	}
	// Render first, save last: a brief that was not delivered must not count as read.
	var out bytes.Buffer
	b.Saved = !peek && !st.inLane
	switch {
	case asJSON:
		if rc := printJSON(&out, stderr, "brief", b); rc != 0 {
			return rc
		}
	case asMD:
		renderBrief(&out, b, true)
	default:
		renderBrief(&out, b, false)
	}
	if _, err := io.Copy(stdout, &out); err != nil {
		fmt.Fprintln(stderr, "brief:", err)
		return 1
	}
	if b.Saved {
		if err := opbrief.WriteState(st.env.jr, st.env.a.Project.Name, opbrief.State{Time: st.started}); err != nil {
			fmt.Fprintln(stderr, "brief: the brief was printed, but its time was not kept:", err)
			return 1
		}
	}
	return 0
}

type briefRun struct {
	env     *laneEnv
	started time.Time
	inLane  bool
}

// doBriefMe gathers the brief. It reads the board once and hands it to the same code that
// hyp next runs, so the two cannot disagree about what is in flight. The slot count is the
// lane width hyp status shows: flag, environment, host overlay, then the adapter.
func doBriefMe(ctx context.Context, dir string, maxLanes int, maxLanesSet bool, stderr io.Writer) (operatorBrief, briefRun, error) {
	e, err := openLaneEnv(ctx, dir)
	if err != nil {
		return operatorBrief{}, briefRun{}, err
	}
	width, err := lane.ResolveHostMaxLanes(maxLanes, maxLanesSet, os.Getenv(lane.MaxLanesEnv), e.a.Host.Lanes, e.a.Project.MaxLanes)
	if err != nil {
		return operatorBrief{}, briefRun{}, err
	}
	// hyp next reads the width from Project.MaxLanes, so hand it a copy that carries the
	// effective one; the ceiling stays in the adapter the caller loaded.
	eff := *e.a
	eff.Project.MaxLanes = width.Value
	e.a = &eff
	run := briefRun{env: e, started: e.now}
	if _, err := lane.FindState(e.jr, dir); err == nil {
		run.inLane = true
	} else if !errors.Is(err, lane.ErrNoLane) {
		return operatorBrief{}, run, err
	}
	items, err := e.t.List(ctx, "")
	if err != nil {
		return operatorBrief{}, run, err
	}
	rep, err := doNextOn(ctx, e, items, stderr)
	if err != nil {
		return operatorBrief{}, run, err
	}
	quotas, err := statusQuotas(e.jr, e.a.Project.Name, items, e.now)
	if err != nil {
		return operatorBrief{}, run, err
	}
	quotaSummary := opbrief.SummarizeQuotas(quotas)
	designAtt, err := opbrief.DesignAttention(e.root, items)
	if err != nil {
		return operatorBrief{}, run, err
	}
	red, redErr := readBaseRed(ctx, e.root, e.now, stderr)
	last, haveLast, err := opbrief.ReadState(e.jr, e.a.Project.Name)
	if err != nil {
		return operatorBrief{}, run, err
	}

	b := operatorBrief{
		Project:     rep.Project,
		Repo:        rep.Repo,
		GeneratedAt: rep.GeneratedAt,
		Foreman:     rep.Foreman,
		Board:       rep.Board,
		Quota:       quotaSummary,
		Lanes:       rep.Lanes,
		Ready:       rep.Ready,
		ReadyTotal:  rep.ReadyTotal,
		Errors:      rep.Errors,
		Warnings:    rep.Warnings,
		Attention:   attention(rep, items, e.a.Gates.Human, quotaSummary, designAtt),
		Next:        rep.Next,
	}
	if redErr != nil {
		b.Errors = append(b.Errors, "default branch checks: "+oneLine(redErr.Error(), 200))
	}
	if red != nil {
		// First: every claim of the foreman's waits on it.
		b.Attention = append([]briefAttention{{Kind: "default-branch", Title: "claims wait for the default branch", Why: red.String()}}, b.Attention...)
	}
	refusal, err := foreman.ReadContextRefusal(e.jr, e.a.Project.Name)
	if err != nil {
		b.Errors = append(b.Errors, "agent-context refusal: "+oneLine(err.Error(), 200))
	}
	if refusal != nil {
		why := fmt.Sprintf("%s; checked %s ago", refusal, foreman.Age(e.now, refusal.CheckedAt))
		b.Attention = append([]briefAttention{{Kind: "agent-context", Title: "claims wait for the agent-context files", Why: why}}, b.Attention...)
	}
	if len(b.Next) > briefNextLimit {
		b.Next = b.Next[:briefNextLimit]
	}
	b.Inbox, b.InboxTotal = inboxTop(items, time.Time{}, briefInboxLimit)

	if b.FollowUps, err = opbrief.FollowUps(e.jr, e.a.Project.Name); err != nil {
		return operatorBrief{}, run, err
	}
	b.FollowUpsTotal = len(b.FollowUps)
	b.FollowUps = b.FollowUps[:min(len(b.FollowUps), briefFollowUpLimit)]

	b.Since = briefSince{First: !haveLast, Events: []briefEvent{}, NewInbox: []briefInbox{}}
	if haveLast {
		b.Since.Since = last.Time.UTC().Format(time.RFC3339)
		evs, err := opbrief.Events(e.jr, e.a.Project.Name, last.Time, run.started)
		if err != nil {
			return operatorBrief{}, run, err
		}
		byID := map[string]board.Item{}
		for _, it := range items {
			byID[it.ID] = it
		}
		b.Since.EventsTotal = len(evs)
		if len(evs) > briefEventLimit {
			evs = evs[len(evs)-briefEventLimit:] // the latest ones
		}
		for _, ev := range evs {
			be := briefEvent{
				Time: ev.Time.UTC().Format(time.RFC3339), Item: ev.Item, Kind: ev.Kind, PR: ev.PR,
				Detail: oneLine(ev.Detail, 160),
			}
			if it, ok := byID[ev.Item]; ok {
				be.Ref, be.Title = it.Ref(), oneLine(it.Title, 160)
			}
			b.Since.Events = append(b.Since.Events, be)
		}
		b.Since.NewInbox, b.Since.NewInboxTotal = inboxTop(items, last.Time, briefNewInboxLimit)
	}
	return b, run, nil
}

// attention is section one: what waits on the operator, most urgent first. Pull requests
// come from hyp next's classes, so "awaiting review" means CI is green and nobody has
// reviewed it; gates are Ready items a human gate holds back until the operator names them;
// closed quota gates explain why claims are waiting without filing an item alert; design
// attention flags proposed ADRs referenced by open items, split parents whose parts are all
// Done, and Inbox items missing Ready contract fields.
func attention(rep nextReport, items []board.Item, gates []string, quota opbrief.QuotaSummary, design []opbrief.Attention) []briefAttention {
	out := []briefAttention{}
	for _, state := range []string{"ready-to-merge", "awaiting-review"} {
		for _, pr := range rep.PullRequests {
			if pr.State != state {
				continue
			}
			why := "CI is green and it has no review"
			if state == "ready-to-merge" {
				why = "CI is green and it is approved: yours to merge"
			}
			out = append(out, briefAttention{
				Kind: "pull-request", Item: pr.Item, Ref: pr.Ref, Title: fmt.Sprintf("#%d %s", pr.Number, pr.Title),
				Why: why, PR: pr.Number, URL: pr.URL,
			})
		}
	}
	for _, ny := range rep.NeedsYou {
		why := ny.Reason
		if ny.Kind != "" {
			why = "[" + ny.Kind + "] " + ny.Reason
		}
		out = append(out, briefAttention{
			Kind: "needs-you", Item: ny.Item, Ref: ny.Ref, Title: ny.Title, Why: why, PR: ny.PR,
		})
	}
	for _, sl := range rep.StaleLocks {
		out = append(out, briefAttention{
			Kind: "stale-lock", Item: sl.Item, Ref: sl.Ref, Title: sl.Title,
			Why:     fmt.Sprintf("claim lock on GitHub from host %s, %s old, and the board shows no lane; a claim of the item breaks it", sl.Host, ageSecs(sl.AgeSeconds)),
			Command: sl.Command,
		})
	}
	for _, it := range items {
		if it.Status != board.Ready {
			continue
		}
		if g := lane.Gated(it, gates); g != "" {
			out = append(out, briefAttention{
				Kind: "gate", Item: it.ID, Ref: it.Ref(), Title: oneLine(it.Title, 160),
				Why:     "Ready, held by the human gate " + g + "; naming it approves it",
				Command: "/hyp-advance " + it.ID,
			})
		}
	}
	for _, p := range quota.Pools {
		if p.Allowed {
			continue
		}
		out = append(out, briefAttention{
			Kind:  "quota",
			Title: p.Pool + " quota gate closed",
			Why:   p.Closed,
		})
	}
	for _, d := range design {
		out = append(out, briefAttention{
			Kind:    d.Kind,
			Item:    d.Item,
			Ref:     d.Ref,
			Title:   d.Title,
			Why:     d.Why,
			Missing: d.Missing,
			Command: d.Command,
		})
	}
	return out
}

// inboxTop returns the Inbox items created after since (all of them when it is zero), by
// priority and then by age, at most limit of them, and how many there were.
func inboxTop(items []board.Item, since time.Time, limit int) ([]briefInbox, int) {
	var c []board.Item
	for _, it := range items {
		if it.Status != board.Inbox {
			continue
		}
		if !since.IsZero() {
			t, err := time.Parse(time.RFC3339, it.Created)
			if err != nil || !t.After(since) {
				continue
			}
		}
		c = append(c, it)
	}
	sort.SliceStable(c, func(i, j int) bool {
		if ri, rj := lane.PriorityRank(c[i].Priority), lane.PriorityRank(c[j].Priority); ri != rj {
			return ri < rj
		}
		return c[i].Created < c[j].Created
	})
	total := len(c)
	if len(c) > limit {
		c = c[:limit]
	}
	out := make([]briefInbox, 0, len(c))
	for _, it := range c {
		out = append(out, briefInbox{Item: it.ID, Ref: it.Ref(), Priority: it.Priority, Title: oneLine(it.Title, 160), Created: it.Created})
	}
	return out, total
}

// renderBrief writes the brief as plain text, or as markdown for a phone or a post. Neither
// uses colour: the output is the same on a terminal and in a pipe.
func renderBrief(w io.Writer, b operatorBrief, md bool) {
	h := func(s string) {
		if md {
			fmt.Fprintf(w, "\n## %s\n\n", s)
		} else {
			fmt.Fprintf(w, "\n%s\n", s)
		}
	}
	bullet := func(s string) {
		if md {
			fmt.Fprintf(w, "- %s\n", s)
		} else {
			fmt.Fprintf(w, "  - %s\n", s)
		}
	}
	code := func(s string) string {
		if md {
			return "`" + s + "`"
		}
		return s
	}
	title := b.Project
	if b.Repo != "" {
		title += " (" + b.Repo + ")"
	}
	if md {
		fmt.Fprintf(w, "# Brief: %s\n\n%s\n", title, briefStatusLine(b))
	} else {
		fmt.Fprintf(w, "Brief: %s\n%s\n", title, briefStatusLine(b))
	}

	h("Needs you")
	if len(b.Attention) == 0 {
		fmt.Fprintln(w, "Nothing waits on you.")
	}
	for _, a := range b.Attention {
		line := fmt.Sprintf("%s: %s (%s)", a.Kind, a.Title, a.Why)
		if label := labelOf(a.Ref, a.Item); label != "" && a.Kind != "pull-request" {
			line = fmt.Sprintf("%s: %s %s (%s)", a.Kind, label, a.Title, a.Why)
		}
		if a.URL != "" {
			line += " " + a.URL
		}
		if a.Command != "" {
			line += " " + code(a.Command)
		}
		bullet(line)
	}

	h("In flight")
	if len(b.Lanes) == 0 {
		fmt.Fprintf(w, "No lanes (0/%d slots).\n", b.Board.MaxLanes)
	}
	for _, l := range b.Lanes {
		activity := l.Activity
		if l.Activity == foreman.StateStale && l.LastSeen != "" {
			activity = fmt.Sprintf("%s (%s)", l.Activity, ageSecs(l.LastAgeSecs))
		}
		parts := []string{"lane " + l.Lane, labelOf(l.Ref, l.Item), l.Status, activity}
		if l.PR > 0 {
			pr := fmt.Sprintf("PR #%d", l.PR)
			if l.Verdict != "" {
				pr += ", CI " + l.Verdict
			}
			parts = append(parts, pr)
		}
		if l.UnpushedCommits > 0 {
			parts = append(parts, fmt.Sprintf("%d unpushed", l.UnpushedCommits))
		}
		if l.StrayFiles > 0 {
			parts = append(parts, fmt.Sprintf("%d outside predicted paths", l.StrayFiles))
		}
		if l.AutoMergeError != "" {
			parts = append(parts, "automerge failed: "+oneLine(l.AutoMergeError, 160))
		}
		if l.Error != "" {
			parts = append(parts, "err: "+l.Error)
		}
		parts = append(parts, l.Title)
		bullet(strings.Join(parts, "  "))
	}
	for _, e := range b.Errors {
		bullet("unavailable: " + e)
	}
	for _, warn := range b.Warnings {
		bullet("warning: " + warn)
	}

	h("Quota")
	if b.Quota.Unpaced || len(b.Quota.Pools) == 0 {
		fmt.Fprintln(w, "unpaced")
	} else {
		for _, p := range b.Quota.Pools {
			bullet(p.Line)
		}
	}

	h("Since last brief")
	switch {
	case b.Since.First:
		fmt.Fprintln(w, "This is the first brief on record: nothing to compare with yet.")
	default:
		fmt.Fprintf(w, "Since %s.\n", b.Since.Since)
		if len(b.Since.Events) == 0 && b.Since.NewInboxTotal == 0 {
			fmt.Fprintln(w, "Nothing changed.")
		}
		if b.Since.EventsTotal > len(b.Since.Events) {
			fmt.Fprintf(w, "Latest %d of %d events:\n", len(b.Since.Events), b.Since.EventsTotal)
		}
		for _, ev := range b.Since.Events {
			parts := []string{ev.Time, ev.Kind, labelOf(ev.Ref, ev.Item)}
			if ev.PR > 0 {
				parts = append(parts, fmt.Sprintf("PR #%d", ev.PR))
			}
			if ev.Detail != "" {
				parts = append(parts, "("+ev.Detail+")")
			}
			if ev.Title != "" {
				parts = append(parts, ev.Title)
			}
			bullet(strings.Join(parts, "  "))
		}
		if b.Since.NewInboxTotal > 0 {
			fmt.Fprintf(w, "New in Inbox (%d):\n", b.Since.NewInboxTotal)
			for _, it := range b.Since.NewInbox {
				bullet(inboxLine(it))
			}
		}
	}

	h("Ready")
	if b.ReadyTotal == 0 {
		fmt.Fprintln(w, "Ready is empty.")
	} else if len(b.Ready) < b.ReadyTotal {
		fmt.Fprintf(w, "Top %d of %d, in claim order:\n", len(b.Ready), b.ReadyTotal)
	}
	for i, r := range b.Ready {
		prio := ""
		if r.Priority != "" {
			prio = " [" + r.Priority + "]"
		}
		state := "claimable"
		if !r.Claimable {
			state = "blocked: " + clipText(r.Blocked, 100)
		}
		fmt.Fprintf(w, "%d. %s%s %s (%s)\n", i+1, labelOf(r.Ref, r.Item), prio, r.Title, state)
	}

	h("Inbox")
	if b.InboxTotal == 0 {
		fmt.Fprintln(w, "Inbox is empty.")
	} else if len(b.Inbox) < b.InboxTotal {
		fmt.Fprintf(w, "Top %d of %d, by priority:\n", len(b.Inbox), b.InboxTotal)
	}
	for _, it := range b.Inbox {
		bullet(inboxLine(it))
	}

	if b.FollowUpsTotal > 0 {
		h("Follow-ups")
		fmt.Fprintf(w, "%d suggested by finished lanes. %s puts one in Inbox, %s takes it off this list:\n", b.FollowUpsTotal, code("hyp follow-ups add <id>"), code("hyp follow-ups drop <id>"))
		for _, f := range b.FollowUps {
			bullet(clipText(followUpLine(f), 240))
		}
	}

	h("Next")
	for _, a := range b.Next {
		line := a.Summary + " -- " + a.Why
		if a.Command != "" {
			line += " " + code(a.Command)
		}
		bullet(line)
	}
}

func briefStatusLine(b operatorBrief) string {
	fm := "foreman not running"
	if b.Foreman.Running {
		fm = fmt.Sprintf("foreman running (pid %d)", b.Foreman.PID)
	}
	if h := b.Foreman.Halted; h != nil {
		fm += "; " + foreman.FormatHalt(*h, time.Time{})
	}
	return fmt.Sprintf("%s; board: %d Inbox, %d Ready, %d In progress, %d In review, %d Needs you.",
		fm, b.Board.Inbox, b.Board.Ready, b.Board.InProgress, b.Board.InReview, b.Board.NeedsYou)
}

func inboxLine(it briefInbox) string {
	prio := ""
	if it.Priority != "" {
		prio = " [" + it.Priority + "]"
	}
	return fmt.Sprintf("%s%s %s", labelOf(it.Ref, it.Item), prio, it.Title)
}
