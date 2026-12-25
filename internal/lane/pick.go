package lane

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
)

// MaxLanesEnv is the environment variable that sets an operator's lane width for a session.
const MaxLanesEnv = "HYPERION_MAX_LANES"

// MaxLanesSource names where the effective lane width came from.
type MaxLanesSource string

const (
	MaxLanesFlag    MaxLanesSource = "flag"
	MaxLanesEnvSrc  MaxLanesSource = "env"
	MaxLanesHost    MaxLanesSource = "overlay" // the host overlay's host.lanes
	MaxLanesAdapter MaxLanesSource = "adapter"
)

// EffectiveMaxLanes is the lane width in force, together with the project's ceiling from
// the adapter and the source that chose it.
type EffectiveMaxLanes struct {
	Value   int
	Ceiling int
	Source  MaxLanesSource
}

// ResolveMaxLanes resolves the effective lane width in precedence order: flag (--max-lanes),
// then environment (HYPERION_MAX_LANES), then the adapter's project.max_lanes (the project's
// ceiling). The floor is 1, and any value above ceiling is an error naming both numbers.
func ResolveMaxLanes(flagVal int, flagSet bool, envVal string, ceiling int) (EffectiveMaxLanes, error) {
	return ResolveHostMaxLanes(flagVal, flagSet, envVal, 0, ceiling)
}

// ResolveHostMaxLanes is ResolveMaxLanes with the host overlay's host.lanes (0 when it sets
// none) between the environment and the ceiling: flag, environment, overlay, then the
// project's ceiling (ADR 0019).
func ResolveHostMaxLanes(flagVal int, flagSet bool, envVal string, hostVal, ceiling int) (EffectiveMaxLanes, error) {
	if ceiling < 1 {
		return EffectiveMaxLanes{}, fmt.Errorf("project.max_lanes must be at least 1, got %d", ceiling)
	}
	if flagSet {
		if flagVal < 1 {
			return EffectiveMaxLanes{}, fmt.Errorf("--max-lanes must be at least 1, got %d", flagVal)
		}
		if flagVal > ceiling {
			return EffectiveMaxLanes{}, fmt.Errorf("--max-lanes %d exceeds project.max_lanes (%d)", flagVal, ceiling)
		}
		return EffectiveMaxLanes{Value: flagVal, Ceiling: ceiling, Source: MaxLanesFlag}, nil
	}
	if s := strings.TrimSpace(envVal); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil {
			return EffectiveMaxLanes{}, fmt.Errorf("%s must be an integer, got %q", MaxLanesEnv, s)
		}
		if n < 1 {
			return EffectiveMaxLanes{}, fmt.Errorf("%s must be at least 1, got %d", MaxLanesEnv, n)
		}
		if n > ceiling {
			return EffectiveMaxLanes{}, fmt.Errorf("%s=%d exceeds project.max_lanes (%d)", MaxLanesEnv, n, ceiling)
		}
		return EffectiveMaxLanes{Value: n, Ceiling: ceiling, Source: MaxLanesEnvSrc}, nil
	}
	if hostVal != 0 {
		if hostVal < 1 || hostVal > ceiling {
			return EffectiveMaxLanes{}, fmt.Errorf("host.lanes %d must be 1 to project.max_lanes (%d)", hostVal, ceiling)
		}
		return EffectiveMaxLanes{Value: hostVal, Ceiling: ceiling, Source: MaxLanesHost}, nil
	}
	return EffectiveMaxLanes{Value: ceiling, Ceiling: ceiling, Source: MaxLanesAdapter}, nil
}

