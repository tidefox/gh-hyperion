package tui

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// What a model writes, as the conversations draw it. Goldmark reads the markdown, and it is
// drawn here with the same segs as the rest of a screen, so that a line has no hole in its
// surface and no colour of its own (docs/adr/0033 says why not with Glamour).
//
// The text is a model's, and may repeat anyone's: no escape sequence or control character in it
// reaches the terminal, and a link shows where it goes.

const (
	// proseCells is the widest a line of prose is; tables and code use all the room there is.
	proseCells = 72
	// minBlock is the least room an indent leaves: deeper lists and quotes stop moving right.
	minBlock = 16
	// tableGap is the empty cells between two columns.
	tableGap = 3
	// maxWord is the most cells a table keeps for a column's longest word before it breaks it.
	maxWord = 12
	urlMax  = 2000
)

var (
	mdParser = goldmark.New(goldmark.WithExtensions(extension.Table)).Parser()
	brTag    = regexp.MustCompile(`(?i)^<br\s*/?>$`)
)

// markdown draws text on the background in lines of exactly w cells.
func markdown(t Theme, s string, w int) []string {
	w = max(1, w)
	src := []byte(cleanOutput(s))
	d := mdDrawer{t: t, src: src}
	var out []string
	for _, l := range d.blocks(mdParser.Parse(text.NewReader(src)), w, seg{fg: t.Colours.Text}) {
		out = append(out, t.line(w, t.Colours.Background, l, nil))
	}
	return out
}

// mdDrawer draws one text. A line is its segs; a style is a seg with no text.
type mdDrawer struct {
	t      Theme
	src    []byte
	noHTML bool // HTML markup is left out; else it is shown as written
}

// blocks is the blocks in parent, with an empty line where the text has one and around a table.
// A heading stands right on what it names.
func (d mdDrawer) blocks(parent ast.Node, w int, st seg) [][]seg {
	var out [][]seg
	var last ast.Node
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		lines := d.block(n, w, st)
		if len(lines) == 0 {
			continue
		}
		if last != nil && last.Kind() != ast.KindHeading &&
			(n.HasBlankPreviousLines() || n.Kind() == ast.KindHeading || n.Kind() == extast.KindTable || last.Kind() == extast.KindTable) {
			out = append(out, nil)
		}
		out, last = append(out, lines...), n
	}
	return out
}

func (d mdDrawer) block(n ast.Node, w int, st seg) [][]seg {
	t := d.t
	switch n := n.(type) {
	case *ast.Heading:
		st.bold = true
		if st.fg == t.Colours.Text {
			st.fg = t.head("").fg
		}
		return wrapSegs(d.inline(n, st), min(w, proseCells))
	case *ast.List:
		return d.list(n, w, st)
	case *ast.Blockquote:
		if st.fg == t.Colours.Text {
			st.fg = t.Colours.Secondary
		}
		if w-2 < minBlock {
			return d.blocks(n, w, st)
		}
		bar := []seg{t.border(t.Glyphs.Rule + " ")}
		return hang(bar, bar, w, func(w int) [][]seg { return d.blocks(n, w, st) })
	case *ast.FencedCodeBlock, *ast.CodeBlock:
		return d.code(d.source(n), w)
	case *ast.HTMLBlock:
		var out [][]seg
		lines := d.source(n)
		if d.noHTML {
			// The line that closes a comment or a script is kept apart, and may hold words.
			if n.HasClosure() {
				lines = append(lines, strings.TrimRight(string(n.ClosureLine.Value(d.src)), "\n"))
			}
			lines = strings.Split(withoutHTML(strings.Join(lines, "\n")), "\n")
		}
		for _, l := range lines {
			out = append(out, wrapSegs([]seg{d.styled(st, l)}, min(w, proseCells))...)
		}
		return out
	case *ast.ThematicBreak:
		return [][]seg{{t.border(strings.Repeat(t.dash(), min(w, proseCells)))}}
	case *extast.Table:
		return d.table(n, w, st)
	}
	if n.FirstChild() != nil && n.FirstChild().Type() == ast.TypeBlock {
		return d.blocks(n, w, st)
	}
	return wrapSegs(d.inline(n, st), min(w, proseCells))
}

