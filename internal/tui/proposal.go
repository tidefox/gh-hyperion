package tui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// A proposal of the conductor's, as its card says it (docs/ui-design.md, "Conductor"): what
// each change does in words, and the exact command a yes runs. talk.go has the keys.

// cardState is where a proposal's card stands.
type cardState int

const (
	cardOpen cardState = iota // waits for a yes
	cardChecking
	cardApplying
	cardApplied
	cardFailed
	cardDropped
	cardReplaced
)

// slice is one item a change set adds or changes, as it will be.
type slice struct {
	ref                     string // the item's reference in the set; "" for one the set adds
	key                     string // the name the set's other changes use for it
	num                     string // its number on the board
	title, priority, size   string
	class, doneWhen         string
	files, after            []string
	words                   string // what a promotion records as the operator's own
	edited, promoted, split bool
	changes                 [][2]string // what else changes in an item on the board, each with its name
}

type proposal struct {
	p      TalkProposal
	slices []slice
	more   []string // the lines of the diff that the slices do not say
	state  cardState
	out    string          // the command's answer, or why nothing ran
	known  map[string]bool // the items there were when it was applied
}

// numOf is an item's reference as it is said: #41 for acme/widgets#41.
func numOf(ref string) string { return clean(ref[max(0, strings.LastIndex(ref, "#")):]) }

// slicesOf reads a change set into the slices a card shows, in the order they can be worked.
// The set passed `hyp board apply`; with none that can be read here the card has its diff.
func (m Model) slicesOf(set []byte) []slice {
	type part struct{ Key, Title, Body, Priority, Size *string }
	var s struct {
		Changes []struct {
			Op, Item, By, Said string
			Close              bool
			Parts              []part
			part
		}
	}
	if json.Unmarshal(set, &s) != nil {
		return nil
	}
	var out []slice
	// said is a field the change sets, "" for one it does not name.
	said := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	spec := func(sl *slice, body string) {
		if spec, _, err := lane.ParseSpec(body); err == nil {
			sl.class, sl.files, sl.doneWhen = spec.Class, spec.Paths, orElse(spec.DoneWhen, strings.Join(spec.Acceptance, "; "))
			sl.after = append(sl.after, spec.DependsOn...)
		}
	}
	add := func(p part) string {
		sl := slice{key: said(p.Key), title: said(p.Title), priority: said(p.Priority), size: said(p.Size)}
		if sl.key == "" { // no other change can name it, but a split counts its parts
			sl.key = "new " + strconv.Itoa(len(out))
		}
		spec(&sl, said(p.Body))
		out = append(out, sl)
		return sl.key
	}
	// named is the slice a change means: by its key, or by the item's reference.
	named := func(ref string) *slice {
		if i := slices.IndexFunc(out, func(sl slice) bool { return ref != "" && (sl.key == ref || sl.ref == ref) }); i >= 0 {
			return &out[i]
		}
		sl := slice{ref: ref, key: ref, title: ref}
		if it, ok := m.itemNamed(ref); ok {
			sl.title, sl.priority, sl.size = it.Title, it.Priority, it.Size
			if strings.Contains(it.Ref, "#") {
				sl.num = numOf(it.Ref)
			}
			if c := it.Contract; c != nil {
				sl.files, sl.doneWhen = c.Paths, orElse(c.DoneWhen, strings.Join(c.Acceptance, "; "))
			}
		}
		out = append(out, sl)
		return &out[len(out)-1]
	}
	change := func(sl *slice, name, was, now string) {
		if was != "" && was != now {
			now = was + " to " + now
		}
		sl.edited, sl.changes = true, append(sl.changes, [2]string{name, now})
	}
	splits := map[string][]string{} // an item's key to its parts'
	for _, c := range s.Changes {
		switch c.Op {
		case "add":
			add(c.part)
		case "split":
			key := named(c.Item).key
			for _, p := range c.Parts {
				splits[key] = append(splits[key], add(p))
			}
			sl := named(c.Item)
			sl.split = true
			if c.Close {
				sl.changes = append(sl.changes, [2]string{"Moves to", "Done"})
			}
		case "edit":
			sl := named(c.Item)
			if c.Title != nil {
				change(sl, "Renamed", "", "from "+sl.title)
				sl.title = *c.Title
			}
			if c.Priority != nil {
				change(sl, "Priority", sl.priority, *c.Priority)
				sl.priority = *c.Priority
			}
			if c.Size != nil {
				change(sl, "Size", sl.size, *c.Size)
				sl.size = *c.Size
			}
			if c.Body != nil {
				change(sl, "Text", "", "rewritten")
				sl.after = nil
				spec(sl, *c.Body)
			}
		case "promote":
			sl := named(c.Item)
			sl.promoted, sl.words = true, c.Said
		}
	}
	// Last, since an edit's text may come after the block that changes it.
	for _, c := range s.Changes {
		switch c.Op {
		case "block":
			sl := named(c.Item)
			sl.after, sl.edited = append(sl.after, c.By), true
		case "unblock":
			change(named(c.Item), "Freed from", "", m.refName(c.By))
		}
	}
	some := slices.ContainsFunc(out, func(sl slice) bool { return sl.promoted })
	for i := range out {
		switch sl := &out[i]; {
		case sl.ref != "" && sl.promoted:
			sl.changes = append(sl.changes, [2]string{"Moves to", "Ready"})
		case sl.ref == "" && !sl.promoted && some:
			sl.changes = append(sl.changes, [2]string{"Stays in", "Inbox"})
		}
		if sl := &out[i]; sl.promoted && sl.words != "" {
			sl.changes = append(sl.changes, [2]string{"You say", strconv.Quote(clean(sl.words))})
		}
	}
	out = ordered(out)
	at := func(ref string) string {
		if i := slices.IndexFunc(out, func(s slice) bool { return ref != "" && (s.key == ref || s.ref == ref) }); i >= 0 {
			return "slice " + strconv.Itoa(i+1)
		}
		return m.refName(ref)
	}
	names := func(refs []string) []string {
		var ns []string
		for _, r := range refs {
			if n := at(r); !slices.Contains(ns, n) {
				ns = append(ns, n)
			}
		}
		return ns
	}
	for i := range out {
		out[i].after = names(out[i].after)
		if parts := names(splits[out[i].key]); len(parts) > 0 {
			out[i].changes = append([][2]string{{"Splits into", strings.Join(parts, ", ")}}, out[i].changes...)
		}
	}
	return out
}

