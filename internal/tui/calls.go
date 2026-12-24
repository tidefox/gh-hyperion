package tui

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// How a call is said in a conversation (docs/ui-design.md, "Lanes"): one line of what it did and
// what came of it, or a run of them as one line. What a call was for is told from its input by
// rule (internal/view, ParseCommand); nothing here is a guess at what it meant.

// isVerify says whether a call is the project's full verify: the lane's own run, or its Stop
// hook's.
func (m Model) isVerify(b LaneBlock) bool {
	return b.hook || b.command != nil && b.command.Verifies(m.verify)
}

// inTree is a path as the lane's worktree has it, or the conductor's project directory.
func (m Model) inTree(p string) string {
	root := strings.TrimSuffix(orElse(m.pane.out.Worktree, m.dir), "/")
	if p == root {
		return "."
	}
	return strings.TrimPrefix(p, root+"/")
}

// callLine is one call on one line, after lead. open is the mark of a call with no better one.
func (m Model) callLine(b LaneBlock, w int, sel bool, lead []seg, open seg) string {
	t, g := m.theme, m.theme.Glyphs
	good, bad := t.green(g.Pass+" ").strong(), t.red(g.Fail+" ").strong()
	class := toolClass(b.Tool)
	failed, passed := broken(b), b.Status == ToolOK && b.tested == view.Passed
	if m.isVerify(b) && !b.hook {
		r := b.command.Verified(m.verify, strings.Join(b.Output, "\n"), b.Status == ToolError)
		failed, passed = r == view.Failed, b.Status == ToolOK && r == view.Passed
	}

	at := noCheck
	if m.isVerify(b) {
		at = localCheck
	}
	mark, end := open, []seg(nil)
	switch {
	case b.Status == ToolRunning:
		mark = t.ran(at, g.Pending+" ").strong()
	case b.Status == ToolDenied || failed:
		mark = bad
	case b.Status == ToolNoResult:
		mark = t.dim("- ")
	}
	var what []seg
	file := ""           // a path, which is cut at its start
	said := t.second("") // what came of it
	last := oneLineText(lastLine(b.Output))
	switch cmd := b.command; {
	case b.background && !failed: // it may still run
		what, said = []seg{t.text(orElse(b.desc, b.Text))}, t.second("goes on in the background")
		if m.isVerify(b) {
			what = []seg{t.placeMark(at), t.text(" " + localVerify)}
		}
	case m.isVerify(b):
		what = []seg{t.placeMark(at), t.text(" " + localVerify)}
		switch {
		case b.Status == ToolRunning:
			said = t.second(orElse(b.desc, b.Text))
			if b.hook {
				said = t.second(b.Text)
			}
		case passed || b.hook && b.Status == ToolOK:
			mark, said = good, t.green(orElse(last, "passed"))
		default:
			said = t.second(last)
		}
	case cmd != nil && cmd.Commits && (b.Status == ToolRunning || b.Status == ToolOK && b.committed):
		what = []seg{t.text("Committed "), t.second(commitSubject(b))}
		switch {
		case b.Status == ToolRunning:
			what[0].s = "Committing "
		case failed:
			said = t.second("a test failed")
		default:
			mark = good
		}
	case cmd != nil && cmd.Work == view.WorkTest:
		what = []seg{t.text(b.Text)}
		switch {
		case b.Status == ToolRunning:
			said = t.second(b.desc)
		case passed:
			mark, said = good, t.green(last)
		default:
			said = t.second(last)
		}
	case class == classEdit:
		file = m.inTree(b.path)
		verb := map[string]string{ToolRunning: "Editing ", ToolOK: "Edited "}[b.Status]
		switch {
		case b.Status == ToolRunning && b.Tool == "Write":
			verb = "Writing "
		case b.Status == ToolOK && b.created:
			mark, verb, end = t.green("+ ").strong(), "Wrote ", t.changed(b.Added, b.Removed)
		case b.Status == ToolOK:
			mark = good
		case verb == "":
			verb = "Edit "
			if len(b.Output) > 0 { // the reason comes first, then the text it did not find
				said = t.second(oneLineText(b.Output[0]))
			}
		}
		if file == "" { // a denial whose call is not in the stream
			verb = b.Tool
		}
		what = append([]seg{t.second(verb)}, t.pathSegs(file)...)
	case class == classRead, class == classSearch:
		verb := "Read "
		about := b.Text
		if b.path != "" {
			file = m.inTree(b.path)
			about = file
		}
		if class == classSearch {
			verb = "Searched "
		}
		if b.Status == ToolRunning {
			verb = strings.Replace(strings.Replace(verb, "Read", "Reading", 1), "Searched", "Searching", 1)
		}
		what = []seg{t.second(verb), t.text(about)}
		if file != "" {
			what = append(what[:1], t.pathSegs(file)...)
		}
		if b.seek != "" && b.path != "" {
			said = t.second("for " + b.seek)
		}
		if failed {
			said = t.second(last)
		}
	default:
		label, more := b.Text, ""
		if b.command == nil { // a tool's input with no field that says what it is about is no words
			if strings.HasPrefix(label, "{") {
				label = ""
			}
			label = strings.TrimSpace(b.Tool + " " + label)
		}
		if b.desc != "" {
			label, more = b.desc, label
		}
		what, said = []seg{t.text(label)}, t.second(last)
		if b.Status == ToolRunning {
			said = t.second(more)
		}
	}

	took := end
	switch {
	case b.Status == ToolRunning:
		for i := range what {
			if at == noCheck && (i == 0 || file != "") {
				what[i] = t.bold(what[i].s)
			} else if at != noCheck {
				what[i] = t.ran(at, what[i].s).strong()
			}
		}
		if !b.Started.IsZero() {
			took = []seg{t.ran(at, clockText(m.now().Sub(b.Started)))}
		}
	case b.Status == ToolDenied:
		said = t.second("refused")
	case b.Status == ToolNoResult:
		said = t.second("no result")
	case failed && said.s == "":
		said = t.second("failed")
	}
	if took == nil && !b.Started.IsZero() && !b.Ended.IsZero() {
		took = []seg{t.dim(tookText(b.Ended.Sub(b.Started)))}
	}

	// A long call leaves what came of it up to a third of the line.
	room := w - segsWidth(lead) - mark.width() - segsWidth(took) - 1
	if said.s != "" {
		said.s = "   " + said.s
		room = max(room*2/3, room-said.width())
	}
	if over := segsWidth(what) - room; over > 0 && file != "" && segsWidth(what[1:]) > over+4 {
		cut := t.pathSegs(cells.TruncateLeft(file, over+cells.StringWidth(g.Ellipsis), g.Ellipsis))
		for i := range cut {
			if b.Status == ToolRunning {
				cut[i] = t.bold(cut[i].s)
			}
		}
		what = append(what[:1:1], cut...)
	}
	what = t.cutSegs(what, max(1, room))
	line := append(append(slices.Clone(lead), mark), what...)
	return m.headed(w, sel, append(line, said), took)
}