// PickInput is what the claim decides from.
type PickInput struct {
	Items []board.Item // the whole board, in board order
	Local []Info       // open lane records on this host (*.lane.json), which do not lag the board
	// Changed holds, by item ID, the files a running lane has changed (RunningChanges). They
	// count with its predicted paths; a lane with no entry is judged by those alone.
	Changed  map[string][]string
	MaxLanes int      // effective lane width in force (1 to project.max_lanes)
	Gates    []string // the adapter's gates.human: labels a human decides on
	Attended bool     // a human is here, so gated items may be claimed
	Only     string   // a reference to the one item to claim, as board.Find reads it; empty to pick
	// AnySize is set for an operator-run claim (`hyp claim --self`). Unset, the pick is the
	// foreman's and passes over an item above Size M (ADR 0029). --attended does not set it.
	AnySize bool
	// AllowAuthor, when set, checks whether an item's author is trusted; a non-empty return
	// value is the reason the item is passed over.
	AllowAuthor func(board.Item) string
	// RequireReadyContract, when true, passes over any Ready item missing a field of the
	// Ready contract (acceptance, paths, done_when, size, class; docs/plan.md, "The Ready
	// contract"). --attended does not bypass it.
	RequireReadyContract bool
	// AllowItem, when set, runs for each candidate item that passes the Ready contract,
	// dependency and overlap checks. A non-empty skipReason passes the item over; a non-nil
	// err stops picking immediately.
	AllowItem func(board.Item, Spec) (skipReason string, err error)
}

// Skip is a Ready item the pick passed over, and why.
type Skip struct {
	Item      board.Item
	Reason    string
	AboveSize bool // passed over for its Size alone: --self would take it
	// Waits is what the item waits on, in a few words that follow its name ("waits on ...");
	// "" when only Reason says it.
	Waits string
	// OnDependency is set when the item was passed over for an unfinished depends_on.
	OnDependency bool
}

// Plan is the outcome of a pick.
type Plan struct {
	Item    board.Item // the item to claim
	Spec    Spec       // what its body says
	Slot    string     // the lane number it takes, "1" to effective max lanes
	Skipped []Skip     // Ready items passed over, in pick order
}

// Running returns the items in a lane: those whose Lane field is set. A lane is occupied
// from claim until `lane done` clears the field, whatever the item's status.
func Running(items []board.Item) []board.Item {
	var out []board.Item
	for _, it := range items {
		if it.Lane != "" {
			out = append(out, it)
		}
	}
	return out
}

// NoneError says nothing could be claimed.
type NoneError struct{ Skipped []Skip }

func (e *NoneError) Error() string {
	if len(e.Skipped) == 0 {
		return "nothing to claim: no item is Ready"
	}
	var lines []string
	for _, s := range e.Skipped {
		lines = append(lines, "  "+Describe(s.Item)+": "+s.Reason)
	}
	return "nothing to claim; every Ready item was passed over:\n" + strings.Join(lines, "\n")
}

// Describe names an item for a person: its reference or ID, and its title.
func Describe(it board.Item) string {
	id := it.Ref()
	if id == "" {
		id = it.ID
	}
	return fmt.Sprintf("%s (%s)", id, strings.Join(strings.Fields(it.Title), " "))
}

// PriorityRank orders the Priority field's values, lowest first: "P0" before "P1", then the
// common words (urgent, critical; high; medium, normal; low), then a bare number. An unset
// priority is last, and an unknown word comes before it.
func PriorityRank(p string) int {
	p = strings.ToLower(strings.TrimSpace(p))
	switch p {
	case "":
		return 1000
	case "urgent", "critical", "blocker":
		return 0
	case "high":
		return 1
	case "medium", "normal":
		return 2
	case "low":
		return 3
	}
	if n, err := strconv.Atoi(strings.TrimPrefix(p, "p")); err == nil && n >= 0 && n < 100 {
		return n
	}
	return 500
}

// Less is the order a board is put in when nobody has planned it: best priority first, then
// the oldest item, then the lowest ID. `hyp plan` falls back to it.
func Less(a, b board.Item) bool {
	if ra, rb := PriorityRank(a.Priority), PriorityRank(b.Priority); ra != rb {
		return ra < rb
	}
	if ta, tb := created(a), created(b); !ta.Equal(tb) {
		return ta.Before(tb)
	}
	return a.ID < b.ID
}

