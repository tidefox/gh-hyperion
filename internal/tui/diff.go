package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// Diffs (docs/ui-design.md, "Lanes"): an edit's, as the stream's patch gives it, and the
// lane's whole one against its base, which d opens read-only. Neither is ever rebuilt from an
// edit's input: what the stream or git does not say is not shown.

const (
	editPreview = 10      // the lines of an edit's diff shown before it is opened
	editKept    = 2000    // and the most kept of one
	wholeKept   = 20000   // the most lines of a lane's whole diff
	wholeBytes  = 4 << 20 // and the most of git's answer read
)

// The kinds of diffLine besides ' ', '+' and '-'.
const (
	diffGap  = '@' // lines the diff skips
	diffFile = 'F' // the start of a file
	diffNote = 'N'
)

type diffLine struct {
	kind byte
	num  int // the line's number in the new file, a removed line's in the old; 0 when not known
	text string
}

// diffBuilder keeps the first lines of a diff and counts all of them.
type diffBuilder struct {
	keep, more     int
	lines          []diffLine
	added, removed int
	files          []fileDiff // of a whole diff, one for each diffFile line, whose num is its place from 1
	created        bool       // an edit that made its file
}

// fileDiff is one file of a whole diff.
type fileDiff struct {
	name           string
	added, removed int
}

func (d *diffBuilder) add(kind byte, num int, text string) {
	switch kind {
	case '+':
		d.added++
	case '-':
		d.removed++
	}
	if len(d.lines) >= d.keep {
		d.more++
		return
	}
	text = ansi.Truncate(cleanOutput(strings.TrimRight(text, "\r")), outputCells, "...")
	d.lines = append(d.lines, diffLine{kind, num, text})
}

// hunkLine takes a line of a hunk, numbering it from the hunk's next old and new numbers.
func (d *diffBuilder) hunkLine(l string, oldNum, newNum *int) {
	if l == "" {
		return
	}
	next := func(n *int) int {
		v := *n
		if v > 0 {
			*n = v + 1
		}
		return v
	}
	switch l[0] {
	case '+':
		d.add('+', next(newNum), l[1:])
	case '-':
		d.add('-', next(oldNum), l[1:])
	case ' ':
		next(oldNum)
		d.add(' ', next(newNum), l[1:])
	}
}

// editDiff reads the diff of an edit or a write from a stream line's tool_use_result. It says
// false when the line describes none.
func editDiff(line []byte) (diffBuilder, bool) {
	d := diffBuilder{keep: editKept}
	var l struct {
		Result struct {
			Type    string  `json:"type"`
			Content *string `json:"content"`
			Patch   *[]struct {
				OldStart int      `json:"oldStart"`
				NewStart int      `json:"newStart"`
				Lines    []string `json:"lines"`
			} `json:"structuredPatch"`
		} `json:"tool_use_result"`
	}
	if !bytes.Contains(line, []byte(`"structuredPatch"`)) || json.Unmarshal(line, &l) != nil || l.Result.Patch == nil {
		return d, false
	}
	r := l.Result
	// A new file has no patch: every line of it was added.
	if r.Type == "create" && r.Content != nil && *r.Content != "" {
		d.created = true
		for i, s := range strings.Split(strings.TrimSuffix(*r.Content, "\n"), "\n") {
			d.add('+', i+1, s)
		}
	}
	for i, h := range *r.Patch {
		if i > 0 {
			d.add(diffGap, 0, "")
		}
		oldNum, newNum := h.OldStart, h.NewStart
		for _, s := range h.Lines {
			d.hunkLine(s, &oldNum, &newNum)
		}
	}
	return d, d.added+d.removed > 0
}