// lastLine is the last line with something on it. go test ends in a bare FAIL: then it is the
// last line that names what failed.
func lastLine(lines []string) string {
	last := ""
	for i := len(lines) - 1; i >= 0; i-- {
		switch s := strings.TrimSpace(lines[i]); {
		case s == "":
		case last == "" && s != "FAIL", last == "FAIL" && s != "FAIL" && view.NamesFailure(s):
			return s
		case last == "":
			last = s
		}
	}
	return last
}

// broken says whether a call failed, as far as its answer says. A search that found nothing ends
// as failed and says no more than that, and a test in a line that did not end well may have passed
// (view.Command, Tested).
func broken(b LaneBlock) bool {
	test := b.command != nil && b.command.Work == view.WorkTest
	switch b.Status {
	case ToolOK:
		return test && b.tested == view.Failed
	case ToolError:
		return (!test || b.tested != view.Unknown) && !(looks(b) && len(b.Output) == 1 && b.Output[0] == "Exit code 1")
	}
	return false
}

var (
	commitMessage = regexp.MustCompile(`\s(?:-[a-zA-Z]*m|--message)(?:=|\s*)("(?:\\.|[^"\\])*"?|'[^']*'?|[^\s"'-]\S*)`)
	hereMessage   = regexp.MustCompile(`^\$\(cat <<-?\s*\S+$`)
)

