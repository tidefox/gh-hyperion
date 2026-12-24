package tui

import "strconv"

// Where a check runs (docs/ui-design.md, "Local and cloud checks"): on this machine, as a lane's
// full verify, or in the cloud, as the pull request's CI. Each has its own colour, mark and word
// on every view. Passed is green and failed red for both: the mark then says which it was.

type checkPlace int

const (
	noCheck checkPlace = iota
	localCheck
	cloudCheck
)

// localVerify names the project's verify command, which a lane runs on this machine.
const localVerify = "Local verify"

func (t Theme) local(s string) seg { return seg{s: s, fg: t.Colours.Local} }
func (t Theme) cloud(s string) seg { return seg{s: s, fg: t.Colours.Cloud} }

// ran is a text in the colour of a check under way there; one of no check is Hyperion's blue.
func (t Theme) ran(at checkPlace, s string) seg {
	switch at {
	case localCheck:
		return t.local(s)
	case cloudCheck:
		return t.cloud(s)
	}
	return t.blue(s)
}

// placeMark is the mark of where a check runs, in its colour.
func (t Theme) placeMark(at checkPlace) seg {
	switch at {
	case localCheck:
		return t.local(t.Glyphs.Local)
	case cloudCheck:
		return t.cloud(t.Glyphs.Cloud)
	}
	return seg{}
}

// placed puts the place's mark before a text, in the text's colour.
func (t Theme) placed(at checkPlace, s seg) seg {
	if mark := t.placeMark(at); mark.s != "" {
		s.s = mark.s + " " + s.s
	}
	return s
}

// levelHigh and levelFull are the shares from which a meter's colour changes.
const (
	levelHigh = 0.75
	levelFull = 0.9
)

// level is the colour of a meter that fills up: Hyperion's blue while there is room, the text's own
// from three quarters on, and red when it is nearly full.
func (t Theme) level(share float64) Colour {
	switch {
	case share >= levelFull:
		return t.Colours.Red
	case share >= levelHigh:
		return t.Colours.Text
	}
	return t.Colours.Blue
}

// levelText is a figure in the look of its level.
func (t Theme) levelText(share float64, s string) seg {
	switch {
	case share >= levelFull:
		return t.red(s).strong()
	case share >= levelHigh:
		return t.bold(s)
	}
	return t.text(s)
}

// head is a heading: of a view, a column, a group or a section. sub is one under it.
func (t Theme) head(s string) seg { return t.blue(s).strong() }
func (t Theme) sub(s string) seg  { return t.blue(s) }

// changed is the lines added and removed, each in its colour; none is quiet.
func (t Theme) changed(added, removed int) []seg {
	plus, minus := t.green("+"+strconv.Itoa(added)), t.red(t.Glyphs.Minus+strconv.Itoa(removed))
	if added == 0 {
		plus.fg = t.Colours.Dim
	}
	if removed == 0 {
		minus.fg = t.Colours.Dim
	}
	return []seg{plus, t.text(" "), minus}
}

// pathSegs is a path that was cut to its room, its directory quieter than its name.
func (t Theme) pathSegs(s string) []seg {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '/' {
			return []seg{t.dim(s[:i+1]), t.text(s[i+1:])}
		}
	}
	return []seg{t.text(s)}
}

// checkCounts is how many checks run or ran at each place, in at most w cells: without the words
// where they do not fit.
func (t Theme) checkCounts(local, cloud, w int) []seg {
	draw := func(words bool) (out []seg) {
		for _, c := range []struct {
			at   checkPlace
			n    int
			word string
		}{{localCheck, local, " local"}, {cloudCheck, cloud, " CI"}} {
			if c.n == 0 {
				continue
			}
			if !words {
				c.word = ""
			}
			out = append(out, t.text("  "), t.placed(c.at, t.ran(c.at, strconv.Itoa(c.n)+c.word)))
		}
		return out
	}
	if out := draw(true); segsWidth(out) <= w {
		return out
	}
	return draw(false)
}
