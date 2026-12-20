package changes

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// preview names an item for a body shown before the new items have IDs: an item on the
// board by its ID, a new one as "new:<name>".
func (p *Plan) preview(ref string) (string, string, bool) {
	for _, t := range p.Targets {
		if t.New && t.Name == ref {
			if t.ID != "" {
				return t.ID, t.Title, true
			}
			return "new:" + ref, t.Title, true
		}
	}
	return ref, p.titles[ref], true
}

// label is how the diff names an item: its title, and its ID or, for a new item, its key.
func (p *Plan) label(ref string) string {
	id, title, _ := p.preview(ref)
	if title == "" {
		return id
	}
	return fmt.Sprintf("%s (%s)", id, clip(title))
}

// Diff says what the change set would change, one line to an item and one to each thing that
// changes in it.
func (p *Plan) Diff() []string {
	var out []string
	for _, t := range p.Targets {
		if t.ID != "" {
			// An item an earlier apply made: only what is still left to change is shown.
			lines := p.leftLines(t)
			if len(lines) > 0 {
				out = append(out, fmt.Sprintf("~ finish %s", p.label(t.Name)))
				out = append(out, lines...)
			}
			continue
		}
		if t.New {
			head := fmt.Sprintf("+ add %s %q in %s", "new:"+t.Name, t.Title, board.Inbox)
			out = append(out, head)
			for _, kv := range [][2]string{{"priority", t.Priority}, {"size", t.Size}} {
				if kv[1] != "" {
					out = append(out, fmt.Sprintf("    %s: %s", kv[0], kv[1]))
				}
			}
		} else {
			out = append(out, fmt.Sprintf("~ edit %s", p.label(t.Name)))
			out = append(out, p.fieldLines(t)...)
		}
		out = append(out, p.bodyLines(t)...)
		out = append(out, statusLines(t)...)
	}
	for _, w := range p.Warnings {
		out = append(out, "! "+w)
	}
	return out
}

// fieldLines says what changes in the title, Priority and Size of an item that is on the board.
func (p *Plan) fieldLines(t *Target) []string {
	var out []string
	b := t.Before
	if t.Title != b.Title {
		out = append(out, fmt.Sprintf("    title: %q -> %q", clip(b.Title), clip(t.Title)))
	}
	for _, f := range []struct{ name, from, to string }{{"priority", b.Priority, t.Priority}, {"size", b.Size, t.Size}} {
		if f.from != f.to {
			out = append(out, fmt.Sprintf("    %s: %s -> %s", f.name, dash(f.from), dash(f.to)))
		}
	}
	return out
}

// statusLines says the move out of Inbox, or into Done, that the set makes.
func statusLines(t *Target) []string {
	switch {
	case t.Closed && t.Before.Status != board.Done:
		return []string{"    status: " + t.Before.Status + " -> " + board.Done + " (closed by its split)"}
	case t.Said != "" && t.Before.Status != board.Ready:
		return []string{fmt.Sprintf("    status: %s -> %s (the operator said: %q)", t.Before.Status, board.Ready, t.Said)}
	}
	return nil
}

// leftLines is what is left to write on a new item that an earlier apply made.
func (p *Plan) leftLines(t *Target) []string {
	lines := p.fieldLines(t)
	if body, err := t.render(p.preview, false); err == nil && body != t.Before.Body {
		lines = append(lines, fmt.Sprintf("    body: rewritten (%d -> %d bytes)", len(t.Before.Body), len(body)))
	}
	if t.Before.Status != board.Inbox && t.Said == "" {
		lines = append(lines, "    status: "+dash(t.Before.Status)+" -> "+board.Inbox)
	}
	return append(lines, statusLines(t)...)
}