// dash is a cell of a level line.
func (t Theme) dash() string {
	if t.Glyphs.Name == "plain" {
		return "-"
	}
	return "\u2500" // ─
}

// source is the lines of a block that is shown as written.
func (d mdDrawer) source(n ast.Node) []string {
	var b strings.Builder
	for i := range n.Lines().Len() {
		s := n.Lines().At(i)
		b.Write(s.Value(d.src))
	}
	return strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
}

// styled is s, the text's own, in a style. What an entity stood for is cleaned as well.
func (d mdDrawer) styled(st seg, s string) seg {
	st.s = strings.ReplaceAll(cleanOutput(s), "\n", " ")
	return st
}

// hang draws what draw does in the room that first leaves, first before its first line and rest
// before the others. Where that would be too little room, first has a line of its own.
func hang(first, rest []seg, w int, draw func(w int) [][]seg) [][]seg {
	in := segsWidth(first)
	if w-in < minBlock {
		return append([][]seg{first}, draw(w)...)
	}
	lines := draw(w - in)
	if len(lines) == 0 {
		return [][]seg{first}
	}
	for i, l := range lines {
		lead := rest
		if i == 0 {
			lead = first
		}
		lines[i] = append(slices.Clone(lead), l...)
	}
	return lines
}

func (d mdDrawer) list(n *ast.List, w int, st seg) [][]seg {
	t := d.t
	bullet := "\u2022 " // •
	if t.Glyphs.Name == "plain" {
		bullet = "- "
	}
	last := len(fmt.Sprint(n.Start + n.ChildCount() - 1))
	var out [][]seg
	i := 0
	for it := n.FirstChild(); it != nil; it = it.NextSibling() {
		mark := bullet
		if n.IsOrdered() {
			mark = fmt.Sprintf("%*d%c ", last, n.Start+i, n.Marker)
		}
		if i > 0 && it.HasBlankPreviousLines() {
			out = append(out, nil)
		}
		lead := []seg{t.second(mark)}
		under := []seg{{s: strings.Repeat(" ", cells.StringWidth(mark))}}
		out = append(out, hang(lead, under, w, func(w int) [][]seg { return d.blocks(it, w, st) })...)
		i++
	}
	return out
}

// code is lines on the raised surface, or after a bar where there is none. A long line goes on
// below, further in.
func (d mdDrawer) code(lines []string, w int) [][]seg {
	t := d.t
	on := t.Colours.Raised
	lead := seg{s: "  ", on: on}
	if on == "" {
		lead = t.border(t.Glyphs.Rule + " ")
	}
	room := max(1, w-4)
	var out [][]seg
	put := func(s string) {
		pad := max(0, w-2-cells.StringWidth(s))
		out = append(out, []seg{lead, {s: s, fg: t.Colours.Text, on: on}, {s: strings.Repeat(" ", pad), on: on}})
	}
	for _, l := range lines {
		if cells.StringWidth(l) <= room {
			put(l)
			continue
		}
		for i, s := range wrapText(l, max(1, room-2)) {
			if i > 0 {
				s = "  " + s
			}
			put(s)
		}
	}
	return out
}

