package changes

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// Env is what a change set is checked against: the board as it is now, and what its fields
// accept.
type Env struct {
	Items []board.Item // the whole board
	Gates []string     // the adapter's gates.human
	// HasPriority says the board has a Priority field; Priorities lists its options, or is
	// nil when any value goes (a text or number field).
	HasPriority bool
	Priorities  []string
	// Sizes lists the values of the Size field; nil when the board has none.
	Sizes []string
	// Resume, when set, builds the plan for a set that an earlier apply only partly wrote.
	Resume *Resume
}

// Resume is what an apply that stopped had already done. An act that is in effect on the
// board counts as done (a block that exists, a status that is already Ready), not as a
// refusal, and an item the set adds that the board already made is not made again.
type Resume struct {
	// IDs is the ID the board gave each new item of the set, by its name (its key, or "~1",
	// "~2" for one without), as far as the earlier apply got.
	IDs map[string]string
}

// Link is a line a change adds to an item's body, to say how it is tied to others.
type Link struct {
	Label string   // "Split into" or "Split from"
	Refs  []string // names of targets
}

// Target is an item as a change set leaves it. An item the set adds has no ID and a name;
// an item that is on the board keeps its ID, and Before is what it holds now.
type Target struct {
	Name     string // the key of a new item, else its ID
	New      bool
	Before   board.Item
	Title    string
	Text     string    // the body as written, with any hyperion block it holds
	Spec     lane.Spec // what the item's block will say
	Links    []Link
	Priority string
	Size     string
	Status   string
	// Said is the operator's word for a promotion to Ready.
	Said string
	// Closed says the item is closed by a split, which moves it to Done.
	Closed bool
	// ID is the ID of a new item that an earlier apply already made; the item is then on the
	// board and Before holds it.
	ID      string
	touched bool // an act of the set changes the item (as against one it only names)
}

// Plan is a change set that passed every check: the items it changes, and what to tell the
// operator besides.
type Plan struct {
	Targets  []*Target // new items first, in the order the set added them, then the others
	Warnings []string
	titles   map[string]string // the title of each item on the board, by ID
}

type builder struct {
	env     Env
	byID    map[string]board.Item
	st      map[string]*Target // by name
	order   []string           // names, in the order targets first appeared
	problem []string
	at      string
	fresh   int
	// allowDone lets editable take a Done item: the original of a split that closes it, on
	// a resume that finds it closed already.
	allowDone bool
}

func (b *builder) resuming() bool { return b.env.Resume != nil }

// Build checks a change set against the board and returns what it would change. Any one
// problem refuses the whole set: the error is a *Problems naming every one.
func Build(env Env, set Set) (*Plan, error) {
	b := &builder{env: env, byID: map[string]board.Item{}, st: map[string]*Target{}}
	for _, it := range env.Items {
		b.byID[it.ID] = it
	}
	for i, c := range set.Changes {
		b.at = fmt.Sprintf("changes[%d] (%s)", i, c.Op)
		switch c.Op {
		case OpAdd:
			b.add(c)
		case OpEdit:
			b.edit(c)
		case OpSplit:
			b.split(c)
		case OpBlock:
			b.block(c)
		case OpUnblock:
			b.unblock(c)
		case OpPromote:
			b.promote(c)
		}
	}
	b.at = "the set"
	p := &Plan{titles: map[string]string{}}
	for _, it := range env.Items {
		p.titles[it.ID] = it.Title
	}
	b.finish(p)
	if len(b.problem) > 0 {
		return nil, &Problems{b.problem}
	}
	return p, nil
}

func (b *builder) fail(format string, args ...any) {
	b.problem = append(b.problem, b.at+": "+fmt.Sprintf(format, args...))
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// target returns the target of an item the set has touched, or makes one of an item on the
// board.
func (b *builder) target(it board.Item) *Target {
	if t, ok := b.st[it.ID]; ok {
		return t
	}
	t := &Target{Name: it.ID, Before: it, Title: it.Title, Text: it.Body, Priority: it.Priority, Size: it.Size, Status: it.Status}
	if spec, _, err := lane.ParseSpec(it.Body); err == nil {
		t.Spec = spec
	}
	b.st[it.ID] = t
	b.order = append(b.order, it.ID)
	return t
}

// resolve finds the target a reference names: the key of an item the set added, else an item
// on the board.
func (b *builder) resolve(ref, what string) *Target {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		b.fail("%s: no item given", what)
		return nil
	}
	if keyPat.MatchString(ref) {
		if t, ok := b.st[ref]; ok && t.New {
			return t
		}
		b.fail("%s: %q is not the key of an item added earlier in this set", what, ref)
		return nil
	}
	it, err := board.Find(b.env.Items, ref)
	if err != nil {
		b.fail("%s: %v", what, err)
		return nil
	}
	if it.Kind == board.KindRedacted {
		b.fail("%s: %s is an item the token may not see", what, it.ID)
		return nil
	}
	return b.target(it)
}

