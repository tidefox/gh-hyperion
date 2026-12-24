package tui

import (
	"fmt"
	"image/color"
	"maps"
	"os"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
)

// Colour is a palette colour as written: "#rrggbb", or an ANSI number. "" is no colour.
type Colour string

// Color is c as lipgloss draws it.
func (c Colour) Color() color.Color { return lipgloss.Color(string(c)) }

// Palette is the design's named colours (docs/ui-design.md, "Colour"). A colour has one
// meaning. An empty one is not drawn.
type Palette struct {
	// Surfaces, and the border.
	Background, Panel, Raised, Selected, NeedsYouSurface, Added, Removed, Border Colour
	// Text.
	Text, Secondary, Dim Colour
	// Blue is Hyperion's own, Orange is what needs the operator and nothing else, Green passed
	// or added, Red failed or removed. Local is a check on this machine, Cloud one of CI.
	Blue, Orange, Green, Red, Local, Cloud Colour
}

// drawnOn pairs each text colour with the surfaces it is drawn on, where it reaches
// minContrast. A view that draws one on another surface adds the pair here and in derive.
func (p Palette) drawnOn() map[Colour][]Colour {
	plain := []Colour{p.Background, p.Panel, p.Raised, p.Selected}
	on := map[Colour][]Colour{}
	add := func(text Colour, extra ...Colour) {
		on[text] = append(append(on[text], plain...), extra...)
	}
	add(p.Text, p.NeedsYouSurface, p.Added, p.Removed)
	add(p.Secondary, p.NeedsYouSurface, p.Added, p.Removed)
	add(p.Dim, p.NeedsYouSurface)
	add(p.Blue)
	add(p.Orange, p.NeedsYouSurface)
	add(p.Green, p.NeedsYouSurface, p.Added)
	add(p.Red, p.NeedsYouSurface, p.Removed)
	add(p.Local, p.NeedsYouSurface)
	add(p.Cloud, p.NeedsYouSurface)
	return on
}

// ansiPalette is the colours used when the terminal does not say what its own are: the 16
// ANSI colours, yellow for needs you, and no filled surfaces.
func ansiPalette() Palette {
	return Palette{
		Border: "8", Dim: "8",
		// The bright blue: headings are in it, and the other is hard to read on black.
		Blue: "12", Orange: "3", Green: "2", Red: "1", Local: "6", Cloud: "5",
	}
}

// tidefoxBlue is the built-in theme, exactly as docs/ui-design.md gives it.
func tidefoxBlue() Palette {
	return Palette{
		Background: "#141414", Panel: "#242424", Raised: "#333333", Selected: "#2d3951",
		NeedsYouSurface: "#493729", Added: "#313d24", Removed: "#3b2424", Border: "#5b5b5b",
		Text: "#f2f2f2", Secondary: "#d9d9d9", Dim: "#a6a6a6",
		Blue: "#73a2ff", Orange: "#f2a56d", Green: "#a5e366", Red: "#f18787",
		Local: "#5fd3d3", Cloud: "#cf9bf5",
	}
}

// namedThemes are the themes --theme takes.
var namedThemes = map[string]func() Palette{"tidefox-blue": tidefoxBlue}

// ThemeNames lists the built-in themes.
func ThemeNames() []string { return slices.Sorted(maps.Keys(namedThemes)) }

// NamedTheme is a built-in theme around a glyph set.
func NamedTheme(name string, g Glyphs) (Theme, error) {
	p, ok := namedThemes[name]
	if !ok {
		return Theme{}, fmt.Errorf("unknown theme %q: the themes are %s", name, strings.Join(ThemeNames(), ", "))
	}
	t := themeFrom(p(), g)
	t.Paint = true
	return t, nil
}

// Theme is every style the UI draws with.
type Theme struct {
	Colours Palette
	Glyphs  Glyphs
	// Auto has Run ask the terminal for its colours and derive the theme from the answer.
	Auto bool
	// Paint has Run fill the screen with Background and Text: a named theme's text is made
	// for its own background, not the terminal's.
	Paint bool

	Title    lipgloss.Style // the header's name
	Muted    lipgloss.Style // secondary text: ages, counts, hints
	Group    lipgloss.Style // a group header row
	Item     lipgloss.Style // an item row
	Selected lipgloss.Style // the row under the cursor
	NeedsYou lipgloss.Style // something that needs the operator
	Alarm    lipgloss.Style // something that failed
	Good     lipgloss.Style
	Warn     lipgloss.Style // worth a look; no colour, since orange means needs you
	Rule     lipgloss.Style // the line between the list and the sidebar
	Key      lipgloss.Style // a key in the hint line
}

// Glyphs is the set of marks the UI draws. A Nerd Font set looks best; the plain set is ASCII
// and works on any terminal and font.
type Glyphs struct {
	Name      string
	Expanded  string
	Collapsed string
	Cursor    string
	Alarm     string
	Stale     string
	Rule      string
	Edge      string // a rule at the left edge of its cell, so that nothing shows beside it
	Ellipsis  string
	Move      string // the hint for the arrow keys up and down
	MoveAll   string // ...for all four
	// The top line's marks: items that need the operator, CI passed, failed and running, and
	// the parts of a quota bar with its mark at even pace.
	NeedsYou, Pass, Fail, Pending, BarFull, BarEmpty, Pace string
	// Review is an item to approve; NeedsYou beside it is one that is blocked. Local and Cloud
	// are where a check runs.
	Review, Local, Cloud string
	// Open is a step not begun or something at rest, Back the way to the view before, Line a
	// ruled line's cell, and Minus stands before a count of removed lines.
	Open, Back, Line, Minus string
	// Group maps a view group's name to its mark; Other is for a name it does not know.
	Group map[string]string
	Other string
}