// unifiedDiff reads git's diff into the lines to draw: each file, then its hunks.
func unifiedDiff(out string) (d diffBuilder, files int) {
	d.keep = wholeKept
	oldNum, newNum, inHunk := 0, 0, false
	var added, removed int // before the file
	count := func() {
		if n := len(d.files); n > 0 {
			d.files[n-1].added, d.files[n-1].removed = d.added-added, d.removed-removed
		}
	}
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			count()
			inHunk, added, removed = false, d.added, d.removed
			name := strings.TrimPrefix(l, "diff --git ")
			if i := strings.LastIndex(name, " b/"); i >= 0 {
				name = name[i+3:]
			}
			d.files = append(d.files, fileDiff{name: oneLineText(name)})
			d.add(diffFile, len(d.files), "")
		case strings.HasPrefix(l, "@@ "):
			if inHunk {
				d.add(diffGap, 0, "")
			}
			inHunk = true
			f := strings.Fields(l)
			start := func(i int) int {
				if i >= len(f) {
					return 0
				}
				s, _, _ := strings.Cut(strings.TrimLeft(f[i], "+-"), ",")
				n, _ := strconv.Atoi(s)
				return n
			}
			oldNum, newNum = start(1), start(2)
		case inHunk:
			d.hunkLine(l, &oldNum, &newNum)
		case strings.HasPrefix(l, "new file"), strings.HasPrefix(l, "deleted file"),
			strings.HasPrefix(l, "rename "), strings.HasPrefix(l, "old mode"), strings.HasPrefix(l, "new mode"),
			strings.HasPrefix(l, "Binary files"):
			d.add(diffNote, 0, l)
		}
	}
	count()
	return d, len(d.files)
}

// diffRows is a line of a diff as rows of w cells on its surface: its number, its mark and its
// text. A long line wraps, so nothing of it is lost.
func diffRows(t Theme, l diffLine, w, digits int) []string {
	c := t.Colours
	switch l.kind {
	case diffGap:
		return []string{t.inset(w, 1, c.Raised, []seg{t.dim(fmt.Sprintf("%*s", digits, t.Glyphs.Ellipsis))}, nil)}
	case diffNote:
		return []string{t.inset(w, 1, c.Raised, []seg{t.dim(l.text)}, nil)}
	}
	num := ""
	if l.num > 0 {
		num = strconv.Itoa(l.num)
	}
	on, mark, ink := c.Raised, t.text(" "), t.text
	switch l.kind {
	case '+':
		on, mark = c.Added, t.green("+")
	case '-':
		on, mark = c.Removed, t.red(t.Glyphs.Minus)
	}
	if on == "" && l.kind != ' ' { // no surface to tell it by
		ink = func(s string) seg { return seg{s: s, fg: mark.fg} }
	}
	var out []string
	for i, part := range strings.Split(cells.Hardwrap(l.text, max(1, w-digits-5), true), "\n") {
		if i > 0 {
			num, mark = "", t.text(" ")
		}
		out = append(out, t.inset(w, 1, on, []seg{t.dim(fmt.Sprintf("%*s ", digits, num)), mark, ink(" " + part)}, nil))
	}
	return out
}

// fileHead is the line a file's diff stands under.
func (t Theme) fileHead(w int, on Colour, lead []seg, name string, added, removed int) string {
	counts := t.changed(added, removed)
	room := w - 2 - segsWidth(lead) - segsWidth(counts) - 1
	if n := cells.StringWidth(name); n > room && room > 4 { // the end of a path says the most
		name = cells.TruncateLeft(name, n-room+cells.StringWidth(t.Glyphs.Ellipsis), t.Glyphs.Ellipsis)
	}
	file := t.pathSegs(name)
	file[len(file)-1].bold = true
	return t.inset(w, 1, on, append(lead, file...), counts)
}

// digits is the width of the widest line number.
func digits(lines []diffLine) int {
	n := 0
	for _, l := range lines {
		if l.kind != diffFile {
			n = max(n, l.num)
		}
	}
	return max(2, len(strconv.Itoa(n)))
}

// editBox is an edit as a raised box: its file and what changed, then its diff.
func (m Model) editBox(b LaneBlock, w int, open, sel bool) []string {
	t, on := m.theme, m.theme.Colours.Raised
	lead := []seg{t.second("Edited ")}
	if sel {
		if on = t.Colours.Selected; on == "" {
			lead = append([]seg{t.blue(t.Glyphs.Cursor + " ").strong()}, lead...)
		}
	}
	return append([]string{t.fileHead(w, on, lead, m.inTree(b.path), b.Added, b.Removed)}, t.diffBody(b, w, open)...)
}