// The lines of a diff (internal/changes, Diff) that a card's slices say already.
var saidBySlices = []string{"+ add ", "~ edit ", "    title: ", "    priority: ", "    size: ", "    body: ",
	"    waits on: + ", "    split into: ", "    split from: ", "! "}

// tellRest reads the diff for what the change set brings about and the slices do not say. A
// dependency that goes with a rewritten text is told of its slice; any other line is kept as it
// is, so that nothing is written that the card is silent about.
func (m Model) tellRest(c *proposal) {
	if len(c.slices) == 0 {
		return // the card shows the whole diff
	}
	var of *slice
	head := ""
	for _, l := range strings.Split(strings.TrimRight(cleanOutput(c.p.Diff), "\n"), "\n") {
		if !strings.HasPrefix(l, " ") {
			of, head = nil, l
			if id, ok := strings.CutPrefix(l, "~ edit "); ok {
				id, _, _ = strings.Cut(id, " ")
				of = c.sliceOf(m, id)
			}
		}
		if by, ok := strings.CutPrefix(l, "    waits on: - "); ok && of != nil {
			id, _, _ := strings.Cut(by, " ")
			name := by
			if _, known := m.itemNamed(id); known {
				name = m.refName(id)
			}
			if freed := [2]string{"Freed from", name}; !slices.Contains(of.changes, freed) {
				of.edited, of.changes = true, append(of.changes, freed)
			}
			continue
		}
		moved := strings.HasPrefix(l, "    status: ") && (strings.Contains(l, " (the operator said: ") || strings.HasSuffix(l, " (closed by its split)"))
		if l == "" || moved || slices.ContainsFunc(saidBySlices, func(p string) bool { return strings.HasPrefix(l+" ", p) }) {
			continue
		}
		if head != "" && head != l && !slices.Contains(c.more, head) {
			c.more = append(c.more, head)
		}
		c.more = append(c.more, l)
	}
}

