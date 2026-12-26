// Package view is the read model of the factory: one pure builder of what any viewer shows
// (a terminal UI, a status line, a web page), from the state directory alone
// (docs/adr/0027-terminal-ui.md, rule 2). It reads the board snapshot the foreman writes each
// tick, the operator brief's state file, the usage snapshots, the journals and lane files and
// the streams of headless lanes,
// and it makes no call to GitHub or to anything else on a network. It writes nothing.
//
// A View holds the facts as of the time it was built. Every GitHub fact in it (an item's
// status, a pull request's checks) is the snapshot's, and View.Snapshot says how old that is.
// The one exception is a Ready item claimed since, which the journal shows in its lane.
// A piece of state that cannot be read does not stop the build: it is named in Problems and
// its part of the View is empty, so one damaged file never blanks the whole screen.
package view

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/opbrief"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

// DefaultStaleAfter is how old a snapshot may be before a viewer draws it as stale: five
// foreman ticks at the default interval of a minute.
const DefaultStaleAfter = 5 * time.Minute

// DefaultEvents is how many recent journal events a View lists unless Options.Events says.
const DefaultEvents = 30

// The groups of items, in the order a viewer draws them.
const (
	GroupNeedsYou = "Needs you"
	GroupWorking  = "Working"
	GroupInReview = "In review"
	GroupReady    = "Ready"
	GroupInbox    = "Inbox"
)

// groupStatus maps each group to the board status whose items it holds, in display order.
var groupStatus = []struct{ Group, Status string }{
	{GroupNeedsYou, board.NeedsYou},
	{GroupWorking, board.InProgress},
	{GroupInReview, board.InReview},
	{GroupReady, board.Ready},
	{GroupInbox, board.Inbox},
}

// Lane states, as a lane is shown.
const (
	LaneWorking  = "working"
	LaneInReview = "in-review"
	LaneNeedsYou = "needs-you"
	LaneParked   = "parked"
	LaneOperator = "operator" // an operator-run lane: the operator's own session works it
)

// Options says what to build and how.
type Options struct {
	Root    string       // the state directory: journal.DefaultRoot when empty
	Project string       // the project's name: its directory under Root
	Usage   usage.Config // the host's quota pools; empty means unpaced
	Now     time.Time    // the time the View is built at; time.Now when zero

	// Verify is the project's verify command with {root} expanded, by which a lane's own run of
	// it is told from its other commands. When empty, only the Stop hook's runs are known.
	Verify string

	StaleAfter time.Duration // how old a snapshot may be before it is stale; DefaultStaleAfter when zero
	Events     int           // how many recent events to list; DefaultEvents when zero, none when negative
}

// View is everything a viewer shows.
type View struct {
	Project  string       `json:"project"`
	Built    time.Time    `json:"built"`
	Snapshot SnapshotInfo `json:"snapshot"`
	// BaseCI is the CI of the base branch, from the snapshot.
	BaseCI BaseCI `json:"base_ci"`
	// Foreman says whether the foreman runs, and whether it is held by a halt or a pause.
	Foreman Foreman `json:"foreman"`
	// LastBrief is when the operator last took a brief; zero if never. An event after it is New.
	LastBrief time.Time `json:"last_brief,omitzero"`

	// Groups holds the five groups, always, in display order (empty ones included), so a
	// viewer can draw a count for each. Done items are in Columns only.
	Groups []Group `json:"groups"`
	// Columns lists the board's columns in board order, Done included.
	Columns []Column `json:"columns"`
	// Lanes lists the items running in a lane, in board order.
	Lanes []Lane `json:"lanes"`
	// Quota is the host's quota per pool, as `hyp brief --me` sums it.
	Quota opbrief.QuotaSummary `json:"quota"`
	// Events are the recent events of the journals and of the lanes' streams, newest first.
	Events []Event `json:"events"`
	// Trends is what happened over time (trends.go).
	Trends Trends `json:"trends"`
	// VerifyTook is how long the latest full verify that a lane's stream shows from start to end
	// took; zero when none does. A viewer may measure a running one against it.
	VerifyTook time.Duration `json:"verify_took,omitempty"`
	// Problems names each piece of state that could not be read or made no sense.
	Problems []string `json:"problems,omitempty"`
}

