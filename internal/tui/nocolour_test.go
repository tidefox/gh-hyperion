package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// Under NO_COLOR a bar's empty cells have a mark of their own.
func TestAMeterIsReadWithoutColour(t *testing.T) {
	th := themeFrom(Palette{}, NerdGlyphs())
	draw := func(share float64) string { return ansi.Strip(th.line(12, "", th.meter(12, share, "", -1), nil)) }
	if got, want := draw(0.25), strings.Repeat("━", 3)+strings.Repeat("·", 9); got != want {
		t.Errorf("a quarter is %q, want %q", got, want)
	}
	if draw(0.05) == draw(0.95) {
		t.Errorf("an empty bar and a full one are both %q", draw(0.05))
	}
}
