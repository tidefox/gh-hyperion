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
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/driver"
	"github.com/tidefox/gh-hyperion/internal/foreman"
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
	BlockTool                   // one tool call
	BlockCard                   // a turn ended
	BlockEvent                  // a journal entry, for a lane with no stream
	BlockThink                  // the model thought; what it thought is not shown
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
	// Output is what a tool answered: its last lines, cleaned. Earlier counts those left out.
	Output  []string // BlockTool
	Earlier int      // BlockTool
	// Added and Removed are the lines an edit changed, and Diff the first of them, by the
	// stream's patch; all empty for an edit it does not describe. DiffMore counts those left out.
	Added, Removed int        // BlockTool
	Diff           []diffLine // BlockTool
	DiffMore       int        // BlockTool
	// Started and Ended are the harness's own times, zero where the stream gave none.
	Started, Ended time.Time // BlockTool, BlockThink

	// drawn, when set, is the block's own lines at a width: the conductor's messages and cards
	// (talk.go), which are drawn every time.
	drawn func(w int) []string

	id      string // BlockTool: the call's id
	path    string // BlockTool: the file or folder it names, as the call wrote it
	seek    string // BlockTool: what it searches for
	desc    string // BlockTool: what the model says the call is for
	command *shell // BlockTool: a command line, nil for any other tool
	created bool   // BlockTool: the edit made a new file
	// background says that the command goes on after its answer, so how it ends is not known.
	background bool
	hook       bool        // BlockTool: the full verify that the Stop hook runs, no call of the model's
	tested     view.Result // BlockTool: how a test command ended, as far as its answer says
	committed  bool        // BlockTool: the command made a commit
	at         time.Time   // the latest time the stream had given when the block was added
}

// shell is a command line a lane ran: as it was written, for what a message in it says, and what
// it was for.
type shell struct {
	line string
	view.Command
}

// LaneNote is one note of `hyp lane say` to this run of the lane.
type LaneNote struct {
	Text string
	Seen bool // a brief has carried it to the lane
	// Block is where it was said: before Blocks[Block]. With no stream that block is the
	// journal's own line of the note.
	Block int
}