// inline is the text in n, a break in it as a seg that is a newline.
func (d mdDrawer) inline(n ast.Node, st seg) []seg {
	t := d.t
	var out []seg
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch c := c.(type) {
		case *ast.Text:
			v := c.Segment.Value(d.src)
			if !c.IsRaw() {
				v = util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(v)))
			}
			out = append(out, d.styled(st, string(v)))
			switch {
			case c.HardLineBreak(), c.SoftLineBreak() && d.barAfter(c):
				out = append(out, seg{s: "\n"})
			case c.SoftLineBreak():
				out = append(out, d.styled(st, " "))
			}
		case *ast.String:
			out = append(out, d.styled(st, string(c.Value)))
		case *ast.CodeSpan:
			var b strings.Builder
			for k := c.FirstChild(); k != nil; k = k.NextSibling() {
				if s, ok := k.(*ast.Text); ok {
					b.Write(s.Segment.Value(d.src))
				}
			}
			code := d.styled(st, b.String())
			if code.on = t.Colours.Raised; code.on == "" {
				code.s = "`" + code.s + "`"
			}
			out = append(out, code)
		case *ast.Emphasis:
			in := st
			if c.Level > 1 {
				in.bold = true
			} else {
				in.italic = true
			}
			out = append(out, d.inline(c, in)...)
		case *ast.Link:
			out = append(out, d.link(d.inline(c, st), string(c.Destination))...)
		case *ast.Image:
			out = append(out, d.link(append([]seg{t.dim("image: ")}, d.inline(c, st)...), string(c.Destination))...)
		case *ast.AutoLink:
			out = append(out, d.link([]seg{d.styled(st, string(c.Label(d.src)))}, string(c.URL(d.src)))...)
		case *ast.RawHTML:
			var b strings.Builder
			for i := range c.Segments.Len() {
				s := c.Segments.At(i)
				b.Write(s.Value(d.src))
			}
			switch {
			case brTag.MatchString(b.String()):
				out = append(out, seg{s: "\n"})
			case d.noHTML:
				out = append(out, d.styled(st, withoutHTML(b.String())))
			default:
				out = append(out, d.styled(st, b.String()))
			}
		default:
			out = append(out, d.inline(c, st)...)
		}
	}
	return out
}

// barAfter says whether the line after c starts with a bar: a table whose second line is not
// written yet keeps its lines.
func (d mdDrawer) barAfter(c *ast.Text) bool {
	rest := d.src[min(c.Segment.Stop, len(d.src)):]
	_, next, found := strings.Cut(string(rest[:min(len(rest), 80)]), "\n")
	return found && strings.HasPrefix(strings.TrimSpace(next), "|")
}

// urlWords is words that read as an address: with a scheme, or a host and a path.
var urlWords = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://|(^|\s)(www\.|[\w-]+(\.[\w-]+)+/)`)

// link is a link's words, which open the page where the terminal can. Where they are not where
// it goes, that follows them: its host, or all of it when the words read as another address.
func (d mdDrawer) link(words []seg, target string) []seg {
	var said strings.Builder
	for _, s := range words {
		said.WriteString(s.s)
	}
	target = oneLineText(target)
	where, home := target, ""
	if u, err := url.Parse(target); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && len(target) <= urlMax {
		where = u.Host
		if strings.Trim(u.Path, "/") == "" && u.RawQuery == "" && u.Fragment == "" && u.User == nil {
			home = u.Host
		}
		for i := range words {
			if words[i].s != "\n" {
				words[i].url = u.String()
			}
		}
	}
	whole := strings.TrimSuffix(target, "/")
	_, bare, _ := strings.Cut(whole, "://")
	switch is := strings.TrimSuffix(strings.Trim(strings.TrimSpace(said.String()), "`"), "/"); {
	case target == "", is == whole, bare != "" && is == bare, home != "" && is == home:
		return words
	case urlWords.MatchString(said.String()):
		where = target
	}
	return append(words, d.t.dim(" ("+where+")"))
}