// Pick chooses the item to claim: the Ready item with the best priority, then the first on
// the board, that is not human-gated (unless attended), whose predicted paths do
// not overlap a running lane's, and a free lane slot to put it in. It refuses when
// max_lanes lanes are running. Passed-over items come back in the plan or in the NoneError.
func Pick(in PickInput) (Plan, error) {
	if in.MaxLanes < 1 {
		return Plan{}, fmt.Errorf("max lanes must be at least 1, got %d", in.MaxLanes)
	}
	in.Items = mergeLocal(in.Items, in.Local)
	running := Running(in.Items)
	if len(running) >= in.MaxLanes {
		var names []string
		for _, r := range running {
			names = append(names, fmt.Sprintf("lane %s: %s", r.Lane, Describe(r)))
		}
		return Plan{}, fmt.Errorf("%d of %d lanes are running (%s); finish one with `lane done`", len(running), in.MaxLanes, strings.Join(names, "; "))
	}
	slot := freeSlot(running, in.MaxLanes)
	runSpecs := runningSpecs(running)

	var cands []board.Item
	if in.Only != "" {
		it, err := board.Find(in.Items, in.Only)
		if err != nil {
			return Plan{}, err
		}
		if it.Status != board.Ready {
			return Plan{}, fmt.Errorf("%s is %s, not Ready", Describe(it), orDash(it.Status))
		}
		cands = []board.Item{it}
	} else {
		for _, it := range in.Items {
			if it.Status == board.Ready {
				cands = append(cands, it)
			}
		}
	}
	// Priority first, then the order of the board: cands are in board order and the sort is
	// stable. `hyp plan` writes that order; a board nobody planned keeps the order its items
	// were added in, and a person may drag an item up.
	sort.SliceStable(cands, func(i, j int) bool {
		return PriorityRank(cands[i].Priority) < PriorityRank(cands[j].Priority)
	})

	var skipped []Skip
	for _, it := range cands {
		spec, skip := judge(it, in, running, runSpecs)
		if skip.Reason != "" {
			skipped = append(skipped, skip)
			continue
		}
		if in.AllowItem != nil {
			skipReason, err := in.AllowItem(it, spec)
			if err != nil {
				return Plan{}, err
			}
			if skipReason != "" {
				skipped = append(skipped, Skip{Item: it, Reason: skipReason})
				continue
			}
		}
		return Plan{Item: it, Spec: spec, Slot: slot, Skipped: skipped}, nil
	}
	if in.Only != "" && len(skipped) == 1 {
		return Plan{}, errors.New(Describe(skipped[0].Item) + ": " + skipped[0].Reason)
	}
	return Plan{Skipped: skipped}, &NoneError{Skipped: skipped}
}

// runningSpecs reads what each running lane's body says. A lane whose body cannot be read has
// unknown paths, and so overlaps all.
func runningSpecs(running []board.Item) []Spec {
	specs := make([]Spec, len(running))
	for i, r := range running {
		s, _, err := ParseSpec(r.Body)
		if err != nil {
			s = Spec{}
		}
		specs[i] = s
	}
	return specs
}