// diffBody is an edit's diff: the first lines of it, or all that is kept.
func (t Theme) diffBody(b LaneBlock, w int, open bool) []string {
	shown := b.Diff
	if !open && len(shown) > editPreview {
		shown = shown[:editPreview]
	}
	var out []string
	n := digits(b.Diff)
	for _, l := range shown {
		out = append(out, diffRows(t, l, w, n)...)
	}
	if more := len(b.Diff) - len(shown) + b.DiffMore; more > 0 {
		s := fmt.Sprintf("%s %d more lines", t.Glyphs.Ellipsis, more)
		if open || len(b.Diff) <= editPreview { // what was not kept
			s += ", d shows the lane's diff"
		}
		out = append(out, t.inset(w, 1, t.Colours.Raised, []seg{t.dim(s)}, nil))
	}
	return out
}

// laneGit runs a read-only git command in a lane's worktree (ADR 0027, rule 6). The lane
// controls the worktree and its repository's config, so nothing either names may run: hooks and
// fsmonitor are off, no transport is allowed, and the caller's own flags must turn off
// whatever else its subcommand would start. At most limit bytes of the answer are read, and
// cut says there was more.
func laneGit(ctx context.Context, worktree string, limit int64, args ...string) (out []byte, cut bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", worktree, "--no-pager",
		"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "core.quotePath=false"}, clonedir.Args(worktree, args...)...)...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "GIT_") })
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=none", "GIT_OPTIONAL_LOCKS=0")
	var said bytes.Buffer
	cmd.Stderr = &said
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	out, err = io.ReadAll(io.LimitReader(pipe, limit+1))
	if int64(len(out)) > limit {
		cancel()
		_ = cmd.Wait() // it was stopped: its error says only that
		return out[:limit], true, nil
	}
	if werr := cmd.Wait(); err == nil && werr != nil {
		err = werr
		if s := strings.TrimSpace(said.String()); s != "" {
			err = errors.New(oneLineText(s))
		}
	}
	return out, false, err
}

