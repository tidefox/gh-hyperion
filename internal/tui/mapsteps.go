package tui

import (
	"path"
	"slices"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The steps of a lane (docs/ui-design.md, "Map"): what it did, in the few words that tell the work
// apart. A stream has a hundred calls and more; reads in a row are one step, and so are edits, and
// what only thinks or talks is none. The map draws them along the lane's track close up, and the
// panel beside it lists the latest.

type stepState int

const (
	stepDid stepState = iota
	stepBroke
	stepRuns
	stepAsks
	stepWaits // for something that has not begun
)

// laneStep is one step. began is of one that still runs, whose time is counted as it is drawn.
type laneStep struct {
	state       stepState
	title, note string
	took        time.Duration
	began       time.Time
	at          checkPlace // of a check: where it runs
	need        need       // of one that waits for the operator
	edited      *diffStat  // of edits: the lines its note counts
}

// stepClass is what a block is a step of; blocks of one class in a row are one step.
type stepClass int

const (
	stepOfNone stepClass = iota // no step, and no end of one
	stepOfLooks
	stepOfEdits
	stepOfTests
	stepOfCommands
	stepAlone
)

// stepReader words the steps of one lane.
type stepReader struct{ m Model }

func newStepReader(t Theme, worktree, verify string) stepReader {
	return stepReader{Model{theme: t, dir: worktree, verify: verify}}
}

func (r stepReader) class(b LaneBlock) stepClass {
	switch b.Kind {
	case BlockTurn:
		if b.Text == "claim" {
			return stepOfNone
		}
		return stepAlone
	case BlockCard:
		if endedWell(b) {
			return stepOfNone
		}
		return stepAlone
	case BlockEvent:
		return stepAlone
	case BlockTool:
	default:
		return stepOfNone
	}
	cmd := b.command
	switch {
	case b.Status == ToolRunning, b.Status == ToolDenied, b.background, r.m.isVerify(b):
		return stepAlone
	case cmd != nil && !broken(b) && onlyStages(*cmd): // the commit after it says so
		return stepOfNone
	case looks(b): // a file that is not there is no step of its own
		return stepOfLooks
	case broken(b), cmd != nil && b.committed:
		return stepAlone
	case toolClass(b.Tool) == classEdit:
		return stepOfEdits
	case cmd != nil && cmd.Work == view.WorkTest:
		return stepOfTests
	}
	return stepOfCommands
}

// onlyStages says whether a command line does no more than git add.
func onlyStages(c shell) bool {
	return len(c.Parts) > 0 && !slices.ContainsFunc(c.Parts, func(p string) bool { return !strings.HasPrefix(p, "git add") })
}

// steps is what the blocks say was done, the oldest first.
func (r stepReader) steps(blocks []LaneBlock) []laneStep {
	var out []laneStep
	for i := 0; i < len(blocks); {
		c := r.class(blocks[i])
		if c == stepOfNone {
			i++
			continue
		}
		run := []LaneBlock{blocks[i]}
		for i++; i < len(blocks) && c != stepAlone; i++ {
			n := r.class(blocks[i])
			if n == c {
				run = append(run, blocks[i])
			} else if n != stepOfNone {
				break
			}
		}
		out = append(out, r.step(c, run))
	}
	return out
}

func (r stepReader) step(c stepClass, run []LaneBlock) laneStep {
	first, last := run[0], run[len(run)-1]
	s := laneStep{}
	for _, b := range run { // what lay between them was the model's own time
		if !b.Started.IsZero() && b.Ended.After(b.Started) {
			s.took += b.Ended.Sub(b.Started)
		}
	}
	switch c {
	case stepOfLooks:
		t := r.m.tally(run)
		s.title = "Looked around"
		var parts []string
		if n := len(t.files); n > 0 {
			s.title = "Read " + plural(n, "file", "files")
		} else if t.searches > 0 {
			s.title = "Searched"
		}
		if t.searches > 1 || t.searches > 0 && len(t.files) > 0 {
			parts = append(parts, plural(t.searches, "search", "searches"))
		}
		if in := t.where(false); in != "" {
			parts = append(parts, in)
		}
		s.note = strings.Join(parts, ", ")
	case stepOfEdits:
		files, wrote, added, removed := map[string]bool{}, true, 0, 0
		for _, b := range run {
			files[b.path] = true
			wrote = wrote && b.created
			added, removed = added+b.Added, removed+b.Removed
		}
		verb := "Edited "
		if wrote {
			verb = "Wrote "
		}
		s.title = verb + plural(len(files), "file", "files")
		if len(files) == 1 && first.path != "" {
			s.title = verb + path.Base(first.path)
		}
		s.note = r.m.theme.lineCounts(added, removed)
		s.edited = &diffStat{added, removed}
	case stepOfTests:
		s.title, s.note = testName(last), "passed"
		if len(run) > 1 {
			s.title = "Ran " + plural(len(run), "check", "checks")
		}
		for _, b := range run {
			if b.tested != view.Passed {
				s.note = ""
			}
		}
		if said := oneLineText(lastLine(last.Output)); len(run) == 1 && strings.HasSuffix(said, " passed") {
			s.note = said
		}
	case stepOfCommands:
		s.title = "Ran " + plural(len(run), "command", "commands")
		if len(run) == 1 {
			s.title, s.note = r.command(last), oneLineText(lastLine(last.Output))
		}
	default:
		r.alone(&s, first)
	}
	return s
}

// alone words a block that is a step by itself.
func (r stepReader) alone(s *laneStep, b LaneBlock) {
	said := oneLineText(lastLine(b.Output))
	switch b.Kind {
	case BlockTurn:
		s.title, s.note = "Woken", orElse(wakes[b.Text], strings.ReplaceAll(b.Text, "_", " "))
		return
	case BlockCard:
		s.state, s.title, s.note = stepBroke, "Turn ended early", oneLineText(b.Card[0])
		return
	case BlockEvent:
		s.title = oneLineText(blockLines(b)[0])
		return
	}
	cmd, verify := b.command, r.m.isVerify(b)
	ok := b.Status == ToolOK && !broken(b)
	if verify && !b.hook {
		ok = b.Status == ToolOK && cmd.Verified(r.m.verify, strings.Join(b.Output, "\n"), false) == view.Passed
	}
	switch {
	case verify:
		s.title, s.note, s.at = localVerify, said, localCheck
		if ok {
			s.note = "passed"
		}
	case b.committed && ok:
		s.title, s.note = "Committed", commitSubject(b)
	case cmd != nil && cmd.Work == view.WorkTest:
		s.title, s.note = testName(b), said
	case cmd != nil:
		s.title, s.note = r.command(b), said
	default:
		verb := map[callClass]string{classRead: "Read", classSearch: "Search", classEdit: "Edit"}[toolClass(b.Tool)]
		if b.Status == ToolRunning {
			verb = map[callClass]string{classRead: "Reading", classSearch: "Searching", classEdit: "Editing"}[toolClass(b.Tool)]
		}
		s.title, s.note = strings.TrimSpace(orElse(verb, b.Tool)+" "+path.Base(b.path)), said
		if b.path == "" {
			s.title = orElse(verb, b.Tool)
		}
	}
	switch {
	case b.Status == ToolRunning:
		s.state, s.began, s.note = stepRuns, b.Started, ""
		if in := path.Dir(r.m.inTree(b.path)); b.path != "" && in != "." {
			s.note = in
		}
	case b.background:
		s.note = "goes on in the background"
	case b.Status == ToolNoResult:
		s.note = "no result"
	case b.Status == ToolDenied:
		s.state, s.note = stepBroke, "refused"
	case !ok:
		s.state, s.note = stepBroke, orElse(s.note, "failed")
	}
}

// command is what a command was for, else the command.
func (r stepReader) command(b LaneBlock) string { return orElse(b.desc, b.Text) }

// testName is the part of a command line that tests, without what is around it.
func testName(b LaneBlock) string {
	for _, p := range b.command.Parts {
		if view.ParseCommand(p).Work == view.WorkTest {
			return oneLineText(p)
		}
	}
	return b.Text
}

// stepsOf is the steps of an item's lane, and after them what it waits for now, as far as the
// stream does not say it.
func (m Model) stepsOf(it view.Item) []laneStep {
	f := m.facts[it.ID]
	out := f.steps[:len(f.steps):len(f.steps)]
	runs := len(out) > 0 && out[len(out)-1].state == stepRuns
	add := func(s stepState, title, note string) []laneStep {
		return append(out, laneStep{state: s, title: title, note: clean(note)})
	}
	withCI := func() []laneStep {
		if c := m.ciOf(it); c.state != ciNone {
			return append(out, c.step(m.now()))
		}
		return out
	}
	waits := func(title, note string) []laneStep {
		out = withCI()
		out = add(stepAsks, title, note)
		out[len(out)-1].need = m.needOf(it)
		return out
	}
	switch need := m.needOf(it); {
	case f.answer != "" && it.Status == view.GroupNeedsYou:
		return waits("You answered", f.answer)
	case need == needBlocked && m.asksRuling(it):
		return waits("Blocked: asked you", m.needSays(it))
	case need != needNone:
		return waits(need.word(), m.needSays(it))
	case !f.pathKnown:
		return out
	case f.step == stepCI:
		return withCI()
	case f.parked:
		return add(stepBroke, "Parked", "at a usage limit")
	case f.latest == verifyingNow && !runs:
		out = add(stepRuns, localVerify, "")
		out[len(out)-1].at = localCheck
		return out
	case f.inTurn && !runs:
		return add(stepRuns, "Thinking", f.latest)
	}
	return out
}

// stepMarkOf is a step's mark, in its colour.
func (t Theme) stepMarkOf(s laneStep) seg {
	switch s.state {
	case stepBroke:
		return t.red(t.Glyphs.cell(t.Glyphs.Fail))
	case stepRuns:
		return t.ran(s.at, t.Glyphs.cell(t.Glyphs.Pending))
	case stepAsks:
		return t.needMark(s.need)
	case stepWaits:
		return t.dim(t.Glyphs.Open)
	}
	return t.green(t.Glyphs.cell(t.Glyphs.Pass))
}

// stepTitle is a step's title in the look the view gives it. One of a check says where that runs:
// under way in the place's colour, else with its mark.
func (t Theme) stepTitle(s laneStep, title seg) seg {
	switch {
	case s.state == stepAsks && s.need != needNone:
		title.fg = t.Colours.Orange
	case s.at != noCheck:
		if s.state == stepRuns {
			title.fg = t.ran(s.at, "").fg
		}
		title = t.placed(s.at, title)
	}
	return title
}

// stepNote is a step's note in the view's style, the lines of an edit in their colours.
func (t Theme) stepNote(s laneStep, style func(string) seg) []seg {
	if s.edited != nil {
		return t.changed(s.edited.added, s.edited.removed)
	}
	return []seg{style(clean(s.note))}
}

// stepTime is how long a step took, or has run so far.
func (m Model) stepTime(s laneStep) string {
	if !s.began.IsZero() {
		return clockText(m.now().Sub(s.began))
	}
	if s.took < time.Second {
		return ""
	}
	return tookText(s.took)
}