// editable resolves the item an act changes: a new item, or a draft or issue in Inbox or
// Ready that no lane holds.
func (b *builder) editable(ref, what string) *Target {
	t := b.resolve(ref, what)
	switch {
	case t == nil:
	case t.New:
		return t
	case t.Before.Kind != board.KindDraft && t.Before.Kind != board.KindIssue:
		b.fail("%s: %s is a %s; only a draft or an issue is shaped here", what, t.Name, t.Before.Kind)
	case t.Before.Lane != "":
		b.fail("%s: %s is in lane %s; a running item is not changed from the board", what, t.Name, t.Before.Lane)
	case t.Status != board.Inbox && t.Status != board.Ready && !(b.allowDone && t.Status == board.Done):
		b.fail("%s: %s is %s; only an Inbox or Ready item is changed", what, t.Name, t.Status)
	default:
		t.touched = true
		return t
	}
	return nil
}

// newTarget adds the item a part says to the set.
func (b *builder) newTarget(p Part, parent *Target) *Target {
	name := p.Key
	if name == "" {
		b.fresh++
		name = fmt.Sprintf("~%d", b.fresh)
	} else if !keyPat.MatchString(name) {
		b.fail("key %q must be lowercase letters, digits and '-', starting with a letter, at most 32", name)
		return nil
	} else if _, dup := b.st[name]; dup {
		b.fail("key %q is used twice", name)
		return nil
	}
	t := &Target{Name: name, New: true, Status: board.Inbox}
	if !b.title(t, p.Title) || !b.body(t, p.Body) {
		return nil
	}
	if p.Priority == "" && parent != nil {
		t.Priority = parent.Priority
	}
	if p.Priority != "" && !b.priority(t, p.Priority) {
		return nil
	}
	if p.Size != "" && !b.size(t, p.Size) {
		return nil
	}
	if id, ok := b.env.Resume.id(name); ok {
		it, onBoard := b.byID[id]
		if !onBoard {
			b.fail("%s: the resume file says the board made %s for %q, but the board does not list it (yet); try again in a moment", name, id, p.Title)
			return nil
		}
		t.ID, t.Before = id, it
	}
	b.st[name] = t
	b.order = append(b.order, name)
	return t
}

func (r *Resume) id(name string) (string, bool) {
	if r == nil {
		return "", false
	}
	id, ok := r.IDs[name]
	return id, ok && id != ""
}

// exists says the item is on the board, as one that was there before or as a new one that an
// earlier apply made.
func (t *Target) exists() bool { return !t.New || t.ID != "" }

func (b *builder) title(t *Target, s string) bool {
	s = strings.TrimSpace(s)
	switch {
	case s == "":
		b.fail("a title is needed")
	case strings.ContainsAny(s, "\r\n"):
		b.fail("title %q: a title is one line", oneLine(s))
	case len(s) > board.MaxTitle:
		b.fail("title %q: at most %d bytes", clip(s), board.MaxTitle)
	default:
		t.Title = s
		return true
	}
	return false
}

// body sets the text of a target. A hyperion block in it is read; with none, the block the
// item holds stays.
func (b *builder) body(t *Target, s string) bool {
	if len(s) > board.MaxBody {
		b.fail("%s: a body is at most %d bytes, this one is %d", t.Name, board.MaxBody, len(s))
		return false
	}
	spec, found, err := lane.ParseSpec(s)
	if err != nil {
		b.fail("%s: %v", t.Name, err)
		return false
	}
	t.Text = s
	if found {
		t.Spec = spec
	}
	return true
}

