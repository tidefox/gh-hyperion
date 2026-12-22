package tui

import (
	"math/rand/v2"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

func hexRGB(t *testing.T, c lipgloss.Color) rgb {
	t.Helper()
	v, ok := parseColour(string(c))
	if !ok {
		t.Fatalf("not a hex colour: %q", c)
	}
	return v
}

func checkContrast(t *testing.T, name string, p Palette) {
	t.Helper()
	for text, surfaces := range p.drawnOn() {
		for _, s := range surfaces {
			if r := contrast(hexRGB(t, text), hexRGB(t, s)); r < minContrast {
				t.Errorf("%s: %s on %s is %.2f:1", name, text, s, r)
			}
		}
	}
}

func colours(t *testing.T, bg, fg lipgloss.Color, ansi ...lipgloss.Color) termColours {
	t.Helper()
	c := termColours{bg: hexRGB(t, bg), fg: hexRGB(t, fg)}
	for i, a := range ansi {
		c.ansi[i+1] = hexRGB(t, a)
	}
	return c
}

func TestDerivedTextReachesContrast(t *testing.T) {
	for name, c := range map[string]termColours{
		"dark":  colours(t, "#101216", "#c8ccd4", "#e06c75", "#98c379", "#e5c07b", "#61afef", "#c678dd", "#56b6c2"),
		"light": colours(t, "#fdf6e3", "#657b83", "#dc322f", "#859900", "#b58900", "#268bd2", "#d33682", "#2aa198"),
		"grey":  colours(t, "#777777", "#808080", "#800000", "#008000", "#808000", "#000080", "#800080", "#008080"),
	} {
		checkContrast(t, name, derive(c))
	}
	r := rand.New(rand.NewPCG(1, 2))
	random := func() rgb { return rgb{uint8(r.IntN(256)), uint8(r.IntN(256)), uint8(r.IntN(256))} }
	for range 300 {
		c := termColours{bg: random(), fg: random()}
		for i := 1; i < len(c.ansi); i++ {
			c.ansi[i] = random()
		}
		checkContrast(t, "random on "+string(c.bg.hex()), derive(c))
		if t.Failed() {
			return
		}
	}
}

func TestDeriveMixesFromTheAnswer(t *testing.T) {
	c := colours(t, "#000000", "#ffffff", "#ff0000", "#00ff00", "#ffff00", "#0000ff", "#ff00ff", "#00ffff")
	p := derive(c)
	for name, got := range map[string][2]lipgloss.Color{
		"background": {p.Background, "#000000"},
		"panel":      {p.Panel, "#080808"},
		"raised":     {p.Raised, "#121212"},
		"selected":   {p.Selected, "#00002e"},
		"added":      {p.Added, "#002900"},
		"removed":    {p.Removed, "#2e0000"},
		"text":       {p.Text, "#ffffff"},
		"secondary":  {p.Secondary, "#e3e3e3"},
		"dim":        {p.Dim, "#969696"},
		// half red, half yellow in OKLab: not the sRGB average, #ff8000
		"orange": {p.Orange, halfOklab(c.ansi[1], c.ansi[3]).hex()},
	} {
		if got[0] != got[1] {
			t.Errorf("%s is %s, want %s", name, got[0], got[1])
		}
	}
	o := hexRGB(t, p.Orange)
	if o.r < 240 || o.g < 130 || o.g > 180 || o.b > 60 {
		t.Errorf("orange is %s", p.Orange)
	}
	if p.NeedsYouSurface == p.Background {
		t.Error("needs you has no surface")
	}
}

func TestOklabRoundTrip(t *testing.T) {
	for _, c := range []rgb{black, white, {200, 30, 90}, {1, 2, 3}} {
		if got := halfOklab(c, c); got != c {
			t.Errorf("%v came back as %v", c, got)
		}
	}
}