// bodyLines says what changes in the item's body: the blocks it gains and loses, a split
// link, and a text that was rewritten.
func (p *Plan) bodyLines(t *Target) []string {
	var out []string
	var before []string
	if t.exists() {
		if spec, _, err := lane.ParseSpec(t.Before.Body); err == nil {
			before = spec.DependsOn
		}
	}
	for _, d := range t.Spec.DependsOn {
		if !slices.Contains(before, d) {
			out = append(out, "    waits on: + "+p.label(d))
		}
	}
	for _, d := range before {
		if !slices.Contains(t.Spec.DependsOn, d) {
			out = append(out, "    waits on: - "+p.label(d))
		}
	}
	for _, l := range t.Links {
		var refs []string
		for _, r := range l.Refs {
			refs = append(refs, p.label(r))
		}
		out = append(out, fmt.Sprintf("    %s: %s", strings.ToLower(l.Label), strings.Join(refs, ", ")))
	}
	if t.New && t.Text != "" {
		out = append(out, fmt.Sprintf("    body: %d bytes", len(t.Text)))
	}
	if !t.New && t.Text != t.Before.Body {
		out = append(out, fmt.Sprintf("    body: rewritten (%d -> %d bytes)", len(t.Before.Body), len(t.Text)))
	}
	return out
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// Texts are the texts the set would send to GitHub: the title of each new or retitled item,
// and the whole body of each new or rewritten one, as it will be written. The project's
// filter (commands.scan) reads each before anything is written.
func (p *Plan) Texts() (titles, bodies []string) {
	for _, t := range p.Targets {
		if !t.exists() || t.Title != t.Before.Title {
			titles = append(titles, t.Title)
		}
		if body, err := t.render(p.preview, false); err == nil && (!t.exists() || body != t.Before.Body) {
			bodies = append(bodies, body)
		}
	}
	return titles, bodies
}

var (
	typePrefix = regexp.MustCompile(`^[a-z]+(\([^)]*\))?!?:\s*`)
	wordPat    = regexp.MustCompile(`[a-z0-9]+`)
	stopWords  = map[string]bool{"a": true, "an": true, "the": true, "of": true, "to": true, "for": true, "and": true,
		"in": true, "on": true, "with": true, "from": true, "by": true, "is": true, "it": true}
)

// words are the words of a title that tell it from another: lower case, without the
// conventional "type(scope):" lead and the small words.
func words(title string) []string {
	t := strings.ToLower(oneLine(title))
	t = typePrefix.ReplaceAllString(t, "")
	var out []string
	for _, w := range wordPat.FindAllString(t, -1) {
		if !stopWords[w] && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// similar says two titles are the same work said twice: the same words, or three or more
// words in which at least 70% are shared.
func similar(a, b string) bool {
	x, y := words(a), words(b)
	if len(x) == 0 || len(y) == 0 {
		return false
	}
	shared := 0
	for _, w := range x {
		if slices.Contains(y, w) {
			shared++
		}
	}
	union := len(x) + len(y) - shared
	if shared == len(x) && shared == len(y) {
		return true
	}
	return min(len(x), len(y)) >= 3 && float64(shared)/float64(union) >= 0.7
}

// duplicates flags each new or retitled item whose title matches that of an open item on the
// board (by the title it will have) or of another new item of the set. It is a warning, not
// a refusal: the operator decides.
func (b *builder) duplicates(targets []*Target) []string {
	var out []string
	seen := map[[2]string]bool{}
	flag := func(t *Target, name, title string) {
		self := t.Name
		if t.New {
			self = "new:" + self
		}
		pair := [2]string{self, name}
		if pair[0] > pair[1] {
			pair[0], pair[1] = pair[1], pair[0]
		}
		if name != self && !seen[pair] && similar(t.Title, title) {
			seen[pair] = true
			out = append(out, fmt.Sprintf("possible duplicate: %q looks like %q (%s)", clip(t.Title), clip(title), name))
		}
	}
	made := map[string]bool{}
	for _, t := range targets {
		if t.ID != "" {
			made[t.ID] = true
		}
	}
	for _, t := range targets {
		if t.exists() && t.Title == t.Before.Title {
			continue
		}
		for _, it := range b.env.Items {
			if made[it.ID] { // an item an earlier apply made is the new item, not its twin
				continue
			}
			title, status := it.Title, it.Status
			if u, ok := b.st[it.ID]; ok {
				title, status = u.Title, u.Status
			}
			if status != board.Done && it.Kind != board.KindRedacted {
				flag(t, it.ID, title)
			}
		}
		for _, o := range targets {
			if o.New {
				flag(t, "new:"+o.Name, o.Title)
			}
		}
	}
	return out
}
