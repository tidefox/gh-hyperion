package tui

import (
	"slices"
	"testing"
)

func TestColumnChartDrawsGapsZerosAndValues(t *testing.T) {
	for _, c := range []struct {
		glyphs Glyphs
		want   []string
	}{
		{NerdGlyphs(), []string{"    \u2588", "\u2581 \u2582\u2588\u2588"}},
		{PlainGlyphs(), []string{"    #", "_ .##"}},
	} {
		got := NewTheme(c.glyphs).columnChart([]float64{0, gap, 0.01, 0.5, 1}, nil, 1, 2)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.glyphs.Name, got, c.want)
		}
	}
}

func TestColumnChartDrawsTheLineOfEvenPace(t *testing.T) {
	got := NewTheme(PlainGlyphs()).columnChart([]float64{1, gap, 0.2}, []float64{0.3, 0.6, 0.9}, 1, 2)
	// The line is drawn over a bar and over a gap.
	want := []string{"#--", "- ."}
	if !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestSpark(t *testing.T) {
	th := NewTheme(NerdGlyphs())
	if got, want := th.spark([]float64{gap, 0, 1, 2}), " \u2581\u2584\u2588"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := th.spark([]float64{0, 0}), "\u2581\u2581"; got != want {
		t.Errorf("all zero: %q, want %q", got, want)
	}
}

func TestHBar(t *testing.T) {
	nerd, ascii := NewTheme(NerdGlyphs()), NewTheme(PlainGlyphs())
	for _, c := range []struct {
		got, want string
	}{
		{nerd.hbar(1, 3), "\u2588\u2588\u2588"},
		{nerd.hbar(0.5, 3), "\u2588\u258c"},
		{nerd.hbar(0.001, 3), "\u258f"},
		{nerd.hbar(0, 3), ""},
		{ascii.hbar(0.5, 4), "##"},
		{ascii.hbar(0.01, 4), "#"},
	} {
		if c.got != c.want {
			t.Errorf("%q, want %q", c.got, c.want)
		}
	}
}