func (b *builder) priority(t *Target, s string) bool {
	s = strings.TrimSpace(s)
	switch {
	case !b.env.HasPriority:
		b.fail("%s: the board has no Priority field", t.Name)
		return false
	case s == "" || strings.ContainsAny(s, "\r\n"):
		b.fail("%s: a priority is a value on one line", t.Name)
		return false
	case b.env.Priorities != nil:
		c, ok := canonical(b.env.Priorities, s)
		if !ok {
			b.fail("%s: priority %q is not one of %s", t.Name, s, strings.Join(b.env.Priorities, ", "))
			return false
		}
		s = c
	}
	t.Priority = s
	return true
}

func (b *builder) size(t *Target, s string) bool {
	if b.env.Sizes == nil {
		b.fail("%s: the board has no Size field", t.Name)
		return false
	}
	c, ok := canonical(b.env.Sizes, s)
	if !ok {
		b.fail("%s: size %q is not one of %s", t.Name, s, strings.Join(b.env.Sizes, ", "))
		return false
	}
	t.Size = c
	return true
}

func canonical(values []string, s string) (string, bool) {
	for _, v := range values {
		if strings.EqualFold(v, strings.TrimSpace(s)) {
			return v, true
		}
	}
	return "", false
}

func (b *builder) add(c Change) {
	p := Part{Key: c.Key}
	if c.Title != nil {
		p.Title = *c.Title
	}
	if c.Body != nil {
		p.Body = *c.Body
	}
	if c.Priority != nil {
		p.Priority = *c.Priority
		if strings.TrimSpace(p.Priority) == "" {
			b.fail("a priority is a value")
			return
		}
	}
	if c.Size != nil {
		p.Size = *c.Size
		if strings.TrimSpace(p.Size) == "" {
			b.fail("a size is a value")
			return
		}
	}
	b.newTarget(p, nil)
}

func (b *builder) edit(c Change) {
	t := b.editable(c.Item, "item")
	if t == nil {
		return
	}
	if c.Title == nil && c.Body == nil && c.Priority == nil && c.Size == nil {
		b.fail("an edit changes at least one of title, body, priority and size")
		return
	}
	if c.Title != nil {
		b.title(t, *c.Title)
	}
	if c.Body != nil {
		b.body(t, *c.Body)
	}
	if c.Priority != nil {
		b.priority(t, *c.Priority)
	}
	if c.Size != nil {
		b.size(t, *c.Size)
	}
}

func (b *builder) split(c Change) {
	b.allowDone = b.resuming() && c.Close
	t := b.editable(c.Item, "item")
	b.allowDone = false
	if t == nil {
		return
	}
	if len(c.Parts) < 2 || len(c.Parts) > MaxParts {
		b.fail("a split has 2 to %d parts, this one has %d", MaxParts, len(c.Parts))
		return
	}
	var names []string
	for _, p := range c.Parts {
		n := b.newTarget(p, t)
		if n == nil {
			return
		}
		n.Links = append(n.Links, Link{"Split from", []string{t.Name}})
		names = append(names, n.Name)
	}
	t.Links = append(t.Links, Link{"Split into", names})
	if c.Close {
		t.Status, t.Closed = board.Done, true
	} else {
		// The original stays as the parent: it waits for its parts.
		t.Spec.DependsOn = append(append([]string(nil), t.Spec.DependsOn...), names...)
	}
}

func (b *builder) block(c Change) {
	t := b.editable(c.Item, "item")
	by := b.resolve(c.By, "by")
	if t == nil || by == nil {
		return
	}
	switch {
	case t == by:
		b.fail("%s cannot wait on itself", t.Name)
	case by.Status == board.Done:
		b.fail("%s is already Done; it cannot block anything", by.Name)
	case slices.Contains(t.Spec.DependsOn, by.Name):
		if !b.resuming() { // on a resume the block is already in effect
			b.fail("%s already waits on %s", t.Name, by.Name)
		}
	default:
		t.Spec.DependsOn = append(append([]string(nil), t.Spec.DependsOn...), by.Name)
	}
}

