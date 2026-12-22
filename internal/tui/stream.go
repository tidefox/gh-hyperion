package tui

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/driver"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// What a lane is doing, read from the state directory for `hyp ui` and `hyp lane tail`. A
// headless lane has a stream file (docs/adapter.md, "Headless lanes"); a pane lane has none,
// so its journal and heartbeat stand in for it. Nothing here writes, and nothing judges a
// lane: a turn's card says that the turn ended, never whether the work passed.

// BlockKind names one kind of LaneBlock.
type BlockKind int

const (
	BlockTurn  BlockKind = iota // a headless turn begins
	BlockText                   // what the model said, as markdown
	BlockTool                   // one tool call, folded to a line
	BlockCard                   // a turn ended
	BlockEvent                  // a journal entry, for a lane with no stream
)

// The status of a tool call.
const (
	ToolRunning  = "running"
	ToolOK       = "ok"
	ToolError    = "error"
	ToolDenied   = "denied"
	ToolNoResult = "no result" // the turn ended, or another began, with no answer
)

// LaneBlock is one piece of a lane's output.
type LaneBlock struct {
	Kind   BlockKind
	Text   string   // BlockTurn, BlockText, BlockEvent; BlockTool: the call's input in one line
	Tool   string   // BlockTool
	Status string   // BlockTool
	Card   []string // BlockCard: its lines, the title first

	id string // BlockTool: the call's id
}

// Plain is the block as lines of plain text.
func (b LaneBlock) Plain() []string {
	switch b.Kind {
	case BlockTurn:
		return []string{"--- turn: " + b.Text + " ---"}
	case BlockTool:
		return []string{"> " + b.Tool + " " + b.Text + " [" + b.Status + "]"}
	case BlockCard:
		out := []string{"+-- " + b.Card[0]}
		for _, l := range b.Card[1:] {
			out = append(out, "|   "+l)
		}
		return append(out, "+--")
	}
	return strings.Split(b.Text, "\n")
}

// NoStream is what a viewer says of a lane that has no stream.
const NoStream = "this lane has no stream (it is not headless); its journal and heartbeat:"

// LaneOutput is what there is to show of a lane.
type LaneOutput struct {
	Headless bool // the blocks are the stream's; else the journal's
	Blocks   []LaneBlock
	// Settled counts the leading blocks that will not change: up to the first running call.
	Settled int
	Beat    *hook.Beat // nil if the lane has not beaten
}

// LaneLog reads one lane's output, each Poll taking only what the stream has gained. It is not
// safe for concurrent use.
type LaneLog struct {
	jr            *journal.Journal
	project, item string

	offset int64 // the bytes of the stream read: whole lines only
	blocks []LaneBlock
	usage  *driver.StreamEvent // the turn's, until its card takes it
}

// NewLaneLog returns the log of an item's lane, under root (journal.DefaultRoot when empty).
func NewLaneLog(root, project, item string) (*LaneLog, error) {
	jr, err := journal.New(root)
	if err != nil {
		return nil, err
	}
	if _, err := jr.Read(project, item); err != nil { // checks the names, which become paths
		return nil, err
	}
	return &LaneLog{jr: jr, project: project, item: item}, nil
}

// LaneLogs is Options.Lanes over a state directory.
func LaneLogs(root, project string) func(item string) (*LaneLog, error) {
	return func(item string) (*LaneLog, error) { return NewLaneLog(root, project, item) }
}

// Poll returns the lane's output as it now is.
func (l *LaneLog) Poll() (LaneOutput, error) {
	var o LaneOutput
	if b, err := hook.ReadBeat(l.jr, l.project, l.item); err == nil {
		o.Beat = &b
	} else if !errors.Is(err, fs.ErrNotExist) {
		return o, err
	}
	path, err := l.jr.File(l.project, l.item, lane.StreamExt)
	if err != nil {
		return o, err
	}
	rec, err := lanerec.ReadState(l.jr, l.project, l.item)
	switch {
	case err == nil:
		o.Headless = rec.Runner == lanerec.RunnerHeadless
	case errors.Is(err, lanerec.ErrNoState):
		// A closed lane's record is gone; its stream stays.
		_, serr := os.Stat(path)
		o.Headless = serr == nil
	default:
		return o, err
	}
	if !o.Headless {
		entries, err := l.jr.Read(l.project, l.item)
		if err != nil {
			return o, err
		}
		for _, e := range entries {
			o.Blocks = append(o.Blocks, eventBlock(e))
		}
		o.Settled = len(o.Blocks)
		return o, nil
	}
	if err := l.read(path, rec.Harness); err != nil {
		return o, err
	}
	o.Blocks = slices.Clone(l.blocks)
	o.Settled = len(o.Blocks)
	for i, b := range o.Blocks {
		if b.Kind == BlockTool && b.Status == ToolRunning {
			o.Settled = i
			break
		}
	}
	return o, nil
}