// commitSubject is the first line of the message a commit was given on its command line, else the
// subject git printed, else what the model said the call was for.
func commitSubject(b LaneBlock) string {
	line := b.command.line
	if i := strings.Index(line, "commit"); i >= 0 {
		line = line[i:]
	}
	if g := commitMessage.FindStringSubmatch(line); g != nil {
		msg := g[1]
		if msg[0] == '"' {
			msg = strings.NewReplacer(`\"`, `"`, "\\`", "`", `\$`, "$", `\\`, `\`).Replace(msg)
		}
		msg = strings.TrimSpace(strings.Trim(msg, `"'`))
		first, rest, _ := strings.Cut(msg, "\n")
		if hereMessage.MatchString(strings.TrimSpace(first)) {
			first, _, _ = strings.Cut(strings.TrimSpace(rest), "\n")
		}
		if first = oneLineText(first); first != "" && first[0] != '$' {
			return first
		}
	}
	for _, l := range b.Output {
		if s := view.CommitSubject(l); s != "" {
			return oneLineText(s)
		}
	}
	return b.desc
}

// boardCommand is a hyp command that reads the board; one that changes it names how.
var (
	boardCommand = regexp.MustCompile(`^(\S*/)?(gh[ -])?hyp(erion)? (board|brief|status)(\s|$)`)
	boardChange  = regexp.MustCompile(`\s(add|apply|block|convert|edit|migrate|move|setup|split|unblock)(\s|$)`)
)

func readsBoardPart(p string) bool {
	return boardCommand.MatchString(p) && !boardChange.MatchString(p)
}

// readsBoard says whether a command line reads the board and does nothing but read.
func readsBoard(c shell) bool {
	return slices.ContainsFunc(c.Parts, readsBoardPart) && !slices.ContainsFunc(c.Parts, func(p string) bool {
		return !readsBoardPart(p) && view.ParseCommand(p).Work != view.WorkRead
	})
}

// touched is what a run of calls did, counted.
type touched struct {
	files            map[string]bool
	folders          []string // by path, in the order they came up
	board, web       bool
	searches, others int // others are the commands that read something else
	edits, commands  int
	failed           int
}

func (c *touched) folder(p string) {
	if p = path.Clean(p); !slices.Contains(c.folders, p) {
		c.folders = append(c.folders, p)
	}
}

// in is the folder of a path that may be a file or a folder: a name with an extension is a file.
func (c *touched) in(p string) {
	if base := path.Base(p); strings.Contains(strings.Trim(base, "."), ".") || strings.Contains(base, "*") {
		p = path.Dir(p)
	}
	c.folder(p)
}

func (m Model) tally(blocks []LaneBlock) touched {
	c := touched{files: map[string]bool{}}
	for _, b := range blocks {
		if b.Kind != BlockTool {
			continue
		}
		p := m.inTree(b.path)
		switch class := toolClass(b.Tool); {
		case class == classEdit:
			c.edits++
			if p != "" {
				c.folder(path.Dir(p))
			}
		case class == classRead && p != "":
			c.files[p] = true
			c.folder(path.Dir(p))
		case class == classRead:
			c.web, c.others = true, c.others+1
		case class == classSearch:
			c.searches++
			switch {
			case b.Tool == "WebSearch":
				c.web = true
			case b.Tool == "ToolSearch":
			default:
				c.in(orElse(p, "."))
			}
		case looks(b):
			m.tallyCommand(&c, *b.command)
		default:
			c.commands++
		}
		if broken(b) {
			c.failed++
		}
	}
	return c
}

// tallyCommand counts a command line that only read: the files it names, or that it searched.
func (m Model) tallyCommand(c *touched, cmd shell) {
	counted, searched := false, false
	for _, part := range cmd.Parts {
		if readsBoardPart(part) {
			c.board, counted = true, true
			continue
		}
		words := strings.Fields(part)
		search := false
		switch words[0] {
		case "grep", "egrep", "rg":
			search, searched = true, true
		case "cat", "head", "tail", "less", "sed", "wc", "ls", "tree":
		default:
			continue
		}
		for _, p := range words[1:] {
			if p[0] == '-' || strings.ContainsAny(p, "$=~<>") || !strings.Contains(p, "/") && path.Ext(p) == "" && p != "." {
				continue
			}
			p = m.inTree(p)
			switch {
			case search, words[0] == "ls", words[0] == "tree":
				c.in(p)
			case !strings.HasSuffix(p, "/"):
				c.files[p], counted = true, true
				c.folder(path.Dir(p))
			}
		}
	}
	switch {
	case searched:
		c.searches++
	case !counted:
		c.others++
	}
}

// where names the folders a run touched: one by its name, two by theirs, more by their number.
// The conductor reads code to talk about it, and says so.
func (c touched) where(conductor bool) string {
	folders := c.folders
	if len(folders) > 1 { // the root says nothing beside a folder in it
		folders = slices.DeleteFunc(slices.Clone(folders), func(f string) bool { return f == "." })
	}
	var names []string
	for _, f := range folders {
		n := path.Base(f)
		if f == "." || f == "/" || n == ".." {
			n = "project"
		}
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	in := ""
	switch {
	case len(folders) > 2:
		in = strconv.Itoa(len(folders)) + " folders"
	case len(names) == 1:
		in = "the " + names[0]
	case len(names) == 2:
		in = names[0] + " and " + names[1]
		if conductor {
			in = "the " + in
		}
	}
	if conductor && len(folders) < 3 && in != "" && in != "the project" {
		in += " code"
	}
	var parts []string
	if c.board {
		parts = append(parts, "the board")
	}
	if in != "" {
		parts = append(parts, in)
	}
	if c.web {
		parts = append(parts, "the web")
	}
	return strings.Join(parts, " and ")
}

// foldParts is a run of calls as a line: what they looked at or worked on, how many there were, and
// the time from the first to the last.
func (m Model) foldParts(e entry) (what, counts, took string) {
	blocks := m.pane.out.Blocks[e.from:e.to]
	c := m.tally(blocks)
	conductor := m.pane.log == nil
	where := c.where(conductor)
	switch {
	case where == "" && c.edits+c.searches+len(c.files)+c.others == 0:
		what = "Ran commands"
	case where == "" && len(blocks) == 1:
		what = orElse(blocks[0].desc, blocks[0].Text) // it stands for nothing but itself
		c.others, c.searches = 0, 0
	case where == "":
		what = "Looked around"
	case c.edits+c.commands > 0:
		what = "Worked on " + where
	case conductor:
		what = "Read " + where
	default:
		what = "Explored " + where
	}
	var parts []string
	count := func(n int, one, many string) {
		if n > 0 {
			parts = append(parts, plural(n, one, many))
		}
	}
	count(len(c.files), "file", "files")
	count(c.searches, "search", "searches")
	count(c.edits, "edit", "edits")
	count(c.commands+c.others, "command", "commands")
	count(c.failed, "failed", "failed")
	if len(parts) > 0 {
		counts = "   " + strings.Join(parts, ", ")
	}
	from, to := blocks[0].Started, time.Time{}
	for _, b := range blocks {
		if b.Ended.After(to) {
			to = b.Ended
		}
	}
	if d := to.Sub(from); !from.IsZero() && d >= time.Second {
		took = tookText(d.Round(time.Second))
	}
	return what, counts, took
}

// endedWell says whether a turn's end is the usual one. Claude says stop_sequence of a turn cut
// short by its service.
func endedWell(b LaneBlock) bool {
	_, why, _ := strings.Cut(b.Card[0], ": ")
	return why == "" || why == "end_turn"
}

// wakes says why the foreman began a turn, by the stream's word for it (internal/lane, turnWake).
var wakes = map[string]string{
	"claim":          "to begin",
	"reopen":         "to go on",
	"escalate":       "to try with a stronger model",
	"usage_limit":    "after the usage limit",
	"review_changes": "for a reviewer's changes",
	"ci_failed":      "because CI failed",
	"conflict":       "because of a conflict with the base branch",
	"choked":         "because it had stopped giving signs",
	"pre_pr_failed":  "because the checks before the push failed",
	"push_failed":    "because the push failed",
	"verify_failed":  "because the full verify failed",
}

func wokenText(wake string) string {
	return "Woken by the foreman " + orElse(wakes[wake], "for "+strings.ReplaceAll(orElse(wake, "more work"), "_", " "))
}

// tookText is how long something took: tenths under ten seconds, "" for no time at all.
func tookText(d time.Duration) string {
	switch {
	case d < 50*time.Millisecond:
		return ""
	case d < 9950*time.Millisecond:
		return strings.TrimSuffix(fmt.Sprintf("%.1f", d.Seconds()), ".0") + "s"
	}
	s := int(d.Round(time.Second) / time.Second)
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm %02ds", s/60, s%60)
	}
	return fmt.Sprintf("%dh %02dm", s/3600, s/60%60)
}

// clockText is the time something has run so far.
func clockText(d time.Duration) string {
	s := int(max(d, 0) / time.Second)
	if s < 3600 {
		return fmt.Sprintf("%d:%02d", s/60, s%60)
	}
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}
