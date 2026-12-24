package tui

import (
	"fmt"
	"html"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// The screens against the drawings they were designed as (docs/ui-design/README.md): the same
// sample data, drawn by the real code, is compared with each drawing cell by cell. A cell is
// its character, its two colours and whether it is bold.

const draftDir = "../../docs/ui-design"

// cell is one terminal cell, its colours by name.
type cell struct {
	ch     string
	fg, bg string
	bold   bool
}

func (c cell) String() string {
	s := fmt.Sprintf("%q %s on %s", c.ch, c.fg, c.bg)
	if c.bold {
		s += " bold"
	}
	return s
}

// settled makes cells that look the same be the same: what has no ink has no text colour, and
// a full block is a filled cell.
func (c cell) settled() cell {
	switch c.ch {
	case "\u2588":
		return cell{ch: " ", bg: c.fg}
	case " ", "":
		return cell{ch: " ", bg: c.bg}
	}
	return c
}

// colourNames names Tidefox Blue's colours as the drawings do.
var colourNames = func() map[string]string {
	p := tidefoxBlue()
	out := map[string]string{}
	for name, c := range map[string]any{
		"background": p.Background, "panel": p.Panel, "raised": p.Raised, "selected": p.Selected,
		"needs-you-surface": p.NeedsYouSurface, "added": p.Added, "removed": p.Removed, "border": p.Border,
		"text": p.Text, "secondary": p.Secondary, "dim": p.Dim,
		"blue": p.Blue, "orange": p.Orange, "green": p.Green, "red": p.Red,
	} {
		out[fmt.Sprint(c)] = name
	}
	return out
}()

// screenCells is a drawn screen as cells. What sets no colour has the theme's own.
func screenCells(t *testing.T, content string, w, h int) [][]cell {
	t.Helper()
	pen := cell{fg: "text", bg: "background"}
	var out [][]cell
	row := []cell{}
	p := ansi.NewParser()
	var state byte
	for s := content; len(s) > 0; {
		seq, width, n, next := ansi.DecodeSequence(s, state, p)
		state, s = next, s[n:]
		switch {
		case seq == "\n":
			out, row = append(out, row), []cell{}
		case width > 0:
			c := pen
			c.ch = seq
			row = append(row, c)
			for range width - 1 { // the rest of a wide character
				row = append(row, cell{ch: "", fg: pen.fg, bg: pen.bg})
			}
		case ansi.Cmd(p.Command()).Final() == 'm':
			sgr(&pen, p.Params())
		}
	}
	out = append(out, row)
	if len(out) != h {
		t.Errorf("the screen has %d lines, not %d", len(out), h)
	}
	for i := range out {
		if len(out[i]) != w {
			t.Errorf("line %d is %d cells wide, not %d", i, len(out[i]), w)
		}
	}
	return out
}

func sgr(pen *cell, ps ansi.Params) {
	at := func(i int) int {
		if i >= len(ps) {
			return 0
		}
		return ps[i].Param(0)
	}
	if len(ps) == 0 {
		*pen = cell{fg: "text", bg: "background"}
	}
	for i := 0; i < len(ps); i++ {
		switch v := at(i); v {
		case 0:
			*pen = cell{fg: "text", bg: "background"}
		case 1:
			pen.bold = true
		case 22:
			pen.bold = false
		case 39:
			pen.fg = "text"
		case 49:
			pen.bg = "background"
		case 38, 48:
			name := fmt.Sprintf("colour %d", at(i+2))
			if at(i+1) == 2 {
				hex := fmt.Sprintf("#%02x%02x%02x", at(i+2), at(i+3), at(i+4))
				if name = colourNames[hex]; name == "" {
					name = hex
				}
				i += 4
			} else {
				i += 2
			}
			if v == 38 {
				pen.fg = name
			} else {
				pen.bg = name
			}
		}
	}
}

// draftCells reads a drawing: NAME.txt has its characters and NAME.cells its colours, as runs
// of "count foreground[+bold] background".
func draftCells(t *testing.T, name string, w int) [][]cell {
	t.Helper()
	read := func(ext string) []string {
		b, err := os.ReadFile(filepath.Join(draftDir, name+ext))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	}
	text, runs := read(".txt"), read(".cells")
	var out [][]cell
	for i, line := range runs {
		chars := []rune(text[i])
		var row []cell
		for _, r := range strings.Split(line, " | ") {
			f := strings.Fields(r)
			n, err := strconv.Atoi(f[0])
			if err != nil || len(f) != 3 {
				t.Fatalf("%s.cells line %d: %q", name, i+1, r)
			}
			fg, bold := strings.CutSuffix(f[1], "+bold")
			for range n {
				c := cell{ch: " ", fg: fg, bg: f[2], bold: bold}
				if len(row) < len(chars) {
					c.ch = string(chars[len(row)])
				}
				row = append(row, c)
			}
		}
		if len(row) != w {
			t.Fatalf("%s.cells line %d is %d cells", name, i+1, len(row))
		}
		out = append(out, row)
	}
	return out
}

// draftChange is a place where the screen rightly differs from its drawing: the text at line
// row (from 1) that says was, is said as now, which takes the same cells. With no now it is left
// out, and what follows it moves up.
type draftChange struct {
	row      int
	was, now string
	why      string
}

func (c draftChange) apply(t *testing.T, name string, cells [][]cell) {
	t.Helper()
	row := cells[c.row-1]
	was, now := []rune(c.was), []rune(c.now)
	if c.now != "" && len(was) != len(now) {
		t.Fatalf("%s line %d: %q and %q are not as long", name, c.row, c.was, c.now)
	}
	for x := 0; x+len(was) <= len(row); x++ {
		same := true
		for i, r := range was {
			same = same && row[x+i].ch == string(r)
		}
		if !same {
			continue
		}
		if c.now == "" {
			end := row[len(row)-1]
			copy(row[x:], row[x+len(was):])
			for i := len(row) - len(was); i < len(row); i++ {
				row[i] = end
			}
			return
		}
		ink := row[x]
		for i, r := range now {
			row[x+i].ch = string(r)
			if was[i] == ' ' {
				row[x+i].fg, row[x+i].bold = ink.fg, ink.bold
			}
		}
		return
	}
	t.Fatalf("%s line %d does not say %q", name, c.row, c.was)
}

// withMap adds the Map view's name to a drawing's top line, before the others: the drawings are older
// than that view. The names after it move along into the empty cells before the facts.
func withMap(t *testing.T, name string, row []cell) {
	t.Helper()
	const names, add = " Lanes   Board   Telemetry ", " Map  "
	text := []rune(strings.TrimRight(rowText(row), " "))
	at := strings.Index(string(text), names)
	end := at + len(names)
	if at < 0 || strings.TrimSpace(string(text[end:end+len(add)])) != "" {
		t.Fatalf("%s: no room for the Map view's name on %q", name, string(text))
	}
	plain := row[end]
	second := plain
	for _, c := range row[at:end] {
		if c.ch != " " && !c.bold {
			second = c
			break
		}
	}
	copy(row[at+len(add):end+len(add)], slices.Clone(row[at:end]))
	for i, r := range add {
		row[at+i] = plain
		if r != ' ' {
			row[at+i] = cell{ch: string(r), fg: second.fg, bg: second.bg}
		}
	}
}

func rowText(row []cell) string {
	var s strings.Builder
	for _, c := range row {
		s.WriteString(c.ch)
	}
	return strings.TrimRight(s.String(), " ")
}

// matchesDraft compares a screen with its drawing. With HYP_UI_DRAFT_OUT set it also writes the
// screen there as NAME.txt and as NAME.html, to look at beside the drawing. HYP_UI_DRAFT_COLS=41-122
// compares only those columns, for work on one part.
func matchesDraft(t *testing.T, name string, m Model, w, h int, changes ...draftChange) {
	t.Helper()
	got, want := screenCells(t, screenOf(m), w, h), draftCells(t, name, w)
	withMap(t, name, want[0])
	for _, c := range changes {
		c.apply(t, name, want)
	}
	if dir := os.Getenv("HYP_UI_DRAFT_OUT"); dir != "" {
		writeScreen(t, dir, name, got)
	}
	from, to := 1, w
	if s := os.Getenv("HYP_UI_DRAFT_COLS"); s != "" {
		if _, err := fmt.Sscanf(s, "%d-%d", &from, &to); err != nil {
			t.Fatal(err)
		}
	}
	off := 0
	for y := range min(len(got), len(want)) {
		var first string
		n := 0
		for x := from - 1; x < min(to, len(got[y]), len(want[y])); x++ {
			if g, d := got[y][x].settled(), want[y][x].settled(); g != d {
				if n++; n == 1 {
					first = fmt.Sprintf("column %d is %v, drawn as %v", x+1, g, d)
				}
			}
		}
		if n == 0 {
			continue
		}
		off += n
		t.Logf("line %d, %d cells: %s\n  drawn:  %s\n  screen: %s", y+1, n, first, rowText(want[y]), rowText(got[y]))
	}
	if off > 0 {
		t.Errorf("%s: %d of %d cells are not as drawn", name, off, (to-from+1)*h)
	}
}

// screenOf is what the terminal is given.
func screenOf(m Model) string { return m.View().Content }

// writeScreen writes the cells as text and as an HTML fragment of one line per row.
func writeScreen(t *testing.T, dir, name string, cells [][]cell) {
	t.Helper()
	hex := map[string]string{}
	for h, n := range colourNames {
		hex[n] = h
	}
	var text, page strings.Builder
	for _, row := range cells {
		text.WriteString(rowText(row) + "\n")
		page.WriteString(`<div class="r">`)
		for i := 0; i < len(row); {
			j, s := i, ""
			for ; j < len(row) && row[j].fg == row[i].fg && row[j].bg == row[i].bg && row[j].bold == row[i].bold; j++ {
				s += row[j].ch
			}
			style := fmt.Sprintf("width:%.1fem;color:%s", float64(j-i)*.6, hex[row[i].fg])
			if row[i].bg != "background" {
				style += ";background:" + hex[row[i].bg]
			}
			if row[i].bold {
				style += ";font-weight:700"
			}
			fmt.Fprintf(&page, `<span style="%s">%s</span>`, style, html.EscapeString(s))
			i = j
		}
		page.WriteString("</div>\n")
	}
	for ext, s := range map[string]string{".txt": text.String(), ".html": page.String()} {
		if err := os.WriteFile(filepath.Join(dir, name+ext), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestDraftsAreWhole checks the drawings themselves, so that a failure above is the screen's.
func TestDraftsAreWhole(t *testing.T) {
	for name, w := range map[string]int{"main": 160, "question": 160, "conductor": 160, "board": 160, "telemetry": 160, "narrow": 80} {
		cells := draftCells(t, name, w)
		if len(cells) != 44 {
			t.Errorf("%s has %d lines", name, len(cells))
		}
		for y, row := range cells {
			for x, c := range row {
				if c.ch != " " && c.fg == "-" {
					t.Errorf("%s line %d column %d: %v has no colour", name, y+1, x+1, c)
				}
			}
		}
	}
}
