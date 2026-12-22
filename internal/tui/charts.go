package tui

import (
	"math"
	"strings"
)

// The Telemetry view's charts, in block characters, with an ASCII form for the plain glyphs.
// A value that is not known is NaN and draws as a space: a gap. A measured zero draws as a
// baseline, so the two never look alike.

var gap = math.NaN()

// chartGlyphs is what the charts draw with.
type chartGlyphs struct {
	levels []rune // of one cell, from the lowest to full
	zero   rune
	mark   rune     // the line of even pace
	parts  []string // a horizontal bar's last cell, from the least to full
}

func (t Theme) chartGlyphs() chartGlyphs {
	if t.Glyphs.Name == "plain" {
		return chartGlyphs{levels: []rune(".:#"), zero: '_', mark: '-', parts: []string{"#"}}
	}
	return chartGlyphs{
		levels: []rune("\u2581\u2582\u2583\u2584\u2585\u2586\u2587\u2588"),
		zero:   '\u2581', mark: '\u2500',
		parts: []string{"\u258f", "\u258e", "\u258d", "\u258c", "\u258b", "\u258a", "\u2589", "\u2588"},
	}
}

// columns draws one column per value, rows cells high, top row first; full is the value that
// fills a column. A column with a mark has the line drawn at the mark's height, over the bar.
// In block characters a measured zero is the lowest level and any other value stands higher.
func (t Theme) columnChart(values, marks []float64, full float64, rows int) []string {
	g := t.chartGlyphs()
	n := len(g.levels)
	// The blocks' lowest level is the zero's own, so a value takes a higher one.
	least := 1
	if g.levels[0] == g.zero {
		least = 2
	}
	out := make([]strings.Builder, rows)
	for i, v := range values {
		filled := 0
		if !math.IsNaN(v) && v > 0 && full > 0 {
			filled = max(least, min(int(math.Round(v/full*float64(rows*n))), rows*n))
		}
		mark := -1
		if i < len(marks) && !math.IsNaN(marks[i]) && full > 0 {
			mark = max(0, min(int(marks[i]/full*float64(rows)), rows-1))
		}
		for row := range rows {
			level := rows - 1 - row // from the bottom
			cell := ' '
			switch in := filled - level*n; {
			case level == mark:
				cell = g.mark
			case in > 0:
				cell = g.levels[min(in, n)-1]
			case level == 0 && v == 0:
				cell = g.zero
			}
			out[row].WriteRune(cell)
		}
	}
	lines := make([]string, rows)
	for i := range out {
		lines[i] = out[i].String()
	}
	return lines
}

// spark draws values as one cell each, as high as its share of the largest.
func (t Theme) spark(values []float64) string {
	top := 0.0
	for _, v := range values {
		if !math.IsNaN(v) {
			top = max(top, v)
		}
	}
	return t.columnChart(values, nil, top, 1)[0]
}

// hbar is a bar of share (0 to 1) of cells. Any share above zero shows.
func (t Theme) hbar(share float64, cells int) string {
	g := t.chartGlyphs()
	n := len(g.parts)
	filled := max(0, min(int(math.Round(share*float64(cells*n))), cells*n))
	if share > 0 {
		filled = max(1, filled)
	}
	s := strings.Repeat(g.parts[n-1], filled/n)
	if rest := filled % n; rest > 0 {
		s += g.parts[rest-1]
	}
	return s
}
