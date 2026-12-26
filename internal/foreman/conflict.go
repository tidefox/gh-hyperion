package foreman

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// The order of lanes that conflict in the same files (docs/adr/0041-conflicting-lanes-take-turns.md).
// Everything here is read from the lanes' journals and the last reading of each pull request,
// so it survives a restart and `hyp tick`, `hyp status` and the claim step agree.

// ConflictHold is how long a lane's conflict holds other lanes and new claims: from its latest
// conflict wake, or, for a lane not yet woken, from when another began to wait for it. A pull
// request that waits for the owner's approval therefore stops nothing for good.
const ConflictHold = time.Hour

// KindConflictWait is the journal line of a lane that waits for another before its conflict
// wake: on (the other's item), name, files.
const KindConflictWait = "conflict_wait"

// HoldConflict is the ClaimHold.Kind of claims that wait for a conflict to end.
const HoldConflict = "conflict"

// Conflict is a lane of this host whose pull request conflicts, or that was woken for a
// conflict less than ConflictHold ago.
type Conflict struct {
	Item, Name string
	Claimed    time.Time
	Files      []string  // the files of its latest failed rebase; nil when not known
	Woken      time.Time // its latest conflict wake, zero when none holds any more
	Since      time.Time // the latest journal line of a conflict that is not resolved
	// Unresolved says the pull request conflicts, as far as this host knows.
	Unresolved bool
	Waits      map[string]time.Time // by item: when it began to wait for that lane
}

// ConflictOf reads one lane. seen is the last reading of its pull request, the zero value if
// none. ok is false for a lane that holds nobody back: closed, in Needs you, held, parked,
// operator-run, its pull request ended, or with no conflict.
func ConflictOf(item string, entries []journal.Entry, seen SnapshotPR, now time.Time) (c Conflict, ok bool) {
	i := LastClaim(entries)
	if i < 0 || Operator(entries) || Held(entries) {
		return c, false
	}
	if _, parked := ActivePark(entries); parked {
		return c, false
	}
	claim := entries[i]
	c = Conflict{Item: item, Name: item, Claimed: claim.Time, Waits: map[string]time.Time{}}
	if n := str(claim, "lane"); n != "" {
		c.Name = "lane " + n
	}
	needsYou, failed := false, false
	for _, e := range entries[i+1:] {
		switch e.Kind {
		case lanerec.KindClose, lanerec.KindClaimAborted:
			return Conflict{}, false
		case lanerec.KindNeedsYou:
			needsYou, failed = true, false
			c.Woken, c.Since, c.Files, c.Waits = time.Time{}, time.Time{}, nil, map[string]time.Time{}
			continue
		case lanerec.KindRebaseStarted:
		case lanerec.KindRebaseFailed:
			if str(e, "failure_kind") == watch.KindConflict {
				failed, c.Since, c.Files = true, e.Time, nil
				if s := str(e, "files"); s != "" {
					c.Files = strings.Split(s, ",")
				}
			}
		case lanerec.KindPush, lanerec.KindRebase:
			failed = false
		case lanerec.KindWake:
			if str(e, "failure_kind") == watch.KindConflict {
				c.Woken = e.Time
			}
		case KindConflictWait:
			c.Since = e.Time
			if on := str(e, "on"); c.Waits[on].IsZero() {
				c.Waits[on] = e.Time
			}
		default:
			continue
		}
		needsYou = false // the lane was handed back and acted on
	}
	current := seen.Seen.After(claim.Time)
	if needsYou || current && seen.State != "" && seen.State != "open" {
		return Conflict{}, false
	}
	if !c.Woken.IsZero() && now.Sub(c.Woken) >= ConflictHold {
		c.Woken = time.Time{}
	}
	c.Unresolved = failed || current && seen.State == "open" && inConflict(seen)
	return c, c.Unresolved || !c.Woken.IsZero()
}

// ConflictLanes reads every lane of this host that has a journal, in the order they take turns:
// those woken for their conflict first, then by claim. A journal that cannot be read is left
// out: the tick of that lane says so.
func ConflictLanes(jr *journal.Journal, project string, now time.Time) ([]Conflict, error) {
	items, err := jr.Items(project)
	if err != nil {
		return nil, err
	}
	var all []Conflict
	for _, item := range items {
		entries, err := jr.Read(project, item)
		if err != nil {
			continue
		}
		seen, _ := ReadPRSeenOf(jr, project, item)
		c, ok := ConflictOf(item, entries, seen, now)
		if !ok {
			continue
		}
		if rec, err := lanerec.ReadState(jr, project, item); err == nil && rec.Ref != "" {
			c.Name += " (" + rec.Ref + ")"
		}
		all = append(all, c)
	}
	sortConflicts(all)
	return all, nil
}

func sortConflicts(all []Conflict) {
	sort.SliceStable(all, func(i, j int) bool { return all[i].before(all[j]) })
}

func (c Conflict) before(o Conflict) bool {
	if w := !c.Woken.IsZero(); w != !o.Woken.IsZero() {
		return w
	}
	if !c.Claimed.Equal(o.Claimed) {
		return c.Claimed.Before(o.Claimed)
	}
	return c.Item < o.Item
}

// shared is the files two conflicts have in common, and whether they may collide: a lane whose
// files are not known may share any.
func (c Conflict) shared(o Conflict) ([]string, bool) {
	if c.Files == nil || o.Files == nil {
		return nil, true
	}
	var both []string
	for _, f := range c.Files {
		if slices.Contains(o.Files, f) {
			both = append(both, f)
		}
	}
	return both, len(both) > 0
}