// sliceOf is the slice of the item on the board with the ID, nil when there is none.
func (c *proposal) sliceOf(m Model, id string) *slice {
	for i := range c.slices {
		s := &c.slices[i]
		if it, ok := m.itemNamed(s.ref); s.ref != "" && (s.ref == id || ok && it.ID == id) {
			return s
		}
	}
	return nil
}

// refName is how a card names an item that is not one of its slices.
func (m Model) refName(ref string) string {
	if it, ok := m.itemNamed(ref); ok {
		return orElse(numOf(it.Ref), clean(it.Title))
	}
	return clean(ref)
}

// ordered puts each slice after the ones it waits on, else as it came.
func ordered(in []slice) []slice {
	at := func(ref string) int {
		return slices.IndexFunc(in, func(s slice) bool { return ref != "" && (s.key == ref || s.ref == ref) })
	}
	var out []slice
	done := make([]bool, len(in))
	for len(out) < len(in) {
		next := -1
		for i, s := range in {
			if !done[i] && !slices.ContainsFunc(s.after, func(ref string) bool { j := at(ref); return j >= 0 && !done[j] }) {
				next = i
				break
			}
		}
		if next < 0 { // no order holds: keep what is left as it came
			next = slices.Index(done, false)
		}
		done[next] = true
		out = append(out, in[next])
	}
	return out
}

// itemNamed is the item on the board that a change set names by ID, #N or owner/name#N.
func (m Model) itemNamed(ref string) (view.Item, bool) {
	for _, g := range m.v.Groups {
		for _, it := range g.Items {
			if ref != "" && (it.ID == ref || it.Ref == ref || strings.HasPrefix(ref, "#") && strings.HasSuffix(it.Ref, ref)) {
				return it, true
			}
		}
	}
	return view.Item{}, false
}

// became is the item a slice of an applied card is now. A new one is known by its title among
// the items that were not there at the yes, so it is found once the foreman's next tick
// shows it.
func (m Model) became(c *proposal, s slice) (view.Item, bool) {
	if c.state != cardApplied {
		return view.Item{}, false
	}
	if s.ref != "" {
		return m.itemNamed(s.ref)
	}
	for _, g := range m.v.Groups {
		for _, it := range g.Items {
			if it.Title == s.title && !c.known[it.ID] {
				return it, true
			}
		}
	}
	return view.Item{}, false
}

// deed is one kind of change: what the yes is to, how a count of them reads before and after,
// and which slices it is of.
type deed struct {
	yes, todo, done string
	of              func(s slice) bool
}

var deeds = []deed{
	{"add", "to add", "added", func(s slice) bool { return s.ref == "" }},
	{"split", "to split", "split", func(s slice) bool { return s.split }},
	{"change", "to change", "changed", func(s slice) bool { return s.ref != "" && s.edited }},
	{"promote", "to promote", "promoted", func(s slice) bool { return s.promoted }},
}

// sums says what the whole set does: the words on its yes, and its counts.
func (c *proposal) sums() (yes, counts string) {
	var verbs, ns []string
	for _, d := range deeds {
		n := 0
		for _, s := range c.slices {
			if d.of(s) {
				n++
			}
		}
		if n == 0 {
			continue
		}
		words := d.todo
		if c.state == cardApplied {
			words = d.done
		}
		verbs, ns = append(verbs, d.yes), append(ns, fmt.Sprintf("%d %s", n, words))
	}
	switch len(verbs) {
	case 0:
		return "Apply it", ""
	case 1:
		yes = verbs[0]
	case 2:
		yes = verbs[0] + " and " + verbs[1]
	default:
		yes = "apply it all"
	}
	return strings.ToUpper(yes[:1]) + yes[1:], strings.Join(ns, ", ")
}

// labelCells is the room for the name of a slice's field.
const labelCells = 12