// table draws a table in columns as wide as what they hold, or, where that is too wide, in
// columns that share the room with their cells wrapped. Where not even the words fit, each row
// is a list of its cells under their column's names.
func (d mdDrawer) table(n *extast.Table, w int, st seg) [][]seg {
	t := d.t
	var rows [][][]seg // of cells; the header first
	for r := n.FirstChild(); r != nil; r = r.NextSibling() {
		var row [][]seg
		for c := r.FirstChild(); c != nil; c = c.NextSibling() {
			in := st
			in.bold = in.bold || len(rows) == 0
			row = append(row, d.inline(c, in))
		}
		rows = append(rows, row)
	}
	cols := len(n.Alignments)
	if cols == 0 || len(rows) == 0 {
		return nil
	}
	width, least := make([]int, cols), make([]int, cols)
	for _, row := range rows {
		for i, c := range row[:min(cols, len(row))] {
			for _, l := range wrapSegs(c, 1<<20) {
				width[i] = max(width[i], segsWidth(l))
			}
			least[i] = max(least[i], min(maxWord, longestPiece(c)))
		}
	}
	room, need, natural := w-tableGap*(cols-1), 0, 0
	for i := range cols {
		least[i] = max(1, least[i])
		width[i] = max(width[i], least[i])
		need, natural = need+least[i], natural+width[i]
	}
	if need > room {
		return d.records(rows, w)
	}
	if natural > room {
		// Each cell of room goes to the column that would else be the most lines high.
		for left := room - need; left > 0; left-- {
			at := 0
			for i := range cols {
				if width[i]*least[at] > width[at]*least[i] {
					at = i
				}
			}
			least[at]++
		}
		width = least
	}
	gap := strings.Repeat(" ", tableGap)
	var out [][]seg
	open := false // the row before took several lines: an empty one sets the next apart
	for r, row := range rows {
		cells, high := make([][][]seg, cols), 1
		for i := range min(cols, len(row)) {
			cells[i] = wrapSegs(row[i], width[i])
			high = max(high, len(cells[i]))
		}
		if r > 1 && (open || high > 1) {
			out = append(out, nil)
		}
		open = high > 1
		for y := range high {
			var line []seg
			for i := range cols {
				var c []seg
				if y < len(cells[i]) {
					c = cells[i][y]
				}
				before, after := 0, max(0, width[i]-segsWidth(c))
				switch n.Alignments[i] {
				case extast.AlignRight:
					before, after = after, 0
				case extast.AlignCenter:
					before = after / 2
					after -= before
				}
				if i > 0 {
					line = append(line, seg{s: gap})
				}
				line = append(line, seg{s: strings.Repeat(" ", before)})
				line = append(append(line, c...), seg{s: strings.Repeat(" ", after)})
			}
			out = append(out, line)
		}
		if r == 0 {
			total := tableGap * (cols - 1)
			for _, n := range width {
				total += n
			}
			out = append(out, []seg{t.border(strings.Repeat(t.dash(), total))})
		}
	}
	return out
}

// records is a table's rows one under another, each cell after its column's name.
func (d mdDrawer) records(rows [][][]seg, w int) [][]seg {
	var out [][]seg
	for r, row := range rows[1:] {
		if r > 0 {
			out = append(out, nil)
		}
		for i, c := range row {
			if len(c) == 0 {
				continue
			}
			var cell []seg
			if i < len(rows[0]) && len(rows[0][i]) > 0 {
				cell = append(append(cell, rows[0][i]...), d.t.second(": "))
			}
			out = append(out, wrapSegs(append(cell, c...), w)...)
		}
	}
	if len(rows) == 1 { // a header and nothing yet
		for _, c := range rows[0] {
			out = append(out, wrapSegs(c, w)...)
		}
	}
	return out
}

// Where a line may be broken. A space, a newline and the sides of a wide character end a word; a
// word too long for a line is broken after a slash or a dash in it, else anywhere.

// noStart are the wide marks that do not begin a line.
const noStart = "、。，．・：；？！」』）】〉》ー々"

// lineWrapper lays words out in lines of at most w cells.
type lineWrapper struct {
	w     int
	lines [][]seg
	line  []seg
	word  []seg
	space seg // before word, when it has text
	atW   int // line's cells
	wordW int
}

func appendSeg(l []seg, s seg) []seg {
	if n := len(l); n > 0 {
		last, next := l[n-1], s
		last.s, next.s = "", ""
		if last == next {
			l[n-1].s += s.s
			return l
		}
	}
	return append(l, s)
}

func (p *lineWrapper) put(s seg) {
	if n := s.width(); p.atW+n > p.w && p.atW > 0 {
		p.end()
	}
	p.line, p.atW = appendSeg(p.line, s), p.atW+s.width()
}

func (p *lineWrapper) end() { p.lines, p.line, p.atW = append(p.lines, p.line), nil, 0 }