// judge returns why an item cannot be claimed, or its spec and a Skip with an empty Reason.
func judge(it board.Item, in PickInput, running []board.Item, runSpecs []Spec) (Spec, Skip) {
	no := func(reason, waits string) (Spec, Skip) {
		return Spec{}, Skip{Item: it, Reason: reason, Waits: waits, AboveSize: reason == sizeCapReason(it.Size)}
	}
	switch it.Kind {
	case board.KindDraft, board.KindIssue:
	default:
		return no("a "+it.Kind+" cannot be worked in a lane", "")
	}
	if it.Lane != "" {
		return no("already in lane "+it.Lane, "is already in lane "+it.Lane)
	}
	if in.AllowAuthor != nil {
		if reason := in.AllowAuthor(it); reason != "" {
			return no(reason, "waits on a trusted author")
		}
	}
	// Before anything about its block or size: nothing makes a split parent claimable.
	if len(splitParts(it.Body)) > 0 {
		return no(splitParentReason, "waits on its parts")
	}
	spec, _, err := ParseSpec(it.Body)
	if err != nil {
		return no(err.Error(), "waits on a fix to its hyperion block")
	}
	if q := strings.TrimSpace(spec.Ruling); q != "" {
		return no(fmt.Sprintf("open ruling: %s", clipRuling(q, 160)), "waits on a ruling")
	}
	if !in.Attended {
		if l := gateLabel(in.Gates, it.Labels, spec.Labels); l != "" {
			return no(fmt.Sprintf("human-gated by %q; claim it attended", l), fmt.Sprintf("waits on an attended claim (gate %q)", l))
		}
	}
	if in.RequireReadyContract {
		if err := CheckReadyContract(spec, it.Size); err != nil {
			return no(err.Error(), "waits on its Ready contract ("+strings.Join(ReadyContractMissing(spec, it.Size), ", ")+")")
		}
	}
	if !in.AnySize {
		if reason := sizeCapReason(it.Size); reason != "" {
			return no(reason, "waits on a split (Size "+strings.ToUpper(strings.TrimSpace(it.Size))+")")
		}
	}
	for _, dep := range spec.DependsOn {
		// An item that is not on the board any more (archived once done) is not waited for.
		for _, d := range in.Items {
			if d.ID == dep && d.Status != board.Done {
				id := d.Ref()
				if id == "" {
					id = d.ID
				}
				spec, skip := no(fmt.Sprintf("it depends on %s, which is %s", Describe(d), orDash(d.Status)), "waits on "+id)
				skip.OnDependency = true
				return spec, skip
			}
		}
	}
	for i, r := range running {
		if conflicts(it.ID, spec, r.ID, runSpecs[i]) {
			return no(fmt.Sprintf("it conflicts with lane %s (%s)", r.Lane, Describe(r)), "waits on lane "+r.Lane+" (conflict)")
		}
		// The file comes before the lane's title: `hyp brief --me` clips a long reason.
		if f := changedOverlap(spec.Paths, in.Changed[r.ID]); f != "" {
			return no(fmt.Sprintf("its paths overlap lane %s at %s, which that lane changed (%s)", r.Lane, f, Describe(r)),
				fmt.Sprintf("waits on lane %s (paths overlap)", r.Lane))
		}
		if Overlap(spec.Paths, runSpecs[i].Paths) {
			why, short := "its paths overlap", "paths overlap"
			at := ""
			if len(spec.Paths) == 0 {
				why, short = "it predicts no paths, so it may overlap", "no predicted paths"
			} else if len(runSpecs[i].Paths) == 0 {
				why, short = "that lane predicts no paths, so it may overlap", "no predicted paths"
			} else {
				at = " at " + predictedOverlap(spec.Paths, runSpecs[i].Paths)
			}
			return no(fmt.Sprintf("%s lane %s%s (%s)", why, r.Lane, at, Describe(r)), fmt.Sprintf("waits on lane %s (%s)", r.Lane, short))
		}
	}
	return spec, Skip{}
}

// changedOverlap returns the first of the changed files that the predicted paths cover, or ""
// if none. A file name is the lane's text, so one with odd characters is quoted. An item that
// predicts no paths is left to Overlap, which says so.
func changedOverlap(paths, changed []string) string {
	if len(paths) == 0 {
		return ""
	}
	for _, f := range changed {
		if Overlap(paths, []string{f}) {
			if q := strconv.QuoteToGraphic(f); q != `"`+f+`"` {
				return q
			}
			return f
		}
	}
	return ""
}

