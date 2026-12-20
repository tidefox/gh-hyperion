package tui

import (
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// The theme draws with the terminal's own sixteen ANSI colours, so it follows whatever palette
// the operator's terminal is set to, plus one accent that marks the selection and the title.
// Nothing else is coloured: no truecolor, no per-state rainbow.
const (
	ansiRed    = lipgloss.Color("1")
	ansiGreen  = lipgloss.Color("2")
	ansiYellow = lipgloss.Color("3")
	ansiGrey   = lipgloss.Color("8") // bright black: secondary text
)

// accentColor is the one colour that is not one of the sixteen: a soft blue that terminals
// with fewer colours map to their nearest.
const accentColor = lipgloss.Color("#5f87ff")

// Theme is every style the UI draws with.
type Theme struct {
	Accent lipgloss.Color
	Glyphs Glyphs

	Title    lipgloss.Style // the header's name
	Muted    lipgloss.Style // secondary text: ages, counts, hints
	Group    lipgloss.Style // a group header row
	Item     lipgloss.Style // an item row
	Selected lipgloss.Style // the row under the cursor
	Alarm    lipgloss.Style // something that needs the operator
	Good     lipgloss.Style
	Warn     lipgloss.Style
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
	Ellipsis  string
	Move      string // the hint for the arrow keys
	// Group maps a view group's name to its mark; Other is for a name it does not know.
	Group map[string]string
	Other string
}

// NerdGlyphs uses Nerd Font private-use code points.
func NerdGlyphs() Glyphs {
	return Glyphs{
		Name:      "nerd",
		Expanded:  "\uf078", //
		Collapsed: "\uf054", //
		Cursor:    "\u258c", // ▌
		Alarm:     "\uf071", //
		Stale:     "\uf017", //
		Rule:      "\u2502", // │
		Ellipsis:  "\u2026", // …
		Move:      "\u2191\u2193",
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
		Ellipsis:  "~",
		Move:      "up/down",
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

// NewTheme builds the theme around a glyph set.
func NewTheme(g Glyphs) Theme {
	return Theme{
		Accent:   accentColor,
		Glyphs:   g,
		Title:    lipgloss.NewStyle().Bold(true).Foreground(accentColor),
		Muted:    lipgloss.NewStyle().Foreground(ansiGrey),
		Group:    lipgloss.NewStyle().Bold(true),
		Item:     lipgloss.NewStyle(),
		Selected: lipgloss.NewStyle().Bold(true).Foreground(accentColor),
		Alarm:    lipgloss.NewStyle().Foreground(ansiRed),
		Good:     lipgloss.NewStyle().Foreground(ansiGreen),
		Warn:     lipgloss.NewStyle().Foreground(ansiYellow),
		Rule:     lipgloss.NewStyle().Foreground(ansiGrey),
		Key:      lipgloss.NewStyle().Bold(true),
	}
}

// groupMark is the glyph for a group, and the style it is drawn in.
func (t Theme) groupMark(name string) string {
	if m, ok := t.Glyphs.Group[name]; ok {
		return m
	}
	return t.Glyphs.Other
}
