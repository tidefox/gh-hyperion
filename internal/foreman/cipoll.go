package foreman

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tidefox/gh-hyperion/internal/watch"
)

// CIPoll looks at the lanes' open pull requests between the foreman's ticks: often just after
// a push, ever less as the run goes on, and never when the tick is as often. A reading goes
// where the UI reads it (SavePRSeen). It decides nothing (ADR 0006): on a verdict the tick may
// act on it names the item, and the loop looks at that lane with the plan every tick makes.
//
// One request reads every pull request of a repository. It runs beside the loop, so a request
// that hangs or fails holds up no tick.

const (
	// CIPollBeat is how often CIPoll asks itself, from local files alone, whether a request is due.
	CIPollBeat = 2 * time.Second

	ciPollTimeout = 10 * time.Second // of one request
	ciPollGap     = 10 * time.Second // the least time between two requests for one repository

	// The cap, in GitHub's points: a bucket that fills at the hourly rate, so that no hour's
	// polls cost more than the two together, however many lanes and repositories there are.
	ciPollPerHour = 480
	ciPollBurst   = 30

	fullReadCost = 2 // points of a watch.Fetch, which a new failure costs once
)

// step of a pace: every is the time between two readings while the phase is younger than until.
type paceStep struct{ until, every time.Duration }

var (
	// Checks that run or have yet to start, from the push, and again from when they start.
	runningPace = []paceStep{{4 * time.Minute, 10 * time.Second}, {10 * time.Minute, 20 * time.Second}, {20 * time.Minute, 30 * time.Second}}
	// Green, from when it was first seen so: it waits for a review or for GitHub to merge it.
	greenPace = []paceStep{{30 * time.Minute, 30 * time.Second}}
)

const slowestPace = time.Minute

func paceAt(steps []paceStep, age time.Duration) time.Duration {
	for _, s := range steps {
		if age < s.until {
			return s.every
		}
	}
	return slowestPace
}

// CITarget is a pull request to look at.
type CITarget struct {
	Item, Repo string // Repo is owner/name
	PR         int
	Head       string    // the commit hyp pushed last
	Pushed     time.Time // and when
}

// CIReading is what one request answered.
type CIReading struct {
	PRs  map[int]watch.Snapshot // by number; one whose checks did not fit is absent
	Cost int                    // in points, 0 if not told
	Rate CIRate
}

// CIRate is GitHub's hourly limit as its last answer gave it; the zero value if it did not.
type CIRate struct {
	Limit, Remaining int
	Reset            time.Time
}

// CIRateError is GitHub refusing a request for its rate. Until is when it may be asked again,
// zero if GitHub did not say.
type CIRateError struct {
	Until time.Time
	Err   error
}

func (e *CIRateError) Error() string { return e.Err.Error() }
func (e *CIRateError) Unwrap() error { return e.Err }

// CIPoll is the poll of one foreman. Every func must be set; Run calls them from one goroutine
// that is not the loop's.
type CIPoll struct {
	Interval time.Duration // the tick's: a pull request due no sooner than that is the tick's alone

	Now     func() time.Time
	Sleep   func(context.Context, time.Duration) error // returns an error when ctx ends
	Targets func() ([]CITarget, error)                 // from local files; none while halted
	Last    func(item string) (SnapshotPR, bool)       // the newest reading, a tick's or a poll's
	Save    func(SnapshotPR) error
	Read    func(ctx context.Context, repo string, prs []int) (CIReading, error)
	// Full is one pull request with what its failed jobs say, for a failure not seen before.
	Full func(ctx context.Context, repo string, pr int) (watch.Snapshot, CIRate, error)
	Log  func(string)

	mu      sync.Mutex
	changed map[string]bool // items for the loop

	phases map[string]ciPhase
	repos  map[string]*ciRepo
	asked  map[string]string // by item: the verdict the loop was last told of
	failed bool              // Targets failed at the last look
	unkept bool              // Save failed at the last reading

	tokens   float64 // left in the bucket
	filled   time.Time
	holdTill time.Time // no request before it: GitHub's limit
	refusals int       // in a row, for its rate
	slow     int       // paces are multiplied by it, until the budget is renewed at slowTill
	slowTill time.Time
	saidSlow int // the slowest logged since the last renewal
}