// diffArgs are a diff's flags that keep an external diff, a textconv and a submodule's own git
// from running. Both sides of the diffs it is used for are commits, so no filter runs either.
func diffArgs(flags ...string) []string {
	return append([]string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--ignore-submodules=all", "--submodule=short"}, flags...)
}

// wholeDiff is the view d opens: the lane's commits against its base.
type wholeDiff struct {
	open   bool
	item   string
	name   string
	read   bool
	base   string
	files  int
	diff   diffBuilder
	cut    bool
	digits int
	err    error
	top    int // the first line drawn
}

type wholeMsg struct{ wholeDiff }

// diffLane is the lane whose diff d shows: the conversation's when the keys are on it, else the
// selected item's. It must have a worktree.
func (m Model) diffLane() (item, name, worktree string, ok bool) {
	if m.lanes == nil {
		return "", "", "", false
	}
	if m.reading() {
		item, name = m.pane.log.item, m.pane.name
	} else if it, sel := m.Selected(); sel {
		item, name = it.ID, orElse(it.Ref, it.ID)
	}
	for _, l := range m.v.Lanes {
		if item != "" && l.Item == item && l.Worktree != "" {
			return item, name, l.Worktree, true
		}
	}
	return "", "", "", false
}

// openDiff opens the view and reads the diff aside.
func (m *Model) openDiff() tea.Cmd {
	item, name, worktree, ok := m.diffLane()
	if !ok {
		return nil
	}
	m.whole = wholeDiff{open: true, item: item, name: name}
	open, ciBase, w := m.lanes, m.v.BaseCI.Branch, m.whole
	return func() tea.Msg {
		log, err := open(item)
		if err != nil {
			w.err, w.read = err, true
			return wholeMsg{w}
		}
		// The base is the lane record's, in the state directory, which the lane cannot change.
		rec, err := lanerec.ReadState(log.jr, log.project, log.item)
		switch {
		case err == nil && rec.Base != "":
			w.base = rec.Base
		case ciBase != "":
			w.base = "origin/" + ciBase
		default:
			w.base = "origin/HEAD"
		}
		return wholeMsg{readWhole(w, worktree)}
	}
}

// readWhole reads the lane's commits since they left w.base.
func readWhole(w wholeDiff, worktree string) wholeDiff {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	base := w.base
	if strings.HasPrefix(base, "origin/") {
		base = "refs/remotes/" + base
	}
	out, cut, err := laneGit(ctx, worktree, wholeBytes, diffArgs("--src-prefix=a/", "--dst-prefix=b/", "--end-of-options", base+"...HEAD", "--")...)
	w.read, w.err, w.cut = true, err, cut
	if err == nil {
		w.diff, w.files = unifiedDiff(string(out))
		w.digits = digits(w.diff.lines)
	}
	return w
}

// takeDiff takes what was read, unless the view was closed or opened on another lane.
func (m *Model) takeDiff(msg wholeMsg) {
	if m.whole.open && m.whole.item == msg.item {
		m.whole = msg.wholeDiff
	}
}

type diffView struct{}

func (diffView) lines(m Model, w int) []string {
	t, d := m.theme, m.whole
	on := t.Colours.Background
	say := func(s seg) string { return t.line(w, on, []seg{s}, nil) }
	it := m.viewItem(d.item)
	title := []seg{t.bold(clean(orElse(it.Title, d.name)))}
	if it.Title != "" && it.Ref != "" {
		title = append(title, t.second("  "+shortRef(it)).strong())
	}
	rule := say(t.border(strings.Repeat(t.Glyphs.Line, w)))
	switch {
	case !d.read:
		return []string{"", t.line(w, on, title, nil), "", rule, say(t.second("Reading" + t.Glyphs.Ellipsis))}
	case d.err != nil:
		out := []string{"", t.line(w, on, title, nil), "", rule}
		for _, l := range wrapText("cannot read the diff: "+clean(d.err.Error()), w) {
			out = append(out, say(t.red(l)))
		}
		return out
	}
	// Only commits: comparing the files as they are could run the worktree's filters.
	about := []seg{t.second(plural(d.files, "file", "files") + ", commits against " + clean(d.base))}
	if d.cut || d.diff.more > 0 {
		about = append(about, t.bold("   too long, the end is left out"))
	}
	sum := t.changed(d.diff.added, d.diff.removed)
	out := []string{"", t.line(w, on, title, sum), t.line(w, on, about, nil), rule}
	if len(d.diff.lines) == 0 {
		return append(out, say(t.second("No committed changes.")))
	}
	for i := d.top; i < len(d.diff.lines) && len(out) < m.listHeight(); i++ {
		rows := d.rows(t, i, w)
		if i == d.top && len(rows) > 1 && rows[0] == "" {
			rows = rows[1:] // nothing stands above it
		}
		out = append(out, rows...)
	}
	return out[:min(len(out), m.listHeight())]
}

// diffHead is the lines above the diff.
const diffHead = 4

// rows is line i of the diff at w cells: a file's name after an empty line.
func (d wholeDiff) rows(t Theme, i, w int) []string {
	l := d.diff.lines[i]
	if l.kind != diffFile {
		return diffRows(t, l, w, d.digits)
	}
	f := d.diff.files[l.num-1]
	return []string{"", t.fileHead(w, t.Colours.Raised, nil, f.name, f.added, f.removed)}
}

// lastDiffTop is the first line of the last screenful.
func (m Model) lastDiffTop() int {
	need := m.listHeight() - diffHead
	for i := len(m.whole.diff.lines) - 1; i >= 0; i-- {
		if need -= len(m.whole.rows(m.theme, i, max(1, m.w-2))); need < 0 {
			return min(i+1, len(m.whole.diff.lines)-1)
		}
	}
	return 0
}

func (m *Model) scrollDiff(d int) {
	m.whole.top = max(0, min(m.whole.top+d, m.lastDiffTop()))
}

func (diffView) own(Model) []binding { return nil }

func (diffView) does(_ Model, a action) string {
	switch a {
	case actBack, actDiff:
		return "close"
	case actMove:
		return "scroll"
	case actPage:
		return "page"
	case actTop:
		return "start"
	case actBottom:
		return "end"
	}
	return ""
}

func (diffView) run(m *Model, a action, key string) tea.Cmd {
	d := 1
	if back1(key) {
		d = -1
	}
	switch a {
	case actBack, actDiff:
		m.whole = wholeDiff{}
	case actMove:
		m.scrollDiff(d)
	case actPage:
		m.scrollDiff(d * max(1, m.listHeight()-diffHead-1))
	case actTop:
		m.whole.top = 0
	case actBottom:
		m.whole.top = m.lastDiffTop()
	}
	return nil
}

func (diffView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	switch msg.Mouse().Button {
	case tea.MouseWheelUp:
		m.scrollDiff(-1)
	case tea.MouseWheelDown:
		m.scrollDiff(1)
	}
	return nil
}