// read takes the whole lines the stream has gained. A line still being written is left for the
// next read.
func (l *LaneLog) read(path, harness string) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() < l.offset { // another file in its place: start again
		l.offset, l.blocks, l.usage = 0, nil, nil
	}
	if _, err := f.Seek(l.offset, io.SeekStart); err != nil {
		return err
	}
	var parser driver.StreamParser = driver.Claude{}
	if d, err := driver.Get(harness); err == nil {
		if p, ok := d.(driver.StreamParser); ok {
			parser = p
		}
	}
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		l.offset += int64(len(line))
		l.line(parser, line)
	}
}

// line adds what one line of the stream says. A line that is not an event adds nothing.
func (l *LaneLog) line(parser driver.StreamParser, line []byte) {
	var marker struct {
		Type, Subtype, Wake string
	}
	if json.Unmarshal(line, &marker) == nil && marker.Type == "hyperion" {
		if marker.Subtype == "turn" {
			l.unanswered()
			l.usage = nil
			l.blocks = append(l.blocks, LaneBlock{Kind: BlockTurn, Text: oneLineText(marker.Wake)})
		}
		return
	}
	evs, err := parser.ParseStream(bytes.NewReader(line))
	if err != nil {
		return
	}
	for _, e := range evs {
		switch e.Kind {
		case driver.StreamText:
			l.blocks = append(l.blocks, LaneBlock{Kind: BlockText, Text: cleanOutput(e.Text)})
		case driver.StreamToolCall:
			l.blocks = append(l.blocks, toolBlock(e, ToolRunning))
		case driver.StreamToolResult:
			// A refused call's result is an error too: it stays denied.
			if i := l.call(e.ToolID); i >= 0 && l.blocks[i].Status != ToolDenied {
				l.blocks[i].Status = ToolOK
				if e.IsError {
					l.blocks[i].Status = ToolError
				}
			}
		case driver.StreamPermissionDenied:
			if i := l.call(e.ToolID); i >= 0 {
				l.blocks[i].Status = ToolDenied
			} else {
				l.blocks = append(l.blocks, toolBlock(e, ToolDenied))
			}
		case driver.StreamUsage:
			u := e
			l.usage = &u
		case driver.StreamTurnEnd:
			l.unanswered()
			l.blocks = append(l.blocks, card(e.Reason, l.usage))
			l.usage = nil
		}
	}
}

// call is the index of the block of the tool call with this id, or -1.
func (l *LaneLog) call(id string) int {
	for i := len(l.blocks) - 1; i >= 0 && id != ""; i-- {
		if l.blocks[i].Kind == BlockTool && l.blocks[i].id == id {
			return i
		}
	}
	return -1
}

func (l *LaneLog) unanswered() {
	for i := range l.blocks {
		if l.blocks[i].Kind == BlockTool && l.blocks[i].Status == ToolRunning {
			l.blocks[i].Status = ToolNoResult
		}
	}
}

// inputKeys are the fields of a tool's input that say what a call is about, the best first.
var inputKeys = []string{"command", "file_path", "path", "pattern", "url", "query", "description"}

// summaryMax bounds a tool call's line.
const summaryMax = 200

func toolBlock(e driver.StreamEvent, status string) LaneBlock {
	what := string(e.Input)
	var in map[string]any
	if json.Unmarshal(e.Input, &in) == nil {
		for _, k := range inputKeys {
			if s, ok := in[k].(string); ok && s != "" {
				what = s
				break
			}
		}
	}
	return LaneBlock{Kind: BlockTool, Tool: oneLineText(e.Tool), Text: ansi.Truncate(oneLineText(what), summaryMax, "..."), Status: status, id: e.ToolID}
}

