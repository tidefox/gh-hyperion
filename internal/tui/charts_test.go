package tui

import (
	"slices"
	"testing"
)

// chartText is a chart's lines without their colours.
func chartText(rows [][]seg) []string {
	var out []string
	for _, row := range rows {
		s := ""
		for _, c := range row {
			s += c.s
		}
		out = append(out, s)
	}
	return out
}

func TestAreaChartDrawsGapsAndValues(t *testing.T) {
	off := []float64{9, 9, 9, 9, 9} // no line of pace
	for _, c := range []struct {
		glyphs Glyphs
		want   []string
	}{
		{NerdGlyphs(), []string{"    \u2588", "  \u2581\u2588\u2588"}},
		{PlainGlyphs(), []string{"    #", "  .##"}},
	} {
		got := chartText(NewTheme(c.glyphs).areaChart([]float64{0, gap, 0.01, 0.5, 1}, off, 1, 2))
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.glyphs.Name, got, c.want)
		}
	}
}

func TestAreaChartDrawsTheLineOfEvenPace(t *testing.T) {
	// The line is drawn over a full cell and over a gap, in every second cell, and not over a
	// cell filled in part.
	got := chartText(NewTheme(PlainGlyphs()).areaChart([]float64{1, 1, gap, gap, 0.2}, []float64{0.3, 0.4, 0.6, 0.7, 0.1}, 1, 2))
	if want := []string{"##-  ", "-#  ."}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestSpark(t *testing.T) {
	nerd, ascii := NewTheme(NerdGlyphs()), NewTheme(PlainGlyphs())
	for _, c := range []struct{ got, want string }{
		{nerd.spark([]float64{gap, 0, 1, 2}, 2), "  \u2581 \u2584 \u2588"},
		{nerd.spark([]float64{0, 0}, 8), "\u2581 \u2581"},
		{ascii.spark([]float64{gap, 0, 0.1, 4, 8}, 8), "  _ . : #"}, // a gap and a zero never look alike
	} {
		if c.got != c.want {
			t.Errorf("%q, want %q", c.got, c.want)
		}
	}
}

func TestSparkTopIsTheNextRoundNumber(t *testing.T) {
	for _, c := range []struct {
		values      []float64
		least, want float64
	}{
		{[]float64{4, 15, 9}, 8, 15}, {[]float64{16}, 8, 20}, {[]float64{gap, 3}, 8, 8}, {[]float64{5.5}, 0, 6},
		{[]float64{0.9}, 0, 1}, {[]float64{42}, 60, 60}, {[]float64{61}, 60, 80}, {[]float64{gap, 0}, 0, 1}, {[]float64{0.85}, 1, 1},
	} {
		if got := sparkTop(c.values, c.least); got < c.want-1e-9 || got > c.want+1e-9 {
			t.Errorf("sparkTop(%v, %v) = %v, want %v", c.values, c.least, got, c.want)
		}
	}
}

func TestHBar(t *testing.T) {
	nerd, ascii := NewTheme(NerdGlyphs()), NewTheme(PlainGlyphs())
	for _, c := range []struct{ got, want string }{
		{nerd.hbar(1, 3).s, "\u2588\u2588\u2588"},
		{nerd.hbar(0.001, 3).s, "\u2588"},
		{nerd.hbar(0, 3).s, ""},
		{ascii.hbar(0.5, 4).s, "##"},
		{ascii.hbar(2, 4).s, "####"},
	} {
		if c.got != c.want {
			t.Errorf("%q, want %q", c.got, c.want)
		}
	}
}