// cardLines is a card at w cells, and how many of its last lines must be on screen for a yes to
// count: the command and what is under it. The needs-you surface is only of a card that waits.
func (m Model) cardLines(c *proposal, latest bool, w int) (out []string, must int) {
	t := m.theme
	on := t.Colours.Raised
	if c.state == cardOpen {
		on = t.Colours.NeedsYouSurface
	}
	room := max(1, w-4)
	row := func(left, right []seg) { out = append(out, t.inset(w, 2, on, left, right)) }
	gap := func() { row(nil, nil) }
	// text is s wrapped, the first line after lead and the rest under it.
	text := func(lead, s seg) {
		for i, l := range wrapText(s.s, room-lead.width()) {
			if s.s = l; i > 0 {
				lead.s = strings.Repeat(" ", lead.width())
			}
			row([]seg{lead, s}, nil)
		}
	}
	field := func(name, value string) {
		text(t.second(fmt.Sprintf("  %-*s", labelCells, name)), t.text(clean(value)))
	}

	yes, counts := c.sums()
	title, right := []seg{t.orange(t.Glyphs.NeedsYou + " Change the board").strong()}, []seg{t.second(counts)}
	switch c.state {
	case cardChecking, cardApplying:
		title = []seg{t.blue(m.workingMark() + " "), t.bold("Change the board")}
	case cardApplied:
		title = []seg{t.green(m.tickMark() + " "), t.bold("Changed the board")}
	case cardFailed:
		title = []seg{t.red(m.crossMark() + " "), t.bold("Change the board")}
	case cardDropped, cardReplaced:
		title, right = []seg{t.dim("- "), t.second("Change the board")}, []seg{t.dim(counts)}
	}
	out = append(out, t.fill(w, t.Colours.Background))
	gap()
	if c == m.talk.card && len(m.cardKeys(c)) > 0 { // the keys are the card's
		out = append(out, t.line(w, on, append([]seg{t.orange(t.Glyphs.Cursor), {s: " "}}, title...), append(right, seg{s: "  "})))
	} else {
		row(title, right)
	}
	if c.state == cardDropped || c.state == cardReplaced {
		why := "Dropped. Nothing was written."
		if c.state == cardReplaced {
			why = "Set aside for what came after it. Nothing was written."
		}
		text(t.dim("  "), t.dim(why))
		gap()
		return out, 0
	}
	gap()

	shown := false // a slice of it is on the board as it was read
	for i, s := range c.slices {
		m.sliceTitle(s, room, row)
		if c.state != cardOpen {
			if it, ok := m.became(c, s); ok {
				shown = true
				words := "  " + m.oneCell("\u2192", ">") + " " + orElse(numOf(it.Ref), "on the board") + "  "
				if it.Lane != "" {
					words += "lane " + clean(it.Lane) + ", "
				}
				var opens []seg
				if latest && m.streamable(it) && i < 9 {
					opens = []seg{t.dim(fmt.Sprintf("%d opens it", i+1))}
				}
				row([]seg{t.blue(words + clean(it.Status))}, opens)
				if latest {
					out[len(out)-1] = m.zone.Mark("talk-link-"+strconv.Itoa(i), out[len(out)-1])
				}
			}
			continue
		}
		for _, c := range s.changes {
			field(c[0], c[1])
		}
		unknown := "" // what a new slice does not say is worth knowing before the yes
		if s.ref == "" {
			unknown = "not said"
		}
		if v := orElse(strings.Join(s.files, ", "), unknown); v != "" {
			field("Files", v)
		}
		if v := orElse(s.doneWhen, unknown); v != "" {
			field("Done when", v)
		}
		if len(s.after) > 0 {
			field("Waits on", strings.Join(s.after, ", "))
		}
		gap()
	}
	if c.state != cardOpen && len(c.slices) > 0 {
		gap()
	}
	// The diff's indent is kept; the titles in it are other people's text.
	whole, warned := len(c.slices) == 0 || m.level == detailVerbose, false
	if c.state == cardOpen && !whole {
		for _, l := range c.more {
			text(t.dim("  "), t.text(l))
			warned = true
		}
	}
	for _, l := range strings.Split(strings.TrimRight(cleanOutput(c.p.Diff), "\n"), "\n") {
		if warn, ok := strings.CutPrefix(l, "! "); ok && c.state == cardOpen {
			text(t.orange(t.Glyphs.NeedsYou+" "), t.text(warn))
			warned = true
		} else if whole && l != "" {
			text(t.dim("  "), t.second(l))
			warned = true
		}
	}
	if warned {
		gap()
	}

	before := len(out)
	text(seg{}, t.second(cleanOutput(c.p.CommandLine)))
	gap()
	switch c.state {
	case cardOpen:
		m.chips(c, yes, room, row)
	case cardChecking:
		text(seg{}, t.second("Reading the board again before anything is written"+t.Glyphs.Ellipsis))
	case cardApplying:
		text(seg{}, t.second("Running it"+t.Glyphs.Ellipsis))
	case cardApplied:
		if shown {
			text(seg{}, t.second("Applied."))
		} else {
			text(seg{}, t.second("Applied. The slices show here at the foreman's next look at the board."))
		}
	case cardFailed:
		text(seg{}, t.red("It was refused or it failed:"))
		for _, l := range strings.Split(strings.TrimRight(cleanOutput(c.out), "\n"), "\n") {
			text(t.dim("  "), t.text(l))
		}
	}
	gap()
	return out, len(out) - before
}