// ConflictAhead is the lane that item must let resolve its conflict first, if one is. all is as
// ConflictLanes gives it. A lane that was not woken is waited for only ConflictHold.
func ConflictAhead(item string, all []Conflict, now time.Time) (ahead Conflict, files []string, ok bool) {
	i := slices.IndexFunc(all, func(c Conflict) bool { return c.Item == item })
	if i < 0 || !all[i].Unresolved {
		return Conflict{}, nil, false
	}
	me := all[i]
	for _, o := range all[:i] {
		both, collide := me.shared(o)
		if since := me.Waits[o.Item]; !collide || o.Woken.IsZero() && !since.IsZero() && now.Sub(since) >= ConflictHold {
			continue
		}
		return o, both, true
	}
	return Conflict{}, nil, false
}

// ConflictClaimHold is why no new item is claimed while a conflict is being resolved, or nil.
// The text changes only with the lane waited for, so that it is logged once.
func ConflictClaimHold(all []Conflict, now time.Time) *ClaimHold {
	for _, c := range all {
		from, doing := c.Woken, "resolves a conflict, or its resolved pull request waits for CI or the merge"
		if from.IsZero() {
			from, doing = c.Since, "has a conflict to resolve"
			if !c.Unresolved || from.IsZero() || now.Sub(from) >= ConflictHold {
				continue
			}
		}
		return &ClaimHold{Kind: HoldConflict, Reason: fmt.Sprintf("waiting for %s, which %s%s; until it merges, closes or goes to Needs you, or %s",
			c.Name, doing, inFiles(c.Files), from.Add(ConflictHold).UTC().Format(time.RFC3339))}
	}
	return nil
}

func inFiles(files []string) string {
	const most = 3
	switch {
	case len(files) == 0:
		return ""
	case len(files) > most:
		return fmt.Sprintf(" in %s and %d more", strings.Join(files[:most], ", "), len(files)-most)
	}
	return " in " + strings.Join(files, ", ")
}

// ConflictWait is what a lane that waits for another journals.
type ConflictWait struct {
	On    string   `json:"on"`
	Name  string   `json:"name"`
	Files []string `json:"files,omitempty"`
}

// Reason says which lane is waited for.
func (w ConflictWait) Reason() string {
	return fmt.Sprintf("waits for %s to resolve its conflict%s first", w.Name, inFiles(w.Files))
}

// RecordConflictWait journals that item waits.
func RecordConflictWait(jr *journal.Journal, project, item string, w ConflictWait) error {
	f := map[string]any{"on": w.On, "name": w.Name}
	if len(w.Files) > 0 {
		f["files"] = strings.Join(w.Files, ",")
	}
	_, err := jr.Append(project, item, KindConflictWait, f)
	return err
}

// waitRecorded says whether the wait for on is the lane's latest since it last acted.
func waitRecorded(entries []journal.Entry, on string) bool {
	for _, e := range slices.Backward(Run(entries)) {
		switch e.Kind {
		case KindConflictWait:
			return str(e, "on") == on
		case lanerec.KindRebaseStarted, lanerec.KindRebase, lanerec.KindRebaseFailed, lanerec.KindPush, lanerec.KindNeedsYou:
			return false
		}
	}
	return false
}

// waitedSinceRebase says whether the lane waited for another since it last tried to rebase: the
// base has likely moved, so what that rebase said is out of date.
func waitedSinceRebase(entries []journal.Entry) bool {
	for _, e := range slices.Backward(Run(entries)) {
		switch e.Kind {
		case KindConflictWait:
			return true
		case lanerec.KindRebaseStarted, lanerec.KindRebase, lanerec.KindRebaseFailed, lanerec.KindPush, lanerec.KindNeedsYou:
			return false
		}
	}
	return false
}

// FirstConflictWake is when the lane was first woken for a conflict since its claim or latest
// Needs you, and the base commit that conflict was with, "" if not known.
func FirstConflictWake(entries []journal.Entry) (at time.Time, onto string, ok bool) {
	for _, e := range sinceHandback(entries) {
		switch {
		case e.Kind == lanerec.KindRebaseFailed && str(e, "failure_kind") == watch.KindConflict:
			onto = str(e, "onto")
		case e.Kind == lanerec.KindWake && str(e, "failure_kind") == watch.KindConflict:
			return e.Time, onto, true
		}
	}
	return time.Time{}, "", false
}

// The subjects GitHub gives a squash and a merge commit.
var mergedSubject = regexp.MustCompile(`(?m)\(#(\d+)\)$|^Merge pull request #(\d+) `)

// MergedPulls is the pull requests merged since a time: those the subjects of the base's new
// commits name, and those of this host's lanes last seen merged since, which also finds a
// rebase merge. own is left out.
func MergedPulls(jr *journal.Journal, project, subjects string, since time.Time, own int) []int {
	var prs []int
	for _, m := range mergedSubject.FindAllStringSubmatch(subjects, -1) {
		if n, err := strconv.Atoi(m[1] + m[2]); err == nil {
			prs = append(prs, n)
		}
	}
	items, _ := jr.Items(project) // without them the subjects still say
	for _, item := range items {
		if p, ok := ReadPRSeenOf(jr, project, item); ok && p.State == "merged" && p.Seen.After(since) {
			prs = append(prs, p.PR)
		}
	}
	slices.Sort(prs)
	return slices.DeleteFunc(slices.Compact(prs), func(n int) bool { return n == own || n <= 0 })
}

// mergedNote lists pull requests for a Needs you reason, which is cut to one short line on the
// issue, so it goes first.
func mergedNote(prs []int) string {
	const most = 8
	var b []string
	for _, n := range prs[:min(len(prs), most)] {
		b = append(b, "#"+strconv.Itoa(n))
	}
	if len(prs) > most {
		b = append(b, fmt.Sprintf("%d more", len(prs)-most))
	}
	return "merged between its conflict wakes: " + strings.Join(b, ", ")
}