func card(reason string, u *driver.StreamEvent) LaneBlock {
	title := "turn ended"
	if reason != "" {
		title += ": " + oneLineText(reason)
	}
	lines := []string{title}
	if u != nil {
		if t := u.Usage; t != nil {
			lines = append(lines, fmt.Sprintf("tokens %d in, %d cache write, %d cache read, %d out", t.Input, t.CacheWrite, t.CacheRead, t.Output))
		}
		if u.CostUSD > 0 {
			lines = append(lines, fmt.Sprintf("cost $%.2f", u.CostUSD))
		}
	}
	return LaneBlock{Kind: BlockCard, Card: lines}
}

// eventFields are the fields of a journal entry worth a place on its line.
var eventFields = []string{"failure_kind", "reason", "gate", "tool", "command", "msg", "head"}

func eventBlock(e journal.Entry) LaneBlock {
	s := e.Time.UTC().Format("2006-01-02 15:04:05Z") + " " + e.Kind
	for _, k := range eventFields {
		if v, ok := e.Fields[k].(string); ok && v != "" {
			s += " " + k + "=" + ansi.Truncate(oneLineText(v), summaryMax, "...")
		}
	}
	return LaneBlock{Kind: BlockEvent, Text: s}
}

// BeatLine says when the lane last gave a sign of life.
func BeatLine(b *hook.Beat, now time.Time) string {
	if b == nil {
		return "no heartbeat yet"
	}
	return "heartbeat " + formatAge(now.Sub(b.Time)) + " ago: " + oneLineText(strings.TrimSpace(b.Event+" "+b.Tool))
}

// cleanOutput drops the control characters of text a model or a tool wrote, which goes to a
// terminal, and widens its tabs.
func cleanOutput(s string) string {
	s = strings.ReplaceAll(s, "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func oneLineText(s string) string { return strings.Join(strings.Fields(cleanOutput(s)), " ") }

// The stream pane: the main view while the operator looks at a lane.

// streamPane is the model's state for it. The pane is open when log is not nil.
type streamPane struct {
	log     *LaneLog
	name    string // the item's reference
	out     LaneOutput
	err     error
	read    bool // out has been read at least once
	loading bool // a Poll is running: the log takes one at a time
	back    int  // lines scrolled up from the end; 0 follows the stream
}

type laneMsg struct {
	log *LaneLog
	out LaneOutput
	err error
}

// streamable says whether enter on the item opens its lane.
func (m Model) streamable(it view.Item) bool { return m.lanes != nil && it.Lane != "" }

// openStream shows the lane of the selected item in the main view, when it has one.
func (m *Model) openStream() (tea.Cmd, bool) {
	it, ok := m.Selected()
	if !ok || !m.streamable(it) {
		return nil, false
	}
	log, err := m.lanes(it.ID)
	if err != nil {
		m.err = err
		return nil, true
	}
	m.pane, m.detail = streamPane{log: log, name: orElse(it.Ref, it.ID)}, false
	return m.pollStream(), true
}

// pollStream reads the open lane, unless a read is still running.
func (m *Model) pollStream() tea.Cmd {
	log := m.pane.log
	if log == nil || m.pane.loading {
		return nil
	}
	m.pane.loading = true
	return func() tea.Msg {
		out, err := log.Poll()
		return laneMsg{log: log, out: out, err: err}
	}
}

// takeStream takes a read's result. Scrolled up, the same lines stay on screen as more arrive.
func (m *Model) takeStream(msg laneMsg) {
	if msg.log != m.pane.log {
		return // a pane since closed
	}
	before := 0
	if m.pane.back > 0 {
		before = len(m.streamLines(m.mainWidth()))
	}
	m.pane.loading, m.pane.err = false, msg.err
	if msg.err == nil {
		m.pane.out, m.pane.read = msg.out, true
	}
	if m.pane.back > 0 {
		m.scrollStream(len(m.streamLines(m.mainWidth())) - before)
	}
}

// scrollStream moves d lines up from where the pane is (down when d is negative).
func (m *Model) scrollStream(d int) {
	top := max(0, len(m.streamLines(m.mainWidth()))-(m.listHeight()-1))
	m.pane.back = max(0, min(m.pane.back+d, top))
}

// streamKey takes a key while the pane is open.
func (m Model) streamKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "up", "k", "ctrl+p":
		m.scrollStream(1)
	case "down", "j", "ctrl+n":
		m.scrollStream(-1)
	case "pgup", "ctrl+u":
		m.scrollStream(m.listHeight() - 1)
	case "pgdown", "ctrl+d":
		m.scrollStream(1 - m.listHeight())
	case "home", "g":
		m.scrollStream(1 << 30)
	case "end", "G":
		m.pane.back = 0
	case "tab":
		m.detail = !m.detail
	case "esc", "left", "h":
		m.pane, m.detail = streamPane{}, false
		m.reveal()
	}
	return m, nil
}