// NerdGlyphs uses Nerd Font private-use code points.
func NerdGlyphs() Glyphs {
	return Glyphs{
		Name:      "nerd",
		Expanded:  "\u25be", // ▾
		Collapsed: "\u25b8", // ▸
		Cursor:    "\u258c", // ▌
		Alarm:     "\uf071", //
		Stale:     "\uf017", //
		Rule:      "\u2502", // │
		Edge:      "\u258f", // ▏
		Ellipsis:  "\u2026", // …
		Move:      "\u2191\u2193",
		MoveAll:   "\u2190\u2192\u2191\u2193",
		NeedsYou:  "\u25c6", // ◆
		Review:    "\u25c7", // ◇
		Local:     "\u2302", // ⌂
		Cloud:     "\u2601", // ☁
		Pass:      "\u2713", // ✓
		Fail:      "\u2715", // ✕
		Pending:   "\u25cf", // ●
		BarFull:   "\u2501", // ━
		BarEmpty:  "\u2501", // ━, in the border's colour
		Pace:      "\u2503", // ┃
		Open:      "\u25cb", // ○
		Back:      "\u2039", // ‹
		Line:      "\u2500", // ─
		Minus:     "\u2212", // −
		Group: map[string]string{
			"Needs you": "\uf0f3", //
			"Working":   "\uf013", //
			"In review": "\uf06e", //
			"Ready":     "\uf00c", //
			"Inbox":     "\uf01c", //
		},
		Other: "\uf111", //
	}
}

// PlainGlyphs is ASCII only.
func PlainGlyphs() Glyphs {
	return Glyphs{
		Name:      "plain",
		Expanded:  "v",
		Collapsed: ">",
		Cursor:    ">",
		Alarm:     "!",
		Stale:     "~",
		Rule:      "|",
		Edge:      "|",
		Ellipsis:  "~",
		Move:      "up/down",
		MoveAll:   "arrows",
		NeedsYou:  "!",
		Review:    "?",
		Local:     "=",
		Cloud:     "%",
		Pass:      "ok",
		Fail:      "FAIL",
		Pending:   "running",
		BarFull:   "#",
		BarEmpty:  ".",
		Pace:      "|",
		Open:      "o",
		Back:      "<",
		Line:      "-",
		Minus:     "-",
		Group: map[string]string{
			"Needs you": "!",
			"Working":   "*",
			"In review": "?",
			"Ready":     "+",
			"Inbox":     "-",
		},
		Other: "-",
	}
}

// GlyphsFor picks the glyph set for a terminal. plain forces ASCII; otherwise HYP_UI_GLYPHS
// ("nerd" or "plain") decides, and with neither set a Linux console or a dumb terminal, which
// have no Nerd Font, get ASCII. getenv is os.Getenv when nil.
func GlyphsFor(plain bool, getenv func(string) string) Glyphs {
	if getenv == nil {
		getenv = os.Getenv
	}
	switch strings.ToLower(getenv("HYP_UI_GLYPHS")) {
	case "plain":
		return PlainGlyphs()
	case "nerd":
		if !plain {
			return NerdGlyphs()
		}
	}
	if plain {
		return PlainGlyphs()
	}
	switch getenv("TERM") {
	case "", "linux", "dumb":
		return PlainGlyphs()
	}
	return NerdGlyphs()
}

// cell is a mark in one cell: the plain set says a result in a word, which a run of marks has
// no room for.
func (g Glyphs) cell(mark string) string {
	if g.Name == "plain" {
		switch mark {
		case g.Pass:
			return "+"
		case g.Fail:
			return "x"
		case g.Pending:
			return "*"
		}
	}
	return mark
}

// NewTheme builds the theme of the 16 ANSI colours around a glyph set.
func NewTheme(g Glyphs) Theme { return themeFrom(ansiPalette(), g) }

// themeFrom builds the styles from a palette. An empty palette leaves marks and bold only.
func themeFrom(p Palette, g Glyphs) Theme {
	fg := func(c Colour) lipgloss.Style {
		if c == "" {
			return lipgloss.NewStyle()
		}
		return lipgloss.NewStyle().Foreground(c.Color())
	}
	selected := fg(p.Blue).Bold(true)
	if p.Selected != "" {
		selected = selected.Background(p.Selected.Color())
	}
	return Theme{
		Colours:  p,
		Glyphs:   g,
		Title:    fg(p.Blue).Bold(true),
		Muted:    fg(p.Dim),
		Group:    fg(p.Blue).Bold(true),
		Item:     lipgloss.NewStyle(),
		Selected: selected,
		NeedsYou: fg(p.Orange).Bold(true),
		Alarm:    fg(p.Red),
		Good:     fg(p.Green),
		Warn:     lipgloss.NewStyle().Bold(true),
		Rule:     fg(p.Border),
		Key:      lipgloss.NewStyle().Bold(true),
	}
}
