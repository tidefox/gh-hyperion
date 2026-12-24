package tui

import (
	"math"
	"strings"
)

// The Telemetry view's charts, in block characters, with an ASCII form for the plain glyphs.
// A value that is not known is NaN and draws as a space: a gap. In a trend's cells a measured
// zero is a baseline, so the two never look alike.

var gap = math.NaN()

// chartGlyphs is what the charts draw with.
type chartGlyphs struct {
	levels []rune // of one cell, from the lowest to full
	zero   rune   // a measured zero in a trend's cells
	pace   string // the line of even pace
	half   string // the area's sign in its legend
}

func (t Theme) chartGlyphs() chartGlyphs {
	if t.Glyphs.Name == "plain" {
		return chartGlyphs{levels: []rune(".:#"), zero: '_', pace: "-", half: "#"}
	}
	return chartGlyphs{levels: []rune("\u2581\u2582\u2583\u2584\u2585\u2586\u2587\u2588"), zero: '\u2581', pace: "\u00b7", half: "\u2584"}
}

// joined is segs with neighbours in one style made one.
func joined(segs []seg) []seg {
	var out []seg
	for _, s := range segs {
		if n := len(out); n > 0 {
			last := out[n-1]
			last.s = s.s
			if last == s {
				out[n-1].s += s.s
				continue
			}
		}
		out = append(out, s)
	}
	return out
}

// areaChart draws a filled area, one cell wide per value, rows cells high, the top row first;
// full is the value that fills a column. The line of pace has a dot in every second cell, over
// an empty or a full one: a cell filled in part has no room for it.
func (t Theme) areaChart(values, pace []float64, full float64, rows int) [][]seg {
	g, c := t.chartGlyphs(), t.Colours
	n := len(g.levels)
	out := make([][]seg, rows)
	for row := range out {
		level := rows - 1 - row // from the bottom
		for i, v := range values {
			in := 0 // of this cell, in parts of n
			if !math.IsNaN(v) && v > 0 {
				in = max(1, min(int(math.Round(v/full*float64(rows*n))), rows*n)) - level*n
			}
			cell := t.text(" ")
			switch dot := i%2 == 0 && int(pace[i]/full*float64(rows)+1e-9) == level; {
			case dot && in >= n && c.Blue != "":
				cell = seg{s: g.pace, fg: c.Background, on: c.Blue}
			case dot && (in <= 0 || in >= n):
				cell = t.text(g.pace)
			case in > 0:
				cell = t.blue(string(g.levels[min(in, n)-1]))
			}
			out[row] = append(out[row], cell)
		}
		out[row] = joined(out[row])
	}
	return out
}

// spark draws values as cells with a space between, each as high as its share of top. Anything
// above zero shows.
func (t Theme) spark(values []float64, top float64) string {
	g := t.chartGlyphs()
	cells := make([]string, len(values))
	for i, v := range values {
		switch {
		case math.IsNaN(v):
			cells[i] = " "
		case v <= 0:
			cells[i] = string(g.zero)
		default:
			level := max(1, min(int(math.Round(v/top*8)), 8))
			cells[i] = string(g.levels[(level*len(g.levels)+7)/8-1])
		}
	}
	return strings.Join(cells, " ")
}

// trend is spark in a series' colour. A zero is a baseline, as quiet as a rule: nothing of the
// series is in it.
func (t Theme) trend(values []float64, top float64, ink func(string) seg) []seg {
	var out []seg
	for i, r := range []rune(t.spark(values, top)) {
		s := t.text(" ")
		if i%2 == 0 {
			if s = ink(string(r)); values[i/2] <= 0 {
				s = t.border(string(r))
			}
		}
		out = append(out, s)
	}
	return joined(out)
}

// sparkTop is what a trend's full cell stands for: the next round number at or above its
// largest value, and at least least.
func sparkTop(values []float64, least float64) float64 {
	top := least
	for _, v := range values {
		if !math.IsNaN(v) {
			top = max(top, v)
		}
	}
	if top <= 0 {
		return 1
	}
	if top == least {
		return top
	}
	unit := math.Pow(10, math.Floor(math.Log10(top)))
	for _, step := range []float64{1, 1.5, 2, 3, 4, 5, 6, 8} {
		if step*unit >= top {
			return step * unit
		}
	}
	return 10 * unit
}

// hbar is a bar of whole cells, share (0 to 1) of cells. Any share above zero shows.
func (t Theme) hbar(share float64, cells int) seg {
	n := max(0, min(int(math.Round(share*float64(cells))), cells))
	if share > 0 {
		n = max(1, n)
	}
	g := t.chartGlyphs()
	return t.blue(strings.Repeat(string(g.levels[len(g.levels)-1]), n))
}
