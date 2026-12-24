package tui

import (
	"math"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The parts every view is drawn with (docs/ui-design.md, "Parts"). A line is made of segs, each
// a text in one colour, laid on one surface: a pane says what a line holds, and here it is cut,
// filled to its width and coloured, so that no view counts cells by hand and a surface has no
// holes. Under a palette with no surfaces the fill is spaces.

// seg is a text in one style. On is its own surface, for a chip on a line; "" is the line's.
type seg struct {
	s    string
	fg   Colour
	bold bool
	on   Colour
	url  string // an OSC 8 link's target

	italic bool
}

// The styles of text. Text is what is read first, second beside it, dim what may be skipped.
func (t Theme) text(s string) seg   { return seg{s: s, fg: t.Colours.Text} }
func (t Theme) bold(s string) seg   { return seg{s: s, fg: t.Colours.Text, bold: true} }
func (t Theme) second(s string) seg { return seg{s: s, fg: t.Colours.Secondary} }
func (t Theme) dim(s string) seg    { return seg{s: s, fg: t.Colours.Dim} }
func (t Theme) blue(s string) seg   { return seg{s: s, fg: t.Colours.Blue} }
func (t Theme) orange(s string) seg { return seg{s: s, fg: t.Colours.Orange} }
func (t Theme) green(s string) seg  { return seg{s: s, fg: t.Colours.Green} }
func (t Theme) red(s string) seg    { return seg{s: s, fg: t.Colours.Red} }
func (t Theme) border(s string) seg { return seg{s: s, fg: t.Colours.Border} }
func (s seg) strong() seg           { s.bold = true; return s }
func (s seg) width() int            { return cells.StringWidth(s.s) }

// cells is how many cells a text takes, counted as the renderer counts: by wcwidth until the
// terminal reports mode 2027, then by whole characters. The two differ on the Thai sara am and on
// joined emoji. Only Update sets it.
var cells = ansi.WcWidth

// measure takes the terminal's report, on which Bubble Tea's renderer changes its own count.
func (m *Model) measure(msg tea.ModeReportMsg) {
	if msg.Mode == ansi.ModeUnicodeCore && (msg.Value == ansi.ModeReset || msg.Value == ansi.ModeSet || msg.Value == ansi.ModePermanentlySet) {
		cells = ansi.GraphemeWidth
		if m.pane.cache != nil {
			m.pane.cache.lines = nil
		}
	}
}

// chip is a filled label: a key to press or a count. An orange one asks something of the
// operator; any other is on the selected surface.
func (t Theme) chip(s string, ask bool) seg {
	c := t.Colours
	switch {
	case ask && c.Background != "":
		return seg{s: " " + s + " ", fg: c.Background, on: c.Orange, bold: true}
	case ask: // the 16 colours have no surfaces: the mark is what tells it apart
		return seg{s: "[" + s + "]", fg: c.Orange, bold: true}
	case c.Selected == "":
		return seg{s: "[" + s + "]", fg: c.Text}
	}
	return seg{s: " " + s + " ", fg: c.Text, on: c.Selected}
}

func segsWidth(segs []seg) int {
	n := 0
	for _, s := range segs {
		n += s.width()
	}
	return n
}

// ink is how a text is drawn.
type ink struct {
	fg, on       Colour
	bold, italic bool
}

func (i ink) style() lipgloss.Style {
	st := lipgloss.NewStyle()
	if i.on != "" {
		st = st.Background(i.on.Color())
	}
	if i.fg != "" {
		st = st.Foreground(i.fg.Color())
	}
	return st.Bold(i.bold).Italic(i.italic)
}

// inkCodes keeps what lipgloss writes before and after a text for each ink: a screen has hundreds of
// texts in a dozen inks, and the map draws it many times a second.
var inkCodes sync.Map // ink to [2]string

func (i ink) codes() [2]string {
	if c, ok := inkCodes.Load(i); ok {
		return c.([2]string)
	}
	before, after, _ := strings.Cut(i.style().Render("x"), "x")
	c := [2]string{before, after}
	inkCodes.Store(i, c)
	return c
}

// draw is a seg on a surface.
func (s seg) draw(on Colour) string {
	if s.s == "" {
		return ""
	}
	if s.on != "" {
		on = s.on
	}
	ink := ink{s.fg, on, s.bold, s.italic}
	out := ""
	if strings.ContainsAny(s.s, "\n\r\t") { // lipgloss lays these out
		out = ink.style().Render(s.s)
	} else {
		c := ink.codes()
		out = c[0] + s.s + c[1]
	}
	if s.url != "" {
		out = link(out, s.url)
	}
	return out
}

// cutSegs is segs cut to w cells, with the ellipsis where something was left out.
func (t Theme) cutSegs(segs []seg, w int) []seg {
	if segsWidth(segs) <= w {
		return segs
	}
	var out []seg
	for _, s := range segs {
		if n := s.width(); n <= w {
			// The last one that fits whole still gives up its end when more follows.
			if n < w {
				out, w = append(out, s), w-n
				continue
			}
		}
		s.s = cells.Truncate(s.s+" ", max(0, w), t.Glyphs.Ellipsis)
		return append(out, s)
	}
	return out
}

// line is left and, flush at the other end, right, on a surface w cells wide. What is on the
// right is never cut while there is room for a little of the left.
func (t Theme) line(w int, on Colour, left, right []seg) string {
	r := segsWidth(right)
	gap := 1
	if r == 0 {
		gap = 0
	}
	if r > 0 && w-r-gap < min(8, segsWidth(left)) {
		right, r, gap = nil, 0, 0
	}
	left = t.cutSegs(left, w-r-gap)
	var b strings.Builder
	for _, s := range left {
		b.WriteString(s.draw(on))
	}
	b.WriteString(t.fill(max(0, w-r-segsWidth(left)), on))
	for _, s := range right {
		b.WriteString(s.draw(on))
	}
	return b.String()
}

// inset is line with pad cells of the surface on either side.
func (t Theme) inset(w, pad int, on Colour, left, right []seg) string {
	return t.fill(pad, on) + t.line(max(0, w-2*pad), on, left, right) + t.fill(pad, on)
}

// fill is n empty cells of a surface.
func (t Theme) fill(n int, on Colour) string { return seg{s: strings.Repeat(" ", max(0, n))}.draw(on) }

// panel makes lines, each already on the surface, h lines high.
func (t Theme) panel(lines []string, w, h int, on Colour) []string {
	out := make([]string, h)
	for i := range out {
		if i < len(lines) {
			out[i] = t.pad(lines[i], w, on)
		} else {
			out[i] = t.fill(w, on)
		}
	}
	return out
}

// pad cuts or fills a drawn line to w cells of a surface.
func (t Theme) pad(s string, w int, on Colour) string {
	n := cells.StringWidth(s)
	if n > w {
		return cells.Truncate(s, w, t.Glyphs.Ellipsis)
	}
	return s + t.fill(w-n, on)
}

// boxed is lines already drawn, laid on a panel of its own w cells wide. The styles in them that
// set no surface get the panel's; line at, if there is one, is on the selected surface.
func (t Theme) boxed(lines []string, w, at int) []string {
	c := t.Colours
	if c.Panel == "" {
		return lines
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		on := c.Panel
		if i == at {
			on = c.Selected
		}
		out[i] = paint(t.pad(l, w, on), baseSequence(Palette{Background: on, Text: c.Text}))
	}
	return out
}

// boxWidth is how wide a list of choices or keys is at most.
const boxWidth = 84

// meter is a bar of cells with share of it filled, in a colour, and a mark over the cell at
// mark; there is none when mark is below zero.
func (t Theme) meter(cells int, share float64, colour Colour, mark float64) []seg {
	full := max(0, min(int(math.Round(share*float64(cells))), cells))
	at := -1
	if mark >= 0 {
		at = max(0, min(int(math.Round(mark*float64(cells))), cells-1))
	}
	run := func(n int, filled bool) seg {
		if filled {
			return seg{s: strings.Repeat(t.Glyphs.BarFull, max(0, n)), fg: colour}
		}
		return t.border(strings.Repeat(t.barEmpty(), max(0, n)))
	}
	if at < 0 {
		return []seg{run(full, true), run(cells-full, false)}
	}
	return []seg{run(min(full, at), true), run(at-full, false), {s: t.Glyphs.Pace, fg: t.Colours.Text},
		run(full-at-1, true), run(cells-max(full, at+1), false)}
}

// barEmpty is a bar's empty cell. The Nerd set has one mark for both kinds of cell, which only their
// colour tells apart: with no colours the empty one has another.
func (t Theme) barEmpty() string {
	if t.Colours.Border == "" && t.Glyphs.BarEmpty == t.Glyphs.BarFull {
		return "\u00b7" // ·
	}
	return t.Glyphs.BarEmpty
}

// wrapText is words cut into lines of at most w cells, with no spaces at their ends.
func wrapText(s string, w int) []string {
	out := strings.Split(cells.Wrap(s, max(1, w), ""), "\n")
	for i := range out {
		out[i] = strings.TrimRight(out[i], " ")
	}
	return out
}