// SnapshotInfo is the board snapshot's own state: what a viewer needs to say how current
// everything in the View that came from GitHub is.
type SnapshotInfo struct {
	Present bool          `json:"present"`
	Taken   time.Time     `json:"taken,omitzero"`
	Age     time.Duration `json:"age,omitempty"`
	Stale   bool          `json:"stale,omitempty"` // older than Options.StaleAfter, or never written
}

// BaseCI is the CI of the base branch's head commit as the foreman last read it.
type BaseCI struct {
	Branch string `json:"branch,omitempty"`
	SHA    string `json:"sha,omitempty"`
	// Verdict is one of foreman's BaseCI verdicts; unknown when the snapshot holds none.
	Verdict string        `json:"verdict"`
	Seen    time.Time     `json:"seen,omitzero"` // zero if it was never read
	Age     time.Duration `json:"age,omitempty"` // Built less Seen; zero if it was never read
}

// Foreman is the foreman's run (foreman_run.go), and whether it is held, from the pause,
// halt and agent-context files.
type Foreman struct {
	Halted *foreman.Pause `json:"halted,omitempty"`
	Paused *foreman.Pause `json:"paused,omitempty"`
	// Refused is the recorded agent-context refusal: claims wait while there is one (ADR
	// 0040). RefusedUnread is why it could not be read, which is not the same as none.
	Refused       *foreman.ContextRefusal `json:"refused,omitempty"`
	RefusedUnread string                  `json:"refused_unread,omitempty"`
	Run           ForemanRun              `json:"run,omitzero"`
}

// Group is the items in one status that a viewer groups by stage.
type Group struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Items  []Item `json:"items"`
}

// Column is one of the board's columns.
type Column struct {
	Status string `json:"status"`
	Items  []Item `json:"items"`
}