func (b *builder) unblock(c Change) {
	t := b.editable(c.Item, "item")
	if t == nil {
		return
	}
	by := strings.TrimSpace(c.By)
	if keyPat.MatchString(by) || strings.TrimSpace(by) == "" {
		if u := b.resolve(by, "by"); u != nil {
			by = u.Name
		} else {
			return
		}
	} else if it, err := board.Find(b.env.Items, by); err == nil {
		by = it.ID
	} // else the text itself: a blocker that has left the board is still listed in the block
	i := slices.Index(t.Spec.DependsOn, by)
	if i < 0 {
		if !b.resuming() { // on a resume the block is already gone
			b.fail("%s does not wait on %q", t.Name, c.By)
		}
		return
	}
	t.Spec.DependsOn = slices.Delete(slices.Clone(t.Spec.DependsOn), i, i+1)
}

func (b *builder) promote(c Change) {
	t := b.editable(c.Item, "item")
	if t == nil {
		return
	}
	said := strings.TrimSpace(c.Said)
	switch {
	case said == "":
		b.fail("%s: a promotion to Ready needs `said`, the operator's own words", t.Name)
	case len(said) > MaxSaid:
		b.fail("%s: `said` is at most %d bytes", t.Name, MaxSaid)
	case t.Status == board.Ready && b.resuming():
		// Already Ready: the promotion is in effect.
	case t.Status != board.Inbox:
		b.fail("%s is %s; only an Inbox item is promoted", t.Name, t.Status)
	default:
		// Whether a human gate holds the item is judged in finish, on the body it will have.
		t.Status, t.Said = board.Ready, said
	}
}

// item is the target as a board item, for the checks that read an item's labels and block.
func (t *Target) item() board.Item {
	it := t.Before
	it.Body = t.Text
	return it
}

// finish checks what only the whole set shows: blocks that form a cycle, a blocker that is
// missing or Done, a title that matches an open item, and the bodies as they will be written.
func (b *builder) finish(p *Plan) {
	deps := map[string][]string{}
	for _, it := range b.env.Items {
		if spec, _, err := lane.ParseSpec(it.Body); err == nil && len(spec.DependsOn) > 0 {
			deps[it.ID] = spec.DependsOn
		}
	}
	for _, n := range b.order {
		deps[n] = b.st[n].Spec.DependsOn
	}
	// A block this set adds names an item that exists and is not Done.
	for _, n := range b.order {
		t := b.st[n]
		for _, d := range t.Spec.DependsOn {
			if t.has(d) {
				continue
			}
			if u, ok := b.st[d]; ok {
				if u.Status == board.Done {
					b.fail("%s: blocker %s is already Done", t.Name, d)
				}
				continue
			}
			switch u, onBoard := b.byID[d]; {
			case !onBoard:
				b.fail("%s: blocker %q is not on the board", t.Name, d)
			case u.Status == board.Done:
				b.fail("%s: blocker %s is already Done", t.Name, lane.Describe(u))
			}
		}
	}
	if cyc := lane.Cycle(deps); cyc != nil {
		b.fail("the blocks form a cycle: %s", strings.Join(b.titles(cyc), " -> "))
	}
	for _, n := range b.order {
		t := b.st[n]
		if t.changed() {
			p.Targets = append(p.Targets, t)
		}
	}
	slices.SortStableFunc(p.Targets, func(x, y *Target) int {
		switch {
		case x.New && !y.New:
			return -1
		case !x.New && y.New:
			return 1
		}
		return 0
	})
	if len(p.Targets) == 0 && len(b.problem) == 0 && !b.resuming() {
		b.fail("the change set changes nothing")
	}
	for _, t := range p.Targets {
		body, err := t.render(p.preview, false)
		if err != nil {
			b.fail("%s: %v", t.Name, err)
			continue
		}
		b.gates(t, body)
		b.readyContract(t, body)
	}
	p.Warnings = b.duplicates(p.Targets)
}

// gates checks the human gates (labels, on the issue or in the block) on the item before the
// set and as the set leaves it. A body is a channel for labels, so no act may open a gate or
// close one, and an item a gate holds, before or after, is never promoted: whatever the order
// of the acts in the set.
func (b *builder) gates(t *Target, body string) {
	after := t.item()
	after.Body = body
	was, now := lane.Gated(t.Before, b.env.Gates), lane.Gated(after, b.env.Gates)
	if !t.New && !strings.HasPrefix(was, "(") && (was == "") != (now == "") {
		b.fail("%s: the new body would change the item's human gate (%q -> %q); a person does that", t.Name, was, now)
	}
	if t.Said != "" && (was != "" || now != "") {
		g := was
		if g == "" {
			g = now
		}
		b.fail("%s is under the human gate %q; a person moves it out of Inbox", t.Name, g)
	}
}