// predictedOverlap names where two overlapping sets of predicted paths meet: the narrower
// path of the first pair that overlaps.
func predictedOverlap(a, b []string) string {
	for _, x := range a {
		for _, y := range b {
			if !Overlap([]string{x}, []string{y}) {
				continue
			}
			if x == "." || (y != "." && len(y) > len(x)) {
				return y
			}
			return x
		}
	}
	return ""
}

// splitParentReason says why an item that was split is not claimed. `hyp brief --me` clips
// the reason at 100 bytes, so it stays shorter than that.
const splitParentReason = "it was split into parts, which carry the work"

// splitEntry is one part on a "Split into:" line, as internal/changes writes it: the part's
// item ID, then its title in parentheses, the entries separated by ", ". Asking for an item ID
// keeps a sentence that merely starts with those words from reading as a split.
var splitEntry = regexp.MustCompile(`(?:^|, )(PVTI_[A-Za-z0-9_-]+)(?: \(|,|$)`)

// splitParts returns the IDs of the parts a body says its item was split into, or nil if it
// was not split. A line inside a code fence is a quotation, not a link.
func splitParts(body string) []string {
	var parts []string
	fence := ""
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if f := fenceOpen.FindString(trimmed); f != "" {
			fence = f
			continue
		}
		if rest, ok := strings.CutPrefix(trimmed, "Split into: "); ok {
			for _, m := range splitEntry.FindAllStringSubmatch(rest, -1) {
				parts = append(parts, m[1])
			}
		}
	}
	return parts
}

var fenceOpen = regexp.MustCompile("^(`{3,}|~{3,})")

// FinishedSplitParents returns the split parents that the merge of item part completes, a
// parent's own parent after it: each has every part finished and is not Done yet. A part is
// finished when it is Done and so are the parts it was split into itself (a split may close
// its original at once, before the work is done). As for depends_on, a part that is no longer
// on the board (archived once done) is not waited for.
func FinishedSplitParents(items []board.Item, part string) []board.Item {
	byID := make(map[string]board.Item, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}
	// done holds what counts as Done although the listing, which can lag a write, may not say
	// so: the merged part, and each parent this call returns.
	done := map[string]bool{part: true}
	seen := map[string]bool{}
	var finished func(id string) bool
	finished = func(id string) bool {
		it, ok := byID[id]
		if !ok {
			return true
		}
		if seen[id] || (it.Status != board.Done && !done[id]) {
			return false
		}
		seen[id] = true // a cycle of hand-written links finishes nothing
		defer delete(seen, id)
		for _, p := range splitParts(it.Body) {
			if !finished(p) {
				return false
			}
		}
		return true
	}

	var out []board.Item
	visited := map[string]bool{part: true}
	for queue := []string{part}; len(queue) > 0; queue = queue[1:] {
		for _, parent := range items {
			parts := splitParts(parent.Body)
			if visited[parent.ID] || !slices.Contains(parts, queue[0]) ||
				slices.ContainsFunc(parts, func(p string) bool { return !finished(p) }) {
				continue
			}
			visited[parent.ID] = true
			if parent.Status != board.Done {
				done[parent.ID] = true
				out = append(out, parent)
			}
			queue = append(queue, parent.ID)
		}
	}
	return out
}

// sizeCapReason says why the foreman may not claim an item of this Size, or "" if it may: M
// is the largest it takes (ADR 0029). A size it does not know counts as M, as for routing and
// tiers. `hyp brief --me` clips the reason at 100 bytes, so it stays shorter than that.
func sizeCapReason(size string) string {
	s := strings.ToUpper(strings.TrimSpace(size))
	if s != "L" && s != "XL" {
		return ""
	}
	return fmt.Sprintf("Size %s is over the foreman's cap (M); split it with hyp board split, or claim it with --self", s)
}