// Plain is the block as lines of plain text.
func (b LaneBlock) Plain() []string {
	switch b.Kind {
	case BlockThink:
		return nil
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
	// Gen changes when the stream was replaced, so that Blocks are not the earlier ones.
	Gen int
	// Journal is the item's journal, for the path line.
	Journal []journal.Entry
	// Worktree is the lane's, to which its paths are shown relative; "" when not known.
	Worktree string
	// Notes are kept apart from Blocks, which stay as the stream or the journal has them.
	Notes []LaneNote
}

// LaneLog reads one lane's output, each Poll taking only what the stream has gained. It is not
// safe for concurrent use.
type LaneLog struct {
	jr            *journal.Journal
	project, item string
	busy          atomic.Bool // the UI is reading it (pollStream)

	offset int64       // the bytes of the stream read: whole lines only
	file   os.FileInfo // the stream file they were read from
	blocks []LaneBlock
	usage  *driver.StreamEvent // the turn's, until its card takes it
	gen    int
	at     time.Time // the latest time a line gave
	stops  view.StopHooks
	stopAt int           // the block of stops
	br     *bufio.Reader // reused by line: the parser would make one for each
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
	entries, err := l.jr.Read(l.project, l.item)
	if err != nil {
		return o, err
	}
	o.Journal, o.Worktree = entries, claimedWorktree(entries)
	path, err := l.jr.File(l.project, l.item, lane.StreamExt)
	if err != nil {
		return o, err
	}
	rec, err := lanerec.ReadState(l.jr, l.project, l.item)
	switch {
	case err == nil:
		o.Headless, o.Worktree = rec.Runner == lanerec.RunnerHeadless, orElse(rec.Worktree, o.Worktree)
	case errors.Is(err, lanerec.ErrNoState):
		// A closed lane's record is gone; its stream stays.
		_, serr := os.Stat(path)
		o.Headless = serr == nil
	default:
		return o, err
	}
	if !o.Headless {
		for _, e := range entries {
			o.Blocks = append(o.Blocks, eventBlock(e))
		}
		o.Settled = len(o.Blocks)
		o.Notes = notes(entries, func(i int, _ time.Time) int { return i })
		return o, nil
	}
	if err := l.read(path, rec.Harness); err != nil {
		return o, err
	}
	o.Blocks, o.Gen = slices.Clone(l.blocks), l.gen
	o.Notes = notes(entries, func(_ int, said time.Time) int {
		if i := slices.IndexFunc(o.Blocks, func(b LaneBlock) bool { return b.at.After(said) }); i >= 0 {
			return i
		}
		return len(o.Blocks)
	})
	o.Settled = len(o.Blocks)
	for i, b := range o.Blocks {
		if b.Kind == BlockTool && b.Status == ToolRunning {
			o.Settled = i
			break
		}
	}
	return o, nil
}

// claimedWorktree is the worktree the latest claim made, for a lane whose record is gone.
func claimedWorktree(entries []journal.Entry) string {
	s := ""
	if i := foreman.LastClaim(entries); i >= 0 {
		s, _ = entries[i].Fields["worktree"].(string)
	}
	return s
}

// notes is the notes of the lane's latest run, oldest first, each placed by where.
func notes(entries []journal.Entry, where func(i int, said time.Time) int) []LaneNote {
	// The count of notes a brief has carried is internal/lane's to say.
	seen := lane.SaysCount(entries) - len(lane.PendingSays(entries))
	var out []LaneNote
	for i, e := range entries {
		switch msg, _ := e.Fields["msg"].(string); {
		case e.Kind == lanerec.KindClaim:
			out = nil
		case e.Kind == lane.KindSay && strings.TrimSpace(msg) != "":
			out = append(out, LaneNote{Text: oneLineText(msg), Seen: len(out) < seen, Block: where(i, e.Time)})
		}
	}
	return out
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
	// Another file in its place, as lane.TrimStream leaves, or a shorter one: start again.
	if l.file != nil && !os.SameFile(l.file, st) || st.Size() < l.offset {
		l.offset, l.blocks, l.usage, l.at, l.stops = 0, nil, nil, time.Time{}, view.StopHooks{}
		l.gen++
	}
	l.file = st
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

// partial is how claude begins the lines of a half-written message, which add nothing and are
// most of a stream.
var partial = []byte(`{"type":"stream_event"`)

// line adds what one line of the stream says. A line that is not an event adds nothing.
func (l *LaneLog) line(parser driver.StreamParser, line []byte) {
	if bytes.HasPrefix(line, partial) {
		return
	}
	var head struct {
		Type, Subtype, Wake, Timestamp string
		HookEvent                      string    `json:"hook_event"`
		HookID                         string    `json:"hook_id"`
		Output                         string    `json:"output"`
		Stderr                         string    `json:"stderr"`
		ExitCode                       int       `json:"exit_code"`
		WrittenAt                      time.Time `json:"written_at"`
	}
	// A field of another type leaves the rest of head filled, so the error is not needed: the
	// parser says what is not an event.
	_ = json.Unmarshal(line, &head)
	if head.Type == "hyperion" {
		if head.Subtype == "turn" {
			l.unanswered()
			l.usage = nil
			l.blocks = append(l.blocks, LaneBlock{Kind: BlockTurn, Text: oneLineText(head.Wake)})
		}
		return
	}
	before, had := l.at, len(l.blocks)
	// What this line adds was said at the latest time the stream has given.
	defer func() {
		for i := had; i < len(l.blocks); i++ {
			l.blocks[i].at = l.at
		}
	}()
	at, err := time.Parse(time.RFC3339Nano, head.Timestamp)
	if err == nil {
		l.at = at
	}
	if head.Type == "system" && head.HookEvent == "Stop" && !head.WrittenAt.IsZero() {
		l.at = head.WrittenAt
		switch head.Subtype {
		case "hook_started":
			l.stopStarted(head.HookID)
		case "hook_response":
			l.stops.End(head.HookID, l.at, head.ExitCode, head.Output, head.Stderr)
			l.stopChanged()
		}
		return
	}
	if head.Type == "assistant" {
		l.stops.Spoke()
	}
	if head.Type == "assistant" && thinks(line) {
		l.blocks = append(l.blocks, LaneBlock{Kind: BlockThink, Started: before, Ended: at})
	}
	if l.br == nil {
		l.br = bufio.NewReaderSize(nil, 64<<10)
	}
	l.br.Reset(bytes.NewReader(line))
	evs, err := parser.ParseStream(l.br)
	if err != nil {
		return
	}
	for _, e := range evs {
		switch e.Kind {
		case driver.StreamText:
			l.blocks = append(l.blocks, LaneBlock{Kind: BlockText, Text: cleanOutput(e.Text)})
		case driver.StreamToolCall:
			b := toolBlock(e, ToolRunning)
			b.Started = at
			l.blocks = append(l.blocks, b)
		case driver.StreamToolResult:
			i := l.call(e.ToolID)
			if i < 0 {
				continue
			}
			b := &l.blocks[i]
			b.answered(e.Text, e.IsError, at)
			if b.Status == ToolOK && toolClass(b.Tool) == classEdit {
				if d, ok := editDiff(line); ok {
					b.Added, b.Removed, b.Diff, b.DiffMore, b.created = d.added, d.removed, d.lines, d.more, d.created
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

// answered takes the answer to a call.
func (b *LaneBlock) answered(text string, failed bool, at time.Time) {
	b.Ended = at
	answer := view.Answer(text)
	b.Output, b.Earlier = outputTail(answer)
	if c := b.command; c != nil {
		b.background, b.committed = view.WentOn(answer), c.Committed(answer, failed)
		if c.Work == view.WorkTest {
			b.tested = c.Tested(answer, failed)
		}
	}
	// A refused call's result is an error too: it stays denied.
	if b.Status != ToolDenied {
		b.Status = ToolOK
		if failed {
			b.Status = ToolError
		}
	}
}

// stopStarted takes the start of a Stop hook. Those of one end of a turn are one block: the full
// verify (`hyp hook verify`), which is among them.
func (l *LaneLog) stopStarted(id string) {
	if l.stops.Begins(id) {
		l.stopAt = len(l.blocks)
		l.blocks = append(l.blocks, LaneBlock{Kind: BlockTool, Tool: "Verify", Text: "before the turn ends", id: id, hook: true})
	}
	l.stops.Start(id, l.at)
	l.stopChanged()
}

// stopChanged draws the verify's block again from what is now known of the hooks.
func (l *LaneLog) stopChanged() {
	if l.stopAt >= len(l.blocks) || !l.blocks[l.stopAt].hook {
		return
	}
	b := &l.blocks[l.stopAt]
	v, ok := l.stops.Verify()
	b.Started, b.Ended, b.Output, b.Earlier = v.Started, v.Ended, nil, 0
	switch {
	case !ok:
		b.Status = ToolNoResult
	case v.Ended.IsZero():
		b.Status = ToolRunning
	case v.Passed:
		b.Status = ToolOK
	default:
		b.Status = ToolError
		b.Output, b.Earlier = outputTail(v.Said)
	}
}

// thinks says whether an assistant line holds a thinking block, which the parser leaves out.
func thinks(line []byte) bool {
	if !bytes.Contains(line, []byte(`"thinking"`)) {
		return false
	}
	var m struct {
		Message struct {
			Content []struct{ Type string }
		}
	}
	if json.Unmarshal(line, &m) != nil {
		return false
	}
	return slices.ContainsFunc(m.Message.Content, func(c struct{ Type string }) bool { return c.Type == "thinking" })
}

// What is kept of a tool's answer: it can be far longer than anyone opens a line to read.
const (
	outputLines = 200
	outputBytes = 32 << 10
	outputCells = 500 // of one line
)

// outputTail is the end of a tool's answer as clean lines, and how many came before them. A
// line cut in two by the byte limit is left out.
func outputTail(s string) (lines []string, earlier int) {
	s = strings.TrimRight(s, "\r\n")
	if s == "" {
		return nil, 0
	}
	if cut := len(s) - outputBytes; cut > 0 {
		if i := strings.IndexByte(s[cut:], '\n'); i >= 0 {
			cut += i + 1
		}
		earlier = strings.Count(s[:cut], "\n")
		s = s[cut:]
	}
	lines = strings.Split(s, "\n")
	if n := len(lines) - outputLines; n > 0 {
		lines, earlier = lines[n:], earlier+n
	}
	for i, l := range lines {
		// A carriage return writes over the line: what stays is what came last.
		l = strings.TrimRight(l, "\r")
		l = l[strings.LastIndexByte(l, '\r')+1:]
		lines[i] = ansi.Truncate(cleanOutput(l), outputCells, "...")
	}
	return lines, earlier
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
var inputKeys = []string{"command", "file_path", "notebook_path", "path", "pattern", "url", "query", "description"}

// summaryMax bounds a tool call's line.
const summaryMax = 200

// commandBytes bounds what is kept of a command line: one may hold a whole file.
const commandBytes = 8 << 10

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
	b := LaneBlock{Kind: BlockTool, Tool: oneLineText(e.Tool), Text: ansi.Truncate(oneLineText(what), summaryMax, "..."), Status: status, id: e.ToolID}
	str := func(k string) string { s, _ := in[k].(string); return s }
	b.path = oneLineText(orElse(str("file_path"), orElse(str("notebook_path"), str("path"))))
	b.seek = ansi.Truncate(oneLineText(orElse(str("pattern"), str("query"))), summaryMax, "...")
	b.desc = ansi.Truncate(oneLineText(str("description")), summaryMax, "...")
	if line := str("command"); line != "" && b.Tool == "Bash" {
		line = line[:min(len(line), commandBytes)]
		b.command = &shell{line, view.ParseCommand(line)}
	}
	return b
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
	s := e.Time.UTC().Format("2006-01-02 15:04:05Z") + " " + oneLineText(e.Kind)
	for _, k := range eventFields {
		if v, ok := e.Fields[k].(string); ok && v != "" {
			s += " " + k + "=" + ansi.Truncate(oneLineText(v), summaryMax, "...")
		}
	}
	return LaneBlock{Kind: BlockEvent, Text: s, at: e.Time}
}

// BeatLine says when the lane last gave a sign of life.
func BeatLine(b *hook.Beat, now time.Time) string {
	if b == nil {
		return "no heartbeat yet"
	}
	return "heartbeat " + formatAge(now.Sub(b.Time)) + " ago: " + oneLineText(strings.TrimSpace(b.Event+" "+b.Tool))
}

// cleanOutput drops the escape sequences, the control characters and the unseen ones of text a
// model or a tool wrote, which goes to a terminal, and widens its tabs.
func cleanOutput(s string) string {
	s = strings.ReplaceAll(ansi.Strip(s), "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) || unseen(r) {
			return -1
		}
		return r
	}, s)
}

func oneLineText(s string) string { return strings.Join(strings.Fields(cleanOutput(s)), " ") }