// readyContract checks that any item promoted to Ready satisfies the Ready contract
// (docs/plan.md, "The Ready contract"): acceptance criteria, predicted paths, a done-when
// check, a Size and a class, judged on the item as the set leaves it.
func (b *builder) readyContract(t *Target, body string) {
	if t.Said == "" {
		return
	}
	spec, _, err := lane.ParseSpec(body)
	if err != nil {
		b.fail("%s: %v", t.Name, err)
		return
	}
	if q := strings.TrimSpace(spec.Ruling); q != "" {
		b.fail("%s cannot be promoted to Ready: open ruling: %s", t.Name, clip(q))
	}
	if err := lane.CheckReadyContract(spec, t.Size); err != nil {
		b.fail("%s cannot be promoted to Ready: %v", t.Name, err)
	}
}

// titles names each item of a path of IDs by its title.
func (b *builder) titles(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = n
		if t, ok := b.st[n]; ok && t.Title != "" {
			out[i] = n + " (" + clip(t.Title) + ")"
		} else if it, ok := b.byID[n]; ok {
			out[i] = lane.Describe(it)
		}
	}
	return out
}

// has says the item's block already named d before the set.
func (t *Target) has(d string) bool {
	if t.New {
		return false
	}
	spec, _, err := lane.ParseSpec(t.Before.Body)
	return err == nil && slices.Contains(spec.DependsOn, d)
}

// changed says the set changes the item. A new item is always listed, even one an earlier
// apply made, so the items that name it can find its ID.
func (t *Target) changed() bool {
	if t.New {
		return true
	}
	if !t.touched {
		return false
	}
	b := t.Before
	if t.Title != b.Title || t.Priority != b.Priority || t.Size != b.Size || t.Status != b.Status {
		return true
	}
	body, err := t.render(func(ref string) (string, string, bool) { return ref, "", true }, true)
	return err != nil || len(t.Links) > 0 || body != b.Body
}

// render is the body the item will have: its text, its block with the blocks the set made,
// and the lines that link it to its split. name says, for a name in a block or a link, the ID
// and title of the item it stands for, and whether it is known yet; with partial set, what
// is not known yet is left out, as it is while the new items are still being made.
func (t *Target) render(name func(string) (id, title string, ok bool), partial bool) (string, error) {
	spec := t.Spec
	var deps []string
	for _, d := range spec.DependsOn {
		id, _, ok := name(d)
		switch {
		case ok:
			if !slices.Contains(deps, id) { // a resume names a blocker by its key and by its ID
				deps = append(deps, id)
			}
		case !partial:
			return "", fmt.Errorf("blocker %q is not known", d)
		}
	}
	spec.DependsOn = deps
	body := t.Text
	if have, _, err := lane.ParseSpec(body); err != nil {
		return "", err
	} else if !reflect.DeepEqual(normSpec(have), normSpec(spec)) {
		var err error
		if body, err = lane.SetSpec(body, spec); err != nil {
			return "", err
		}
	}
	for _, l := range t.Links {
		var refs []string
		for _, r := range l.Refs {
			if id, title, ok := name(r); ok {
				refs = append(refs, strings.TrimSpace(id+" "+quote(title)))
			}
		}
		line := l.Label + ": " + strings.Join(refs, ", ")
		// The line may be there already, from an apply that stopped after it wrote the body.
		if len(refs) > 0 && !strings.Contains(body, "\n"+line+"\n") && !strings.HasPrefix(body, line+"\n") {
			body = strings.TrimRight(body, "\n") + "\n\n" + line + "\n"
		}
	}
	if len(body) > board.MaxBody {
		return "", fmt.Errorf("the body would be %d bytes, at most %d", len(body), board.MaxBody)
	}
	return body, nil
}

func quote(title string) string {
	if title == "" {
		return ""
	}
	return "(" + clip(title) + ")"
}

func normSpec(s lane.Spec) lane.Spec {
	for _, l := range []*[]string{&s.Acceptance, &s.Paths, &s.Labels, &s.DependsOn, &s.ConflictsWith} {
		if len(*l) == 0 {
			*l = nil
		}
	}
	return s
}

func clip(s string) string {
	s = oneLine(s)
	if len(s) > 80 {
		s = s[:80] + "..."
	}
	return s
}