type ciPhase struct {
	head, name string
	since      time.Time
}

type ciRepo struct {
	asked time.Time // when the last request was sent
	fails int       // in a row
	after time.Time // no request before it: it failed
}

// Changed returns the items whose verdict changed since it was last called.
func (p *CIPoll) Changed() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	items := make([]string, 0, len(p.changed))
	for item := range p.changed {
		items = append(items, item)
	}
	sort.Strings(items)
	p.changed = nil
	return items
}

// Run polls until ctx ends. A panic ends the polls, never the foreman.
func (p *CIPoll) Run(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			p.Log(fmt.Sprintf("CI polls stopped, the ticks go on: %v", r))
		}
	}()
	for p.Sleep(ctx, CIPollBeat) == nil && ctx.Err() == nil {
		p.step(ctx)
	}
}

// step sends the requests that are due, one after another.
func (p *CIPoll) step(ctx context.Context) {
	if p.repos == nil {
		p.phases, p.repos, p.asked = map[string]ciPhase{}, map[string]*ciRepo{}, map[string]string{}
		p.tokens, p.filled, p.slow, p.saidSlow = ciPollBurst, p.Now(), 1, 1
	}
	now := p.Now()
	if p.saidSlow > 1 && !now.Before(p.slowTill) {
		p.slow, p.saidSlow = 1, 1
		p.Log("GitHub's hourly limit is renewed: CI polls are back to their usual pace")
	}
	if now.Before(p.holdTill) {
		return
	}
	targets, err := p.Targets()
	if err != nil {
		if !p.failed {
			p.Log("CI polls: cannot read the lanes, leaving them to the ticks: " + oneLine(err.Error()))
		}
		p.failed = true
		return
	}
	p.failed = false
	byRepo, due := map[string][]CITarget{}, []string{}
	kept := map[string]ciPhase{}
	for _, t := range targets {
		last, seen := p.Last(t.Item)
		seen = seen && last.PR == t.PR
		if seen && !last.open() {
			continue // it ended: the tick closes the lane
		}
		at, ok := p.due(t, last, seen, now)
		kept[t.Item] = p.phases[t.Item]
		if r := p.repo(t.Repo); ok && !now.Before(at) && !now.Before(r.after) &&
			!now.Before(r.asked.Add(ciPollGap)) && !slices.Contains(due, t.Repo) {
			due = append(due, t.Repo)
		}
		byRepo[t.Repo] = append(byRepo[t.Repo], t)
	}
	p.phases = kept
	// The one asked longest ago comes first, so that the cap starves no repository.
	sort.SliceStable(due, func(i, j int) bool { return p.repo(due[i]).asked.Before(p.repo(due[j]).asked) })
	for _, repo := range due {
		if ctx.Err() != nil || p.Now().Before(p.holdTill) || !p.spend(1) {
			return
		}
		p.poll(ctx, repo, byRepo[repo])
	}
}

func (p *CIPoll) repo(name string) *ciRepo {
	if p.repos[name] == nil {
		p.repos[name] = &ciRepo{}
	}
	return p.repos[name]
}