func (p *lineWrapper) endWord() {
	if len(p.word) == 0 {
		return
	}
	gap := p.space.width()
	if p.atW > 0 && p.atW+gap+p.wordW > p.w {
		p.end()
	}
	if p.atW > 0 && gap > 0 {
		p.put(p.space)
	}
	switch {
	case p.wordW <= p.w:
		for _, s := range p.word {
			p.line, p.atW = appendSeg(p.line, s), p.atW+s.width()
		}
	default:
		for _, s := range p.word {
			for _, piece := range pieces(s.s) {
				one := s
				if one.s = piece; one.width() <= p.w {
					p.put(one)
					continue
				}
				eachCluster(piece, func(c string, _ int) { one.s = c; p.put(one) })
			}
		}
	}
	p.word, p.wordW, p.space = nil, 0, seg{}
}

// wrapSegs is segs as lines of at most w cells, in which runs of spaces are one.
func wrapSegs(segs []seg, w int) [][]seg {
	p := lineWrapper{w: max(1, w)}
	wide := false // the last character was
	for _, s := range segs {
		if s.s == "\n" {
			p.endWord()
			p.end()
			p.space, wide = seg{}, false
			continue
		}
		eachCluster(s.s, func(c string, n int) {
			one := s
			one.s = c
			if c == " " {
				p.endWord()
				p.space, wide = one, false
				return
			}
			now := n > 1 && isWide(c)
			if (wide || now) && !strings.Contains(noStart, c) {
				p.endWord()
			}
			wide = now
			p.word, p.wordW = appendSeg(p.word, one), p.wordW+n
		})
	}
	p.endWord()
	if len(p.line) > 0 {
		p.end()
	}
	return p.lines
}

// isWide says whether a character is a wide one, beside which a line may break. By wcwidth a Thai
// letter with its sara am takes two cells too, in the middle of a word.
func isWide(c string) bool { return ansi.StringWidth(c) > 1 }

// eachCluster calls f with each character of s, its marks included, and its cells.
func eachCluster(s string, f func(c string, w int)) {
	for len(s) > 0 {
		if s[0] < 0x80 && (len(s) == 1 || s[1] < 0x80) {
			f(s[:1], 1)
			s = s[1:]
			continue
		}
		c, n := ansi.FirstGraphemeCluster(s, cells)
		if c == "" {
			return
		}
		f(c, n)
		s = s[len(c):]
	}
}

// pieces is a word cut after each slash, dash, dot and underline that is inside it.
func pieces(s string) []string {
	var out []string
	from := 0
	word := func(i int) bool {
		return i >= 0 && i < len(s) && !strings.ContainsRune("/-._", rune(s[i]))
	}
	for i := range len(s) {
		if strings.IndexByte("/-._", s[i]) >= 0 && word(i-1) && word(i+1) {
			out, from = append(out, s[from:i+1]), i+1
		}
	}
	return append(out, s[from:])
}

// longestPiece is the cells of the longest part of segs that a line break leaves whole.
func longestPiece(segs []seg) int {
	most := 0
	for _, s := range segs {
		for _, f := range strings.Fields(s.s) {
			for _, p := range pieces(f) {
				run := 0
				eachCluster(p, func(c string, n int) {
					if n > 1 && isWide(c) {
						run = 0
					}
					run += n
					most = max(most, run)
				})
			}
		}
	}
	return most
}

// proseLine is the first words a text says, on one line and without its marks: its first
// paragraph or list item, else its heading.
func proseLine(s string) string {
	src := []byte(cleanOutput(s))
	d := mdDrawer{src: src}
	d.t.Colours.Raised = "none" // code stands on no surface here, and needs no marks for that
	heading, prose := "", ""
	_ = ast.Walk(mdParser.Parse(text.NewReader(src)), func(n ast.Node, in bool) (ast.WalkStatus, error) {
		kind := n.Kind()
		if !in || kind != ast.KindHeading && kind != ast.KindParagraph && kind != ast.KindTextBlock {
			return ast.WalkContinue, nil
		}
		var b strings.Builder
		for _, sg := range d.inline(n, seg{}) {
			b.WriteString(sg.s)
		}
		words := oneLineText(b.String())
		if kind == ast.KindHeading {
			heading = orElse(heading, words)
			return ast.WalkSkipChildren, nil
		}
		if prose = words; prose != "" {
			return ast.WalkStop, nil
		}
		return ast.WalkSkipChildren, nil
	})
	return orElse(prose, orElse(heading, oneLineText(s)))
}
