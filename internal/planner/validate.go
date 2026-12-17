package planner

import (
	"fmt"
	"slices"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/agentctx"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/commitmsg"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// Input is what the planner is asked about, and what a proposal is checked against.
type Input struct {
	Items []board.Item // the whole board, in board order
	Gates []string     // the adapter's gates.human
	Sizes []string     // the values the board's Size field takes; none if it has no such field
	// Tree is what the repository holds at project.base, for the check of predicted paths and
	// the directory list sent to the planner. Nil means it could not be read, and then no path
	// can be shown to exist, so a proposal that shapes an item is rejected.
	Tree Tree
	// Codeowners is the parsed CODEOWNERS file at project.base, used to validate any
	// planner-proposed model_class against the routing rule. Nil if absent.
	Codeowners *agentctx.Codeowners
}

// Queue is the items the planner works on, in board order: those in Inbox or Ready that are
// a draft or an issue and not in a lane.
func (in Input) Queue() []board.Item {
	var q []board.Item
	for _, it := range in.Items {
		if (it.Status == board.Inbox || it.Status == board.Ready) &&
			(it.Kind == board.KindDraft || it.Kind == board.KindIssue) && it.Lane == "" {
			q = append(q, it)
		}
	}
	return q
}

// Context is the other live items (running, in review, waiting for a person): what a queue
// item may depend on or conflict with. Done items and redacted ones are left out.
func (in Input) Context() []board.Item {
	inQueue := map[string]bool{}
	for _, it := range in.Queue() {
		inQueue[it.ID] = true
	}
	var c []board.Item
	for _, it := range in.Items {
		if !inQueue[it.ID] && it.Status != board.Done && it.Kind != board.KindRedacted {
			c = append(c, it)
		}
	}
	return c
}

// Shape is a validated reading of one item: what is written to the board for it.
type Shape struct {
	ID   string    `json:"id"`
	Size string    `json:"size,omitempty"` // as the board's Size field spells it; empty if the board has none
	Spec lane.Spec `json:"spec"`           // type, paths, done_when, depends_on, conflicts_with; never labels
}

// Hold is an item the planner would not shape: a split or a question for a person. The item
// stays where it is.
type Hold struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"` // "split" or "question"
	Reason   string `json:"reason"`
	Parts    []Part `json:"parts,omitempty"`
	Question string `json:"question,omitempty"`
}

// Plan is a checked outcome: the order of the Ready queue, the items to shape, and the items
// held for a person. It comes from a proposal that passed Validate, or from Fallback.
type Plan struct {
	Source string   `json:"source"`           // "planner", "cache" or "fallback"
	Reason string   `json:"reason,omitempty"` // for a fallback, why
	Order  []string `json:"order"`
	Shapes []Shape  `json:"shapes"`
	Holds  []Hold   `json:"holds"`
}

// ValidationError is every reason a proposal was rejected.
type ValidationError struct{ Problems []string }

func (e *ValidationError) Error() string {
	n := len(e.Problems)
	shown := e.Problems
	if n > 10 {
		shown = shown[:10]
	}
	s := fmt.Sprintf("the proposal fails %d checks: %s", n, strings.Join(shown, "; "))
	if n > 10 {
		s += fmt.Sprintf("; and %d more", n-10)
	}
	return s
}

const (
	maxListed   = 200
	maxSplitLen = 8
	maxText     = 2000
)

// Merge is what an item's block says once the planner's reading is added: a key the block
// already holds stays as a person wrote it, and the planner fills the rest. Labels are never
// touched, so no proposal can change which human gate an item is under.
func Merge(have lane.Spec, s Shape) lane.Spec {
	if have.Type == "" {
		have.Type = s.Spec.Type
	}
	if len(have.Paths) == 0 {
		have.Paths = s.Spec.Paths
	}
	if have.DoneWhen == "" {
		have.DoneWhen = s.Spec.DoneWhen
	}
	if len(have.DependsOn) == 0 {
		have.DependsOn = s.Spec.DependsOn
	}
	if len(have.ConflictsWith) == 0 {
		have.ConflictsWith = s.Spec.ConflictsWith
	}
	if have.ModelClass == "" {
		have.ModelClass = s.Spec.ModelClass
	}
	return have
}