// streamView is the pane at width w: a title line, then the end of the output, or the part
// the operator scrolled to.
func (m Model) streamView(w int) []string {
	t := m.theme
	title := t.Group.Render(m.pane.name) + t.Muted.Render("  "+BeatLine(m.pane.out.Beat, m.now()))
	if m.pane.err != nil {
		title = t.Alarm.Render("cannot read the lane: " + m.pane.err.Error())
	}
	all := m.streamLines(w)
	h := m.listHeight() - 1
	end := max(min(h, len(all)), len(all)-m.pane.back)
	return append([]string{title}, all[max(0, end-h):end]...)
}

// streamLines is the whole output, wrapped to w cells.
func (m Model) streamLines(w int) []string {
	t := m.theme
	w = max(1, w-1)
	var out []string
	add := func(s string) {
		for _, l := range strings.Split(ansi.Wrap(s, w, ""), "\n") {
			out = append(out, " "+l)
		}
	}
	switch {
	case !m.pane.read:
		add(t.Muted.Render("reading" + t.Glyphs.Ellipsis))
		return out
	case !m.pane.out.Headless:
		add(t.Warn.Render(NoStream))
	case len(m.pane.out.Blocks) == 0:
		add(t.Muted.Render("no output yet"))
	}
	for _, b := range m.pane.out.Blocks {
		switch b.Kind {
		case BlockText:
			out = append(out, "")
			for _, l := range markdown(t, b.Text) {
				add(l)
			}
		case BlockTool:
			status := "[" + b.Status + "]"
			switch b.Status {
			case ToolOK:
				status = t.Good.Render(status)
			case ToolError, ToolDenied:
				status = t.Alarm.Render(status)
			default:
				status = t.Muted.Render(status)
			}
			// Folded: one line, and the status is never what is cut.
			left := ansi.Truncate("> "+b.Tool+" "+b.Text, max(0, w-ansi.StringWidth(status)-1), t.Glyphs.Ellipsis)
			out = append(out, " "+ansi.Truncate(left+" "+status, w, ""))
		case BlockTurn, BlockCard:
			out = append(out, "")
			for _, l := range b.Plain() {
				add(t.Group.Render(l))
			}
		default:
			for _, l := range b.Plain() {
				add(l)
			}
		}
	}
	return out
}

var (
	mdHeading = regexp.MustCompile(`^#{1,6}\s+(.*)$`)
	mdBullet  = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)$`)
	mdSpan    = regexp.MustCompile("`([^`]+)`|\\*\\*([^*]+)\\*\\*")
)

// markdown styles the markdown a model writes most: headings, bullets, fenced and inline code
// and bold. The rest is shown as written.
func markdown(t Theme, text string) []string {
	var out []string
	code := false
	spans := func(s string) string {
		return mdSpan.ReplaceAllStringFunc(s, func(m string) string {
			if m[0] == '`' {
				return t.Key.Render(strings.Trim(m, "`"))
			}
			return t.Group.Render(strings.Trim(m, "*"))
		})
	}
	for _, l := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(strings.TrimSpace(l), "```"):
			code = !code
		case code:
			out = append(out, "    "+t.Muted.Render(l))
		case mdHeading.MatchString(l):
			out = append(out, t.Title.Render(mdHeading.FindStringSubmatch(l)[1]))
		case mdBullet.MatchString(l):
			g := mdBullet.FindStringSubmatch(l)
			out = append(out, g[1]+"- "+spans(g[2]))
		default:
			out = append(out, spans(l))
		}
	}
	return out
}
