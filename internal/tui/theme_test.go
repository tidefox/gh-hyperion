package tui

import (
	"image/color"
	"os"
	"reflect"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// themeColours is every colour a theme's styles draw with, as text and as filling.
func themeColours(th Theme) (fg, bg map[color.Color]bool) {
	fg, bg = map[color.Color]bool{}, map[color.Color]bool{}
	v := reflect.ValueOf(th)
	for i := 0; i < v.NumField(); i++ {
		st, ok := v.Field(i).Interface().(lipgloss.Style)
		if !ok {
			continue
		}
		if c := st.GetForeground(); c != (lipgloss.NoColor{}) {
			fg[c] = true
		}
		if c := st.GetBackground(); c != (lipgloss.NoColor{}) {
			bg[c] = true
		}
	}
	return fg, bg
}

func TestNoAnswerThemeIsAnsiWithNoFilledSurfaces(t *testing.T) {
	th := NewTheme(NerdGlyphs())
	fg, bg := themeColours(th)
	for c := range fg {
		if _, ok := c.(ansi.BasicColor); !ok {
			t.Errorf("colour %v is not one of the 16 ANSI colours", c)
		}
	}
	p := th.Colours
	if len(bg) != 0 || p.Background+p.Panel+p.Raised+p.Selected+p.NeedsYouSurface+p.Added+p.Removed != "" {
		t.Errorf("surfaces are filled: %v %+v", bg, p)
	}
	if got := th.NeedsYou.GetForeground(); got != lipgloss.Color("3") {
		t.Errorf("needs you is %v, want yellow", got)
	}
}

func TestNamedTheme(t *testing.T) {
	th, err := NamedTheme("tidefox-blue", PlainGlyphs())
	if err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile("../../docs/ui-design.md")
	if err != nil {
		t.Fatal(err)
	}
	v := reflect.ValueOf(th.Colours)
	for i := 0; i < v.NumField(); i++ {
		if hex := v.Field(i).String(); !strings.Contains(string(doc), "`"+hex+"`") {
			t.Errorf("%s is %q, not a value in docs/ui-design.md", v.Type().Field(i).Name, hex)
		}
	}
	want := Palette{
		Background: "#141414", Panel: "#242424", Raised: "#333333", Selected: "#2d3951",
		NeedsYouSurface: "#493729", Added: "#313d24", Removed: "#3b2424", Border: "#5b5b5b",
		Text: "#f2f2f2", Secondary: "#d9d9d9", Dim: "#a6a6a6",
		Blue: "#73a2ff", Orange: "#f2a56d", Green: "#a5e366", Red: "#f18787",
		Local: "#5fd3d3", Cloud: "#cf9bf5",
	}
	if th.Colours != want || !th.Paint {
		t.Errorf("got %+v, paint %v", th.Colours, th.Paint)
	}
	checkContrast(t, "tidefox-blue", th.Colours)

	_, err = NamedTheme("no-such", PlainGlyphs())
	if err == nil || !strings.Contains(err.Error(), "tidefox-blue") {
		t.Errorf("an unknown name: %v, want an error that lists the names", err)
	}
}

func TestPlainGlyphsAreASCIIAndNerdAreNot(t *testing.T) {
	ascii := func(g Glyphs) bool {
		all := []string{g.Expanded, g.Collapsed, g.Cursor, g.Alarm, g.Stale, g.Rule, g.Ellipsis, g.Move, g.Other,
			g.NeedsYou, g.Pass, g.Fail, g.Pending, g.BarFull, g.BarEmpty, g.Pace, g.Open, g.Back, g.Line, g.Minus}
		for _, s := range g.Group {
			all = append(all, s)
		}
		for _, s := range all {
			for _, r := range s {
				if r > 0x7e {
					return false
				}
			}
			if s == "" {
				return false
			}
		}
		return true
	}
	if !ascii(PlainGlyphs()) {
		t.Error("the plain set has a non-ASCII or empty glyph")
	}
	n := NerdGlyphs()
	for name, s := range n.Group {
		if !strings.ContainsFunc(s, func(r rune) bool { return r >= 0xe000 }) {
			t.Errorf("nerd glyph for %s is %q, not a Nerd Font code point", name, s)
		}
	}
	for _, name := range []string{"Needs you", "Working", "In review", "Ready", "Inbox"} {
		if _, ok := n.Group[name]; !ok {
			t.Errorf("no nerd glyph for %s", name)
		}
		if _, ok := PlainGlyphs().Group[name]; !ok {
			t.Errorf("no plain glyph for %s", name)
		}
	}
}

func TestGlyphsFor(t *testing.T) {
	env := func(kv ...string) func(string) string {
		return func(k string) string {
			for i := 0; i+1 < len(kv); i += 2 {
				if kv[i] == k {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	for _, c := range []struct {
		name  string
		plain bool
		env   func(string) string
		want  string
	}{
		{"xterm", false, env("TERM", "xterm-256color"), "nerd"},
		{"flag", true, env("TERM", "xterm-256color"), "plain"},
		{"env plain", false, env("TERM", "xterm", "HYP_UI_GLYPHS", "plain"), "plain"},
		{"env nerd on a console", false, env("TERM", "linux", "HYP_UI_GLYPHS", "nerd"), "nerd"},
		{"flag beats env nerd", true, env("TERM", "xterm", "HYP_UI_GLYPHS", "nerd"), "plain"},
		{"linux console", false, env("TERM", "linux"), "plain"},
		{"dumb", false, env("TERM", "dumb"), "plain"},
		{"no TERM", false, env(), "plain"},
	} {
		if got := GlyphsFor(c.plain, c.env).Name; got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

func TestNerdGlyphsDrawInTheList(t *testing.T) {
	m := New(Options{Theme: NewTheme(NerdGlyphs())})
	defer m.Close()
	m = send(m, viewMsg{v: testView(), changed: true})
	out := plain(m)
	g := NerdGlyphs()
	if !strings.Contains(out, g.NeedsYou+" fix: widget cache") || !strings.Contains(out, g.Open+" docs: widget guide") {
		t.Errorf("the nerd set is not drawn:\n%s", out)
	}
	if strings.Contains(out, g.Expanded) || !strings.Contains(plain(press(m, "g", "enter")), g.Collapsed+" Needs you") {
		t.Errorf("only a folded group has a mark:\n%s", out)
	}
}