// Item is one board item as a card shows it.
type Item struct {
	ID         string `json:"id"`
	Ref        string `json:"ref,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Lane       string `json:"lane,omitempty"`
	Tier       string `json:"tier,omitempty"`
	Priority   string `json:"priority,omitempty"`
	Size       string `json:"size,omitempty"`
	AgeSeconds *int   `json:"age_seconds,omitempty"` // as of the snapshot's Taken
	// From and Waits are of an item in Needs you: the status it came from and why it waits, as
	// its journal's needs_you entry says; both empty when it has none.
	From  string `json:"from,omitempty"`
	Waits string `json:"waits,omitempty"`
	// DoneAt is when the lane of a Done item was closed; zero if no journal here says.
	DoneAt time.Time `json:"done_at,omitzero"`
	// Merged says that the lane was closed because its pull request was merged, not stopped or
	// given up.
	Merged bool `json:"merged,omitempty"`
	// PR is the item's open pull request as its lane's tick last saw it; nil if none.
	PR *foreman.SnapshotPR `json:"pr,omitempty"`
	// Contract is the snapshot's; nil if the item has none.
	Contract *foreman.SnapshotContract `json:"contract,omitempty"`
	// Proof lists the proof lines the journal has for the item's latest claim, oldest first.
	Proof []string `json:"proof,omitempty"`
	// Telemetry is what was measured of the item's latest run; nil if it was never claimed.
	Telemetry *Telemetry `json:"telemetry,omitempty"`
	// WaitsOn are the items named by the contract's depends_on that are not Done yet, each by
	// its number on the board (#41), or by its ID when it has none.
	WaitsOn []string `json:"waits_on,omitempty"`
	// Held is the snapshot's: why a claim would pass this Ready item over, for a reason other
	// than WaitsOn.
	Held string `json:"held,omitempty"`
	// Checks are what must hold for the item to be done, in the contract's order: the
	// acceptance list, or done_when when there is none.
	Checks []Check `json:"checks,omitempty"`
}

// The states of a Check.
const (
	CheckOpen = "open"
	CheckNow  = "now" // being checked now
	CheckMet  = "met"
)

// Check is one thing that must hold for an item to be done.
type Check struct {
	Text  string `json:"text"`
	State string `json:"state"`
}

// Lane is one item running in a lane.
type Lane struct {
	Slot     string `json:"slot"`
	Item     string `json:"item"`
	Ref      string `json:"ref,omitempty"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	State    string `json:"state"`
	Tier     string `json:"tier,omitempty"`
	Harness  string `json:"harness,omitempty"`
	Model    string `json:"model,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	// Heartbeat is the lane's last sign of life; nil if it has not beaten.
	Heartbeat *Beat `json:"heartbeat,omitempty"`
	// Parked is the usage-limit park the lane is in, if it is.
	Parked *foreman.Park `json:"parked,omitempty"`
	// Last is the lane's latest journal entry of any kind; nil if it has no journal.
	Last *Entry              `json:"last,omitempty"`
	PR   *foreman.SnapshotPR `json:"pr,omitempty"`
}

// Beat is a heartbeat as shown.
type Beat struct {
	Time  time.Time `json:"time"`
	Event string    `json:"event"`
	Tool  string    `json:"tool,omitempty"`
}

// Entry names a journal entry without its fields.
type Entry struct {
	Time time.Time `json:"time"`
	Kind string    `json:"kind"`
}

// Event is something that happened, of one of opbrief's kinds or this package's (events.go), and whether the operator has seen it.
type Event struct {
	opbrief.Event
	// New is true when the event is after the last brief, or no brief was ever taken.
	New bool `json:"new"`
}

// Build reads the state directory and returns the View. It fails only when the project name
// or the root cannot be used; any state it cannot read is named in Problems.
func Build(o Options) (View, error) { return buildView(o, nil, nil) }

// buildView is Build with what a Loader remembers of the streams and journals it has read; nil
// reads them all.
func buildView(o Options, streams streamCache, journals journalCache) (View, error) {
	jr, err := journal.New(o.Root)
	if err != nil {
		return View{}, err
	}
	if o.Project == "" {
		return View{}, errors.New("view: no project")
	}
	if _, err := jr.Items(o.Project); err != nil { // the project name is a path part: check it
		return View{}, err
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	now = now.UTC()
	if o.StaleAfter <= 0 {
		o.StaleAfter = DefaultStaleAfter
	}
	if o.Events == 0 {
		o.Events = DefaultEvents
	}
	jr.Now = func() time.Time { return now }

	b := builder{o: o, jr: jr, now: now, streams: streams, cache: journals}
	v := View{Project: o.Project, Built: now, Groups: []Group{}, Columns: []Column{}, Lanes: []Lane{}, Events: []Event{},
		BaseCI: BaseCI{Verdict: foreman.BaseCIUnknown}}
	snap, haveSnap := b.snapshot(&v)
	b.foreman(&v)
	b.items(&v, snap, haveSnap)
	b.quota(&v)
	b.events(&v)
	b.trends(&v, snap)
	return v, nil
}

type builder struct {
	o   Options
	jr  *journal.Journal
	now time.Time

	streams streamCache
	cache   journalCache
}

// journals reads jr's journals: every journal entry of a build comes through it.
func (b builder) journals() cachedJournals { return cachedJournals{b.jr, b.cache} }

func (b builder) problem(v *View, format string, args ...any) {
	v.Problems = append(v.Problems, fmt.Sprintf(format, args...))
}

func (b builder) snapshot(v *View) (foreman.Snapshot, bool) {
	s, err := foreman.ReadSnapshot(b.jr, b.o.Project)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		v.Snapshot.Stale = true
		b.problem(v, "no board snapshot yet: the foreman has not run for this project")
		return foreman.Snapshot{}, false
	case err != nil:
		v.Snapshot.Stale = true
		b.problem(v, "board snapshot: %v", err)
		return foreman.Snapshot{}, false
	}
	v.Snapshot = SnapshotInfo{
		Present: true, Taken: s.Taken, Age: s.Age(b.now), Stale: s.Stale(b.now, b.o.StaleAfter),
	}
	if s.Project != "" && s.Project != b.o.Project {
		b.problem(v, "board snapshot is for project %q, not %q", s.Project, b.o.Project)
		v.Snapshot = SnapshotInfo{Stale: true}
		return foreman.Snapshot{}, false
	}
	if s.BaseCI != nil {
		v.BaseCI = baseCI(*s.BaseCI, b.now)
	}
	return s, true
}

func baseCI(s foreman.SnapshotBaseCI, now time.Time) BaseCI {
	c := BaseCI{Branch: s.Branch, SHA: s.SHA, Verdict: foreman.BaseCIUnknown, Seen: s.Seen}
	switch s.Verdict {
	case foreman.BaseCIPassing, foreman.BaseCIFailing, foreman.BaseCIPending:
		c.Verdict = s.Verdict
	}
	if !s.Seen.IsZero() {
		c.Age = now.Sub(s.Seen)
	}
	return c
}

func (b builder) foreman(v *View) {
	h, err := foreman.ReadHalt(b.jr, b.o.Project)
	if err != nil {
		b.problem(v, "foreman halt file: %v", err)
	}
	p, err := foreman.ReadPause(b.jr, b.o.Project)
	if err != nil {
		b.problem(v, "foreman pause file: %v", err)
	}
	v.Foreman = Foreman{Halted: h, Paused: p, Run: b.foremanRun(v)}
	if v.Foreman.Refused, err = foreman.ReadContextRefusal(b.jr, b.o.Project); err != nil {
		v.Foreman.RefusedUnread = err.Error()
		b.problem(v, "agent-context refusal: %v", err)
	}
}

// items fills Groups, Columns and Lanes from the snapshot. Without one they stay empty
// (Groups and Columns still list their names) and the Problems say why.
func (b builder) items(v *View, snap foreman.Snapshot, ok bool) {
	prs := map[string]foreman.SnapshotPR{}
	for _, p := range snap.PullRequests {
		prs[p.Item] = p
	}
	byID := map[string]foreman.SnapshotItem{}
	for _, si := range snap.Items {
		byID[si.ID] = si
	}
	byStatus := map[string][]Item{}
	var laneItems []Item
	var verified time.Time
	for _, si := range snap.Items {
		si = b.claimed(si, snap.Taken)
		it := Item{
			ID: si.ID, Ref: si.Ref, Kind: si.Kind, Title: si.Title, Status: si.Status, Lane: si.Lane,
			Tier: si.Tier, Priority: si.Priority, Size: si.Size, AgeSeconds: si.AgeSeconds, Contract: si.Contract,
		}
		if p, has := prs[si.ID]; has {
			p := p
			it.PR = &p
		}
		if !knownStatus(si.Status) {
			b.problem(v, "item %s has status %q, which is not one of the board's", si.ID, si.Status)
			continue
		}
		it.Proof = b.proof(v, si)
		b.history(&it)
		it.Telemetry = b.telemetry(v, si.ID)
		if t := it.Telemetry; t != nil && t.verify.ended.After(verified) {
			v.VerifyTook, verified = t.verify.took, t.verify.ended
		}
		it.WaitsOn = waitsOn(si.Contract, byID)
		if si.Status == board.Ready { // not one claimed since the snapshot
			it.Held = si.Held
		}
		it.Checks = b.checks(it)
		byStatus[si.Status] = append(byStatus[si.Status], it)
		if si.Lane != "" {
			laneItems = append(laneItems, it)
		}
	}
	for _, g := range groupStatus {
		v.Groups = append(v.Groups, Group{Name: g.Group, Status: g.Status, Items: nonNil(byStatus[g.Status])})
	}
	for _, st := range board.Statuses {
		v.Columns = append(v.Columns, Column{Status: st, Items: nonNil(byStatus[st])})
	}
	if !ok {
		return
	}
	for _, it := range laneItems {
		v.Lanes = append(v.Lanes, b.lane(v, it))
	}
}

// claimed is a Ready item that a lane has claimed since the snapshot was taken, as In progress
// in that lane: the foreman writes the snapshot before it claims. A draft gets the number of the
// issue the claim made of it. A claim that has since been closed or aborted, or one older than
// the snapshot, changes nothing. A journal that cannot be read changes nothing either: proof,
// lane or events report it.
func (b builder) claimed(it foreman.SnapshotItem, taken time.Time) foreman.SnapshotItem {
	if it.Status != board.Ready {
		return it
	}
	entries, err := b.journals().Read(b.o.Project, it.ID)
	if err != nil {
		return it
	}
	for i := len(entries) - 1; i >= 0; i-- {
		switch e := entries[i]; e.Kind {
		case lanerec.KindClose, lanerec.KindClaimAborted:
			return it
		case lanerec.KindClaim:
			if slot, _ := e.Fields["lane"].(string); slot != "" && e.Time.After(taken) {
				it.Status, it.Lane = board.InProgress, slot
				if ref, _ := e.Fields["ref"].(string); ref != "" && it.Kind == board.KindDraft {
					it.Ref, it.Kind = ref, board.KindIssue
				}
			}
			return it
		}
	}
	return it
}

// waitsOn names the dependencies that are not Done. One that is not in the snapshot is not on
// the board any more, and the foreman does not wait for it either (internal/lane, pick.go).
func waitsOn(c *foreman.SnapshotContract, byID map[string]foreman.SnapshotItem) []string {
	if c == nil {
		return nil
	}
	var out []string
	for _, id := range c.DependsOn {
		if d, ok := byID[id]; ok && d.Status != board.Done {
			out = append(out, boardNumber(d))
		}
	}
	return out
}

// boardNumber is an item's number on the board (#41), or its ID when it has none.
func boardNumber(it foreman.SnapshotItem) string {
	if i := strings.LastIndex(it.Ref, "#"); i >= 0 {
		return it.Ref[i:]
	}
	return it.ID
}

// history fills From, Waits, DoneAt and Merged from the item's journal. A journal that cannot be
// read leaves them empty: proof, lane or events report it.
func (b builder) history(it *Item) {
	if it.Status != board.NeedsYou && it.Status != board.Done {
		return
	}
	entries, err := b.journals().Read(b.o.Project, it.ID)
	if err != nil {
		return
	}
	str := func(e journal.Entry, k string) string { s, _ := e.Fields[k].(string); return s }
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if it.Status == board.Done {
			switch e.Kind {
			case lanerec.KindClose:
				it.DoneAt, it.Merged = e.Time, str(e, "status") == board.Done
				return
			case lanerec.KindClaim:
				return // the board says Done before its lane is closed
			}
			continue
		}
		switch e.Kind {
		case lanerec.KindNeedsYou:
			it.From, it.Waits = str(e, "previous_status"), str(e, "reason")
			if k := str(e, "failure_kind"); k != "" && it.Waits != "" {
				it.Waits = k + ": " + it.Waits
			}
			return
		case lanerec.KindClaim, lanerec.KindOverride, lanerec.KindRuling:
			return // that wait is over
		}
	}
}

func (b builder) lane(v *View, it Item) Lane {
	l := Lane{Slot: it.Lane, Item: it.ID, Ref: it.Ref, Title: it.Title, Status: it.Status, Tier: it.Tier, PR: it.PR}
	operator := false
	rec, err := lanerec.ReadState(b.jr, b.o.Project, it.ID)
	switch {
	case err == nil:
		l.Harness, l.Model, l.Worktree = rec.Harness, rec.Model, rec.Worktree
		operator = rec.Operator()
	case errors.Is(err, lanerec.ErrNoState):
		// A lane with no record yet (or one claimed before records moved): not a problem.
	default:
		b.problem(v, "lane record of %s: %v", it.ID, err)
	}
	if beat, err := hook.ReadBeat(b.jr, b.o.Project, it.ID); err == nil {
		l.Heartbeat = &Beat{Time: beat.Time, Event: beat.Event, Tool: beat.Tool}
	} else if !errors.Is(err, fs.ErrNotExist) {
		b.problem(v, "heartbeat of %s: %v", it.ID, err)
	}
	entries, err := b.journals().Read(b.o.Project, it.ID)
	if err != nil {
		b.problem(v, "journal of %s: %v", it.ID, err)
	}
	if n := len(entries); n > 0 {
		l.Last = &Entry{Time: entries[n-1].Time, Kind: entries[n-1].Kind}
		if p, ok := foreman.ActivePark(entries); ok {
			l.Parked = &p
		}
	}
	l.State = laneState(it.Status, l.Parked != nil, operator)
	return l
}

// laneState is how a lane is shown. The board's status decides the first three: it is what
// the foreman moves an item by, so a lane the board has put in Needs you is never drawn as
// working because its last heartbeat was recent.
func laneState(status string, parked, operator bool) string {
	switch {
	case status == board.NeedsYou:
		return LaneNeedsYou
	case parked:
		return LaneParked
	case status == board.InReview:
		return LaneInReview
	case operator:
		return LaneOperator
	}
	return LaneWorking
}

// quota summarises each configured pool from its usage snapshot. A lane counts against the
// pool of its harness.
func (b builder) quota(v *View) {
	names := b.o.Usage.Names()
	if len(names) == 0 {
		v.Quota = opbrief.SummarizeQuotas(nil)
		return
	}
	running := map[string]int{}
	for _, l := range v.Lanes {
		running[l.Harness]++
	}
	checks := make([]usage.PoolCheck, 0, len(names))
	for _, n := range names {
		p := b.o.Usage.Pools[n]
		checks = append(checks, usage.CheckPool(b.jr.Root, p, running[p.Harness], b.now))
	}
	v.Quota = opbrief.SummarizeQuotas(checks)
}

// events lists the newest events, and marks those after the last brief. It runs after items,
// which read the streams.
func (b builder) events(v *View) {
	if st, ok, err := opbrief.ReadState(b.jr, b.o.Project); err != nil {
		b.problem(v, "operator brief state: %v", err)
	} else if ok {
		v.LastBrief = st.Time
	}
	if b.o.Events < 0 {
		return
	}
	evs, err := opbrief.EventsWith(b.journals(), b.o.Project, time.Time{}, b.now, eventOf)
	if err != nil {
		b.problem(v, "journals: %v", err)
		return
	}
	evs = append(evs, b.streamEvents(v)...)
	// Sorted oldest first and then turned round, so that entries of one journal with the same
	// time keep their order too.
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].Time.Before(evs[j].Time) })
	slices.Reverse(evs)
	if len(evs) > b.o.Events {
		evs = evs[:b.o.Events]
	}
	for _, e := range evs {
		v.Events = append(v.Events, Event{Event: e, New: v.LastBrief.IsZero() || e.Time.After(v.LastBrief)})
	}
}

func knownStatus(s string) bool {
	for _, st := range board.Statuses {
		if st == s {
			return true
		}
	}
	return false
}

func nonNil(items []Item) []Item {
	if items == nil {
		return []Item{}
	}
	return items
}

// Count is how many items the group holds.
func (g Group) Count() int { return len(g.Items) }

// Group returns the group of that name, and whether there is one.
func (v View) Group(name string) (Group, bool) {
	for _, g := range v.Groups {
		if strings.EqualFold(g.Name, name) {
			return g, true
		}
	}
	return Group{}, false
}