// due is when t is to be looked at next, and false when that is the tick's to do.
func (p *CIPoll) due(t CITarget, last SnapshotPR, seen bool, now time.Time) (time.Time, bool) {
	head, name := t.Head, "waiting"
	// Just after a push GitHub may still answer with the commit before it.
	if pushed := now.Sub(t.Pushed) < runningPace[0].until; seen && (t.Head == "" || last.Head == t.Head || !pushed) {
		head = last.Head
		switch {
		case last.Verdict == watch.Green:
			name = "green"
		case last.Verdict != watch.Pending:
			name = "tick" // red, or past a deadline: its lane's turn, or a person's
		case len(last.Checks.NotStarted) < last.Checks.Counted:
			name = "running"
		}
	}
	ph, known := p.phases[t.Item]
	if !known || ph.head != head || ph.name != name {
		since := now
		// Its checks are as old as the push, also for a foreman that has just started.
		if (name == "waiting" || name == "running" && !known) && t.Head == head && !t.Pushed.IsZero() {
			since = t.Pushed
		}
		ph = ciPhase{head: head, name: name, since: since}
		p.phases[t.Item] = ph
	}
	pace := runningPace
	switch name {
	case "tick":
		return time.Time{}, false
	case "green":
		pace = greenPace
	}
	every := paceAt(pace, now.Sub(ph.since)) * time.Duration(p.slow)
	if every >= p.Interval {
		return time.Time{}, false
	}
	if !seen {
		return now, true
	}
	return last.Seen.Add(every), true
}

// spend takes points from the bucket, and says false when it holds too few.
func (p *CIPoll) spend(points float64) bool {
	now := p.Now()
	if d := now.Sub(p.filled); d > 0 {
		p.tokens = math.Min(ciPollBurst, p.tokens+d.Hours()*ciPollPerHour)
	}
	p.filled = now
	if p.tokens < points {
		return false
	}
	p.tokens -= points
	return true
}

func (p *CIPoll) poll(ctx context.Context, repo string, targets []CITarget) {
	r, now := p.repo(repo), p.Now()
	r.asked = now
	prs := make([]int, len(targets))
	for i, t := range targets {
		prs[i] = t.PR
	}
	rctx, cancel := context.WithTimeout(ctx, ciPollTimeout)
	got, err := p.Read(rctx, repo, prs)
	cancel()
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		p.backOff(repo, err)
		return
	}
	if r.fails > 0 || p.refusals > 0 {
		p.Log("CI polls of " + repo + " work again")
	}
	r.fails, p.refusals = 0, 0
	p.tokens -= float64(max(got.Cost-1, 0))
	p.rate(got.Rate)
	for _, t := range targets {
		if s, ok := got.PRs[t.PR]; ok && ctx.Err() == nil {
			p.take(ctx, t, s, now)
		}
	}
}

// take keeps a reading, made at now, and tells the loop of a verdict that is new.
func (p *CIPoll) take(ctx context.Context, t CITarget, s watch.Snapshot, now time.Time) {
	// A tick may have looked while the request ran, so what was last seen is read only here.
	last, seen := p.Last(t.Item)
	seen = seen && last.PR == t.PR && last.Head == s.Head
	if seen && s.State == "open" && s.Mergeable == "unknown" && inConflict(last) {
		return // GitHub is working it out again, which does not end the conflict
	}
	// Whether a deadline has passed is the tick's to say, so here none has and none can.
	evaluate := func(s watch.Snapshot) watch.Verdict {
		return watch.Evaluate(s, watch.Limits{CI: time.Hour, CIStart: time.Hour}, watch.Since{Time: now, Source: "poll"}, now)
	}
	v := evaluate(s)
	pr, save := SnapshotPRFrom(t.Item, v, now), true
	switch {
	case v.Verdict == watch.Pending && seen && (last.Verdict == watch.NoStart || last.Verdict == watch.Deadline):
		pr.Verdict, pr.Reason = last.Verdict, last.Reason
	case v.Verdict == watch.Red && !inConflict(pr):
		if seen && last.Verdict == watch.Red && slices.Equal(last.Checks.Failing, pr.Checks.Failing) {
			pr.Reason = last.Reason
			break
		}
		// The light reading cannot tell a job that failed from one GitHub never started.
		if save = p.spend(fullReadCost); save {
			rctx, cancel := context.WithTimeout(ctx, ciPollTimeout)
			full, rate, err := p.Full(rctx, t.Repo, t.PR)
			cancel()
			if ctx.Err() != nil {
				return
			}
			if save = err == nil; save {
				p.rate(rate)
				pr = SnapshotPRFrom(t.Item, evaluate(full), now)
			} else if refused := (*CIRateError)(nil); errors.As(err, &refused) {
				p.backOff(t.Repo, err)
			}
		}
	}
	if save {
		err := p.Save(pr)
		if err != nil && !p.unkept {
			p.Log("CI polls: cannot keep a reading: " + oneLine(err.Error()))
		}
		p.unkept = err != nil
	}
	switch pr.Verdict {
	case watch.Red, watch.Green, watch.Merged, watch.Closed:
	default:
		delete(p.asked, t.Item)
		return
	}
	said := fmt.Sprint(pr.Head, pr.Verdict, inConflict(pr))
	if p.asked[t.Item] == said || last.PR == t.PR && fmt.Sprint(last.Head, last.Verdict, inConflict(last)) == said {
		return
	}
	p.asked[t.Item] = said
	p.Log(fmt.Sprintf("%s #%d is %s: %s; looking at its lane now", t.Item, t.PR, pr.Verdict, oneLine(pr.Reason)))
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.changed == nil {
		p.changed = map[string]bool{}
	}
	p.changed[t.Item] = true
}