// Gated says which human gate an item is under, or "" if none: the first of its labels, on
// the issue or in the hyperion block of its body, that gates names. Labels in a draft's block
// are never applied to the issue made from it, so a check that reads the issue's labels alone
// would miss them; anything that decides whether a human must look (the foreman, before it
// advances an item) asks here. A block that cannot be read fails closed: it counts as gated.
func Gated(it board.Item, gates []string) string {
	spec, _, err := ParseSpec(it.Body)
	if err != nil {
		return "(unreadable hyperion block)"
	}
	return gateLabel(gates, it.Labels, spec.Labels)
}

// gateLabel returns the first of the item's labels, from the issue or its block, that the
// adapter names as a human gate, matched without regard to case; "" if none.
func gateLabel(gates []string, label ...[]string) string {
	for _, ls := range label {
		for _, l := range ls {
			for _, g := range gates {
				if strings.EqualFold(strings.TrimSpace(l), g) {
					return l
				}
			}
		}
	}
	return ""
}

// freeSlot is the lowest lane number from 1 to max that no running lane holds. Pick has
// checked that fewer than max lanes run, so one exists unless two lanes share a number, in
// which case a number past max is never returned.
func freeSlot(running []board.Item, max int) string {
	taken := map[string]bool{}
	for _, r := range running {
		taken[strings.TrimSpace(r.Lane)] = true
	}
	for n := 1; n <= max; n++ {
		if s := strconv.Itoa(n); !taken[s] {
			return s
		}
	}
	return strconv.Itoa(max)
}

func created(it board.Item) time.Time {
	t, err := time.Parse(time.RFC3339, it.Created)
	if err != nil {
		return time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC) // an unknown age sorts last
	}
	return t
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func clipRuling(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= max {
		return s
	}
	cut := 0
	for i := range s {
		if i > max {
			break
		}
		cut = i
	}
	return s[:cut] + "..."
}

// conflicts reports whether either item names the other in its conflicts_with.
func conflicts(aID string, a Spec, bID string, b Spec) bool {
	for _, x := range a.ConflictsWith {
		if x == bID {
			return true
		}
	}
	for _, x := range b.ConflictsWith {
		if x == aID {
			return true
		}
	}
	return false
}

// mergeLocal overlays the host's open lane records onto the board listing without mutating
// items. GitHub Projects reads can lag a few seconds behind a write, so an item claimed
// moments ago may still appear Ready with no Lane on the board; its local record does not
// lag. An item with an open record is running, holds its slot, and contributes its paths and
// conflicts_with to overlap checks. A local record whose item is absent from the listing is
// still counted with empty paths (which conservatively overlap everything).
func mergeLocal(items []board.Item, local []Info) []board.Item {
	if len(local) == 0 {
		return items
	}
	merged := append([]board.Item(nil), items...)
	idx := make(map[string]int, len(merged))
	for i, it := range merged {
		idx[it.ID] = i
	}
	for _, rec := range local {
		id := strings.TrimSpace(rec.Item)
		if id == "" {
			continue
		}
		slot := strings.TrimSpace(rec.Lane)
		if i, ok := idx[id]; ok {
			if slot != "" {
				merged[i].Lane = slot
			} else if merged[i].Lane == "" {
				merged[i].Lane = "local"
			}
			if merged[i].Title == "" && rec.Title != "" {
				merged[i].Title = rec.Title
			}
			if merged[i].Number == 0 {
				applyRef(&merged[i], rec.Ref)
			}
			continue
		}
		if slot == "" {
			slot = "local"
		}
		it := board.Item{
			ID:     id,
			Title:  rec.Title,
			Status: board.InProgress,
			Lane:   slot,
		}
		applyRef(&it, rec.Ref)
		idx[id] = len(merged)
		merged = append(merged, it)
	}
	return merged
}

// applyRef parses "owner/name#12" into it.Repo and it.Number when well-formed.
func applyRef(it *board.Item, ref string) {
	repo, numStr, ok := strings.Cut(strings.TrimSpace(ref), "#")
	if !ok || repo == "" {
		return
	}
	n, err := strconv.Atoi(numStr)
	if err != nil || n < 1 {
		return
	}
	it.Repo, it.Number = repo, n
}