// Validate checks a proposal against the board and returns the plan it asks for, or every
// reason it cannot be had. It is pure: it reads, it never writes, and it is all or nothing,
// because a model that gets one id wrong cannot be trusted on the rest. It rejects:
//
//   - an item that is not in the queue, or is named twice;
//   - shaping an Inbox item that is under a human gate (it stays in Inbox for a person to
//     move), and any field that is not in the schema (see Decode);
//   - a size the board does not offer, a type that is not a commit type, no paths, a path
//     that is not a plain repository-relative one, a path that is not in the repository at
//     project.base (it must exist there, or be a new file whose directory does; a trailing
//     slash says a directory, which must exist), no done-when check;
//   - a dependency or conflict that is not a live board item, is the item itself, or is
//     listed twice; a dependency cycle; an order that puts an item before what it needs;
//   - an order that is not exactly the Ready items plus the Inbox items being shaped;
//   - a split with fewer than two parts, a question with no text, and an item that is both
//     shaped and held.
//
// A split is only reported: nothing here or in Apply creates an item.
func Validate(in Input, p Proposal) (Plan, error) {
	var bad []string
	fail := func(f string, a ...any) { bad = append(bad, fmt.Sprintf(f, a...)) }

	queue := map[string]board.Item{}
	for _, it := range in.Queue() {
		queue[it.ID] = it
	}
	live := map[string]board.Item{}
	for _, it := range in.Items {
		if it.Status != board.Done && it.Kind != board.KindRedacted {
			live[it.ID] = it
		}
	}
	for name, n := range map[string]int{"order": len(p.Order), "items": len(p.Items), "splits": len(p.Splits), "questions": len(p.Questions)} {
		if n > maxListed {
			fail("%s has %d entries, at most %d", name, n, maxListed)
		}
	}
	if len(bad) > 0 {
		return Plan{}, &ValidationError{bad}
	}

	var plan Plan
	shaped := map[string]bool{}
	for i, s := range p.Items {
		at := fmt.Sprintf("items[%d] (%s)", i, s.ID)
		it, ok := queue[s.ID]
		switch {
		case !ok:
			fail("%s: not an Inbox or Ready item on the board", at)
			continue
		case shaped[s.ID]:
			fail("%s: shaped twice", at)
			continue
		}
		shaped[s.ID] = true
		if it.Status == board.Inbox {
			if g := lane.Gated(it, in.Gates); g != "" {
				fail("%s: would move a human-gated item (%s) out of Inbox; a person moves it", at, g)
			}
		}
		sh := Shape{ID: s.ID, Spec: lane.Spec{Type: s.Type, DoneWhen: strings.TrimSpace(s.DoneWhen)}}
		if len(in.Sizes) > 0 {
			if size, ok := canonical(in.Sizes, s.Size); ok {
				sh.Size = size
			} else {
				fail("%s: size %q is not one of %s", at, s.Size, strings.Join(in.Sizes, ", "))
			}
		}
		if !slices.Contains(commitmsg.Types, s.Type) {
			fail("%s: type %q is not one of %s", at, s.Type, strings.Join(commitmsg.Types, ", "))
		}
		if sh.Spec.DoneWhen == "" || len(sh.Spec.DoneWhen) > 1000 {
			fail("%s: done_when must be a check of 1 to 1000 bytes", at)
		}
		if len(s.Paths) == 0 {
			fail("%s: no paths; an item with none would overlap every lane", at)
		}
		if in.Tree == nil && len(s.Paths) > 0 {
			// A path that cannot be shown to exist is wrong: a guess at a directory the
			// repository does not have would weaken the overlap check between two lanes.
			fail("%s: the repository at project.base could not be read, so its paths cannot be checked", at)
		}
		seen := map[string]bool{}
		for j, path := range s.Paths {
			c, err := lane.CleanPath(path)
			switch {
			case err != nil:
				fail("%s: paths[%d]: %v", at, j, err)
			case seen[c]:
				fail("%s: paths[%d]: %q is listed twice", at, j, path)
			default:
				seen[c] = true
				if why := in.Tree.check(path, c); in.Tree != nil && why != "" {
					fail("%s: paths[%d]: %s", at, j, why)
					continue
				}
				sh.Spec.Paths = append(sh.Spec.Paths, c)
			}
		}
		sh.Spec.DependsOn = refs(s.DependsOn, "depends_on", at, s.ID, live, fail)
		sh.Spec.ConflictsWith = refs(s.ConflictsWith, "conflicts_with", at, s.ID, live, fail)
		if strings.TrimSpace(s.ModelClass) != "" {
			var have lane.Spec
			if spec, _, err := lane.ParseSpec(it.Body); err == nil {
				have = spec
			}
			merged := Merge(have, sh)
			size := sh.Size
			if size == "" {
				size = it.Size
			}
			typ := merged.Type
			if typ == "" {
				typ = lane.TypeOf(it.Title, merged)
			}
			canon, err := lane.CheckProposedModelClass(lane.RouteInput{
				Size:       size,
				Type:       typ,
				ItemClass:  merged.Class,
				Paths:      merged.Paths,
				Codeowners: in.Codeowners,
				RepoFiles:  in.Tree.Files(),
			}, s.ModelClass)
			if err != nil {
				fail("%s: model_class: %v", at, err)
			} else {
				sh.Spec.ModelClass = canon
			}
		}
		plan.Shapes = append(plan.Shapes, sh)
	}

	held := map[string]bool{}
	hold := func(at, id string) bool {
		switch _, ok := queue[id]; {
		case !ok:
			fail("%s: not an Inbox or Ready item on the board", at)
		case shaped[id]:
			fail("%s: the item is also shaped; propose one or the other", at)
		case held[id]:
			fail("%s: the item is held twice", at)
		default:
			held[id] = true
			return true
		}
		return false
	}
	for i, s := range p.Splits {
		at := fmt.Sprintf("splits[%d] (%s)", i, s.ID)
		if !hold(at, s.ID) {
			continue
		}
		if strings.TrimSpace(s.Reason) == "" || len(s.Parts) < 2 || len(s.Parts) > maxSplitLen {
			fail("%s: a split needs a reason and 2 to %d parts", at, maxSplitLen)
			continue
		}
		for j, part := range s.Parts {
			if strings.TrimSpace(part.Title) == "" || len(part.Title)+len(part.Summary) > maxText {
				fail("%s: parts[%d] needs a title and a summary of reasonable length", at, j)
			}
		}
		plan.Holds = append(plan.Holds, Hold{ID: s.ID, Kind: "split", Reason: clip(s.Reason), Parts: s.Parts})
	}
	for i, q := range p.Questions {
		at := fmt.Sprintf("questions[%d] (%s)", i, q.ID)
		if !hold(at, q.ID) {
			continue
		}
		if strings.TrimSpace(q.Question) == "" || len(q.Question) > maxText {
			fail("%s: a question needs text of 1 to %d bytes", at, maxText)
			continue
		}
		plan.Holds = append(plan.Holds, Hold{ID: q.ID, Kind: "question", Reason: clip(q.Question), Question: q.Question})
	}

	// The order is exactly the Ready queue as it will stand: today's Ready items and the
	// Inbox items being made Ready.
	want := map[string]bool{}
	for id, it := range queue {
		if it.Status == board.Ready || (shaped[id] && it.Status == board.Inbox) {
			want[id] = true
		}
	}
	pos := map[string]int{}
	for i, id := range p.Order {
		switch {
		case !want[id] && queue[id].ID == "":
			fail("order[%d]: %q is not an Inbox or Ready item on the board", i, id)
		case !want[id]:
			fail("order[%d]: %q is not Ready and is not being shaped, so it cannot be in the Ready queue", i, id)
		default:
			if _, dup := pos[id]; dup {
				fail("order[%d]: %q is listed twice", i, id)
			}
			pos[id] = i
		}
	}
	for _, id := range sortedKeys(want) {
		if _, ok := pos[id]; !ok {
			fail("order lacks %s, which is or will be Ready", id)
		}
	}
	plan.Order = p.Order

	// Dependencies, as the blocks will say them once merged.
	deps := map[string][]string{}
	for id, it := range live {
		if spec, _, err := lane.ParseSpec(it.Body); err == nil {
			deps[id] = spec.DependsOn
		}
	}
	for _, sh := range plan.Shapes {
		var have lane.Spec
		if spec, _, err := lane.ParseSpec(queue[sh.ID].Body); err == nil {
			have = spec
		}
		deps[sh.ID] = Merge(have, sh).DependsOn
	}
	if cyc := lane.Cycle(deps); cyc != nil {
		fail("dependencies form a cycle: %s", strings.Join(cyc, " -> "))
	}
	for _, id := range p.Order {
		for _, d := range deps[id] {
			if pd, both := pos[d]; both && pd > pos[id] {
				fail("order puts %s before %s, which it depends on", id, d)
			}
		}
	}

	if len(bad) > 0 {
		return Plan{}, &ValidationError{bad}
	}
	plan.Source = "planner"
	if plan.Shapes == nil {
		plan.Shapes = []Shape{}
	}
	if plan.Holds == nil {
		plan.Holds = []Hold{}
	}
	if plan.Order == nil {
		plan.Order = []string{}
	}
	return plan, nil
}

// refs checks a list of item references: live items on the board, not the item itself, each
// once.
func refs(ids []string, key, at, self string, live map[string]board.Item, fail func(string, ...any)) []string {
	seen := map[string]bool{}
	var out []string
	for j, id := range ids {
		switch _, ok := live[id]; {
		case id == self:
			fail("%s: %s[%d]: an item cannot name itself", at, key, j)
		case !ok:
			fail("%s: %s[%d]: %q is not a live item on the board", at, key, j, id)
		case seen[id]:
			fail("%s: %s[%d]: %q is listed twice", at, key, j, id)
		default:
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func canonical(sizes []string, s string) (string, bool) {
	for _, z := range sizes {
		if strings.EqualFold(z, strings.TrimSpace(s)) {
			return z, true
		}
	}
	return "", false
}

func sortedKeys(m map[string]bool) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}