// inConflict says whether p is red for a conflict, which is told before its checks are read.
func inConflict(p SnapshotPR) bool {
	return p.Verdict == watch.Red && len(p.Checks.Failing) == 0
}

// rate slows the polls as the hour's budget, which the ticks, claims and pushes share, runs
// down, and stops them until it is renewed once a fifth is left.
func (p *CIPoll) rate(r CIRate) {
	if r.Limit <= 0 {
		return
	}
	now := p.Now()
	left, slow := float64(r.Remaining)/float64(r.Limit), 1
	switch {
	case left < 0.20:
		slow = 4
	case left < 0.35:
		slow = 3
	case left < 0.50:
		slow = 2
	}
	p.slow, p.slowTill = slow, r.Reset
	if !r.Reset.After(now) {
		p.slowTill = now.Add(time.Minute)
	}
	line := fmt.Sprintf("%d of GitHub's %d points left this hour: CI polls ", r.Remaining, r.Limit)
	if slow == 4 {
		p.holdTill = p.slowTill
		line += "stop until " + p.holdTill.UTC().Format("15:04:05Z") + ", the ticks go on"
	} else {
		line += fmt.Sprintf("are %d times slower", slow)
	}
	if slow > p.saidSlow { // a count that wavers is not news
		p.saidSlow = slow
		p.Log(line)
	}
}

// backOff holds the polls after a failure: all of them for as long as GitHub says when it
// refused one for its rate, at least a minute, else the repository's alone. The wait doubles
// with each failure in a row, and only the first is logged.
func (p *CIPoll) backOff(repo string, err error) {
	now, r := p.Now(), p.repo(repo)
	double := func(first, most time.Duration, n int) time.Duration {
		return min(first<<min(n, 10), most)
	}
	var refused *CIRateError
	if errors.As(err, &refused) {
		p.holdTill = now.Add(double(time.Minute, time.Hour, p.refusals))
		if refused.Until.After(now) {
			p.holdTill = refused.Until
		}
		if p.refusals++; p.refusals == 1 {
			p.Log("GitHub refused a CI poll for its rate: none until " + p.holdTill.UTC().Format("15:04:05Z") + ", the ticks go on: " + oneLine(err.Error()))
		}
		return
	}
	r.after = now.Add(double(30*time.Second, 10*time.Minute, r.fails))
	if r.fails++; r.fails == 1 {
		p.Log("CI poll of " + repo + " failed, trying less often: " + oneLine(err.Error()))
	}
}

// oneLine is s, which may be GitHub's, as one short line for the log.
func oneLine(s string) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > 200 {
		return string(r[:200]) + "..."
	}
	return string(r)
}