// sliceTitle is a slice's title, with its priority, size and class at the end of the first line
// or, where the title would have no room, under it.
func (m Model) sliceTitle(s slice, room int, row func(left, right []seg)) {
	t := m.theme
	mark := t.green("+ ").strong()
	if s.ref != "" {
		mark = t.second("~ ").strong()
	}
	facts := strings.Join(slices.DeleteFunc([]string{clean(s.priority), clean(s.size), clean(s.class)}, func(s string) bool { return s == "" }), "  ")
	right := []seg{t.second(facts)}
	title := clean(s.title)
	if s.num != "" {
		title += "  " + s.num
	}
	n, fw := room-2, ansi.StringWidth(facts)
	under := n-fw-2 < 16
	if !under && facts != "" {
		n -= fw + 2
	}
	for i, l := range wrapText(title, n) {
		if i > 0 || under {
			right = nil
		}
		if i > 0 {
			mark.s = "  "
		}
		row([]seg{mark, t.bold(l)}, right)
	}
	if under && facts != "" {
		row([]seg{t.second("  " + facts)}, nil)
	}
}

// chips are the card's answers. Only one card has them: the one with the keys, or with none the
// latest that waits. The one that enter would run now is lit, or the yes where its letter works.
func (m Model) chips(c *proposal, yes string, room int, row func(left, right []seg)) {
	t := m.theme
	say := func(s string) {
		for _, l := range wrapText(s, room) {
			row([]seg{t.second(l)}, nil)
		}
	}
	switch has := m.talk.card; {
	case c == m.talk.cur.editing:
		say("Say below what to change: a new card follows.")
		return
	case c == has, has == nil && m.talk.cur.editing == nil && c == m.talk.cur.open():
	case c == m.nextCard():
		say("Waits for its own yes. Press enter, or click here, to answer.")
		return
	default:
		say("Waits for its own yes. Answer the other card first, or click here.")
		return
	}
	armed := ""
	if m.talk.arm.card == c {
		armed = strings.ToLower(m.talk.arm.key)
	}
	var line []seg
	for _, a := range [][2]string{{"y", yes}, {"e", "Edit"}, {"n", "Drop it"}} {
		key := strings.ToUpper(a[0])
		if a[0] == armed {
			key = "Enter"
		}
		chip := t.chip(key+"  "+a[1], a[0] == armed || armed == "" && a[0] == "y" && c == m.answering())
		n := chip.width()
		chip.s = m.zone.Mark("talk-"+a[0], chip.s)
		if len(line) > 0 && segsWidth(line)+2+n > room {
			row(line, nil)
			line = nil
		}
		if len(line) > 0 {
			line = append(line, seg{s: "  "})
		}
		line = append(line, chip)
	}
	row(line, nil)
}

// The marks of what passed, what did not and where to, as one cell in either glyph set.
func (m Model) tickMark() string  { return m.oneCell(m.theme.Glyphs.Pass, "+") }
func (m Model) crossMark() string { return m.oneCell(m.theme.Glyphs.Fail, "x") }

func (m Model) oneCell(mark, ascii string) string {
	if m.theme.Glyphs.Name == "plain" {
		return ascii
	}
	return mark
}
