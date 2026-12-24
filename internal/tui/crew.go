package tui

import (
	"strings"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// Who works an item: the harness its lane runs, the model and the effort.

// harnessNames are the harnesses as said, by the name in a lane's record or a commit's trailer.
var harnessNames = map[string]string{
	"claude": "Claude Code", "claude-code": "Claude Code",
	"agy": "Antigravity", "codex": "Codex", "opencode": "OpenCode",
}

// harnessName is a harness as said; one it does not know is as it is.
func harnessName(s string) string {
	if n := harnessNames[s]; n != "" {
		return n
	}
	return clean(s)
}

// harnessShort is a harness' name where the whole one has no room.
var harnessShort = map[string]string{"Claude Code": "Claude", "Antigravity": "Agy"}

type crew struct{ harness, model, effort string }

// crewOf is who works the item: of its latest run, else of the lane's record.
func (m Model) crewOf(it view.Item) crew {
	var c crew
	if r := it.Telemetry; r != nil {
		c = crew{r.Harness, r.Model, r.Effort}
	}
	for _, l := range m.v.Lanes {
		if l.Item == it.ID {
			c.harness, c.model = orElse(c.harness, l.Harness), orElse(c.model, l.Model)
		}
	}
	return crew{harnessName(c.harness), shortModel(clean(c.model)), clean(c.effort)}
}

// ends is the crew as the two ends of a line of w cells: the harness, the effort and, flush at the
// right, the model. Where they do not fit, the effort goes first, then the harness is shortened.
func (c crew) ends(t Theme, w int) (left, right []seg) {
	if c.model != "" {
		right = []seg{t.second(c.model)}
	}
	for _, parts := range [][]string{{c.harness, c.effort}, {c.harness}, {harnessShort[c.harness]}} {
		var out []seg
		for _, s := range parts {
			if s == "" {
				continue
			}
			if len(out) > 0 {
				out = append(out, t.text("  "))
			}
			out = append(out, t.dim(s))
		}
		if segsWidth(out)+2+segsWidth(right) <= w {
			return out, right
		}
	}
	return nil, t.cutSegs(right, w)
}

// segs is as much of the crew as w cells hold: without the effort first, then without the harness.
// It is nil when nothing is known or fits.
func (c crew) segs(t Theme, w int) []seg {
	for _, parts := range [][]string{{c.harness, c.model, c.effort}, {c.harness, c.model}, {c.model, c.effort}, {c.model}, {c.harness}} {
		var out []seg
		for i, s := range parts {
			if s == "" {
				continue
			}
			if len(out) > 0 {
				out = append(out, t.text("  "))
			}
			if s == c.model && i < 2 {
				out = append(out, t.second(s))
			} else {
				out = append(out, t.dim(s))
			}
		}
		if n := segsWidth(out); n > 0 && n <= w && strings.TrimSpace(strings.Join(parts, "")) != "" {
			return out
		}
	}
	return nil
}
