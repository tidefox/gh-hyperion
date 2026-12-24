package view

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

// maxProof bounds the proof lines an item carries: the latest ones.
const maxProof = 5

// Telemetry is what was measured of an item's latest run, from its claim on. A figure that
// was not measured is zero or nil, and a viewer leaves it out.
type Telemetry struct {
	Claimed time.Time `json:"claimed"`
	Closed  time.Time `json:"closed,omitzero"` // zero while the lane is open
	Harness string    `json:"harness,omitempty"`
	Model   string    `json:"model,omitempty"`
	Effort  string    `json:"effort,omitempty"`
	Wakes   int       `json:"wakes"` // failure and review wakes
	// Refused counts the refused tool calls the journal holds; nil for a lane with no
	// headless turn, where none can be seen.
	Refused *int `json:"refused,omitempty"`

	// Tokens and CostUSD are the sums of the Measured of the Turns headless turns, the last
	// at MeasuredAt. CostUSD is the CLI's own estimate, not a bill.
	Tokens     *usage.Tokens `json:"tokens,omitempty"`
	CostUSD    float64       `json:"cost_usd,omitempty"`
	Turns      int           `json:"turns,omitempty"`
	Measured   int           `json:"measured,omitempty"`
	MeasuredAt time.Time     `json:"measured_at,omitzero"`

	StreamFacts
}

// StreamFacts is what only a headless lane's stream says.
type StreamFacts struct {
	// Worked is the time the finished turns took.
	Worked time.Duration `json:"worked,omitempty"`
	// Context is the tokens in the main loop's context at its last message, at ContextAt;
	// Window is the model's limit, zero until a turn's result has said it.
	Context   int       `json:"context,omitempty"`
	Window    int       `json:"window,omitempty"`
	ContextAt time.Time `json:"context_at,omitzero"`
	// Calls are the times of the latest tool calls, oldest first.
	Calls []time.Time `json:"calls,omitempty"`
	// Work is what each of Calls was for, one of the Work kinds, in the same order.
	Work []string `json:"work,omitempty"`
	// Files are the files the lane's edit tools changed, the most changed first. A change
	// made by a command is not among them.
	Files []FileEdit `json:"files,omitempty"`

	verify verifyRun
	marks  []streamMark // for View.Events
}

// streamMark is an event only the stream shows: a verify started, or a commit made.
type streamMark struct {
	at   time.Time
	kind string
	id   string // the call or hook
}

// The kinds of work a tool call is.
const (
	WorkRead = "reading" // reading and searching
	WorkEdit = "editing"
	WorkTest = "testing" // the verify command, or a test, build or lint command
	WorkRun  = "running" // any other command or tool
)

// FileEdit is the lines a lane's edits added to and removed from one file, summed over the
// edits: a line changed twice counts twice.
type FileEdit struct {
	Path    string `json:"path"` // relative to the worktree when it is inside it
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
}

// maxCalls bounds the tool call times kept.
const maxCalls = 2000

// streamCache holds what each stream file says as of its size and time, so that a Loader
// reads a stream again only when it has changed.
type streamCache map[string]streamSum

type streamSum struct {
	size  int64
	mod   time.Time
	facts StreamFacts
}

func (b builder) proof(v *View, it foreman.SnapshotItem) []string {
	entries, err := b.journals().Read(b.o.Project, it.ID)
	if err != nil {
		if it.Lane == "" && b.o.Events < 0 { // else the lane or the events report it
			b.problem(v, "journal of %s: %v", it.ID, err)
		}
		return nil
	}
	var lines []string
	for _, e := range foreman.Run(entries) {
		if s, _ := e.Fields["proof"].(string); s != "" && !slices.Contains(lines, s) {
			lines = append(lines, s)
		}
	}
	return lines[max(0, len(lines)-maxProof):]
}

// telemetry is what was measured of the item's latest run; nil if no lane ever claimed it.
func (b builder) telemetry(v *View, item string) *Telemetry {
	entries, err := b.journals().Read(b.o.Project, item)
	if err != nil {
		return nil // proof or the lane reports it
	}
	at := -1
	for i, e := range entries {
		switch e.Kind {
		case lanerec.KindClaim:
			at = i
		case lanerec.KindClaimAborted:
			at = -1
		}
	}
	if at < 0 {
		return nil
	}
	run := entries[at:]
	claim := run[0]
	str := func(k string) string { s, _ := claim.Fields[k].(string); return s }
	sum := lanerec.SummarizeRun(run)
	t := &Telemetry{Claimed: claim.Time, Harness: str("harness"), Model: sum.Model, Effort: str("effort"), Wakes: sum.Wakes}
	refused := 0
	for _, e := range run {
		switch e.Kind {
		case lanerec.KindClose:
			t.Closed = e.Time
		case lane.KindPermissionDenied:
			refused++
		case usage.KindTurnUsage:
			t.MeasuredAt = e.Time
		}
	}
	cost, headless := usage.RunTurnCost(run)
	if !headless {
		return t
	}
	t.Refused = &refused
	t.Turns, t.Measured = cost.Turns, cost.Measured
	if cost.Measured > 0 {
		t.Tokens, t.CostUSD = &cost.Tokens, cost.CostUSD
	}
	t.StreamFacts = b.stream(v, item)
	if wt := str("worktree"); wt != "" && len(t.Files) > 0 {
		t.Files = slices.Clone(t.Files) // the cache keeps the paths as written
		for i := range t.Files {
			t.Files[i].Path = strings.TrimPrefix(t.Files[i].Path, strings.TrimSuffix(wt, "/")+"/")
		}
	}
	return t
}

func (b builder) stream(v *View, item string) StreamFacts {
	path, err := b.jr.File(b.o.Project, item, lane.StreamExt)
	if err != nil {
		b.problem(v, "stream of %s: %v", item, err)
		return StreamFacts{}
	}
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return StreamFacts{}
	}
	if err == nil {
		if c, ok := b.streams[path]; ok && c.size == fi.Size() && c.mod.Equal(fi.ModTime()) {
			return c.facts
		}
		var f StreamFacts
		if f, err = readStream(path, fi.ModTime(), b.o.Verify); err == nil {
			if b.streams != nil {
				b.streams[path] = streamSum{size: fi.Size(), mod: fi.ModTime(), facts: f}
			}
			return f
		}
	}
	b.problem(v, "stream of %s: %v", item, err)
	return StreamFacts{}
}

// streamLine is the parts of a stream line that readStream takes.
type streamLine struct {
	Type      string    `json:"type"`
	Subtype   string    `json:"subtype"`
	Wake      string    `json:"wake"`
	Parent    string    `json:"parent_tool_use_id"`
	Timestamp time.Time `json:"timestamp"`
	Message   struct {
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   struct {
			Input       int `json:"input_tokens"`
			CacheCreate int `json:"cache_creation_input_tokens"`
			CacheRead   int `json:"cache_read_input_tokens"`
			Output      int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
	Result     json.RawMessage `json:"tool_use_result"` // an object, or an error's text
	DurationMS int64           `json:"duration_ms"`
	Models     map[string]struct {
		Window int `json:"contextWindow"`
	} `json:"modelUsage"`
	// Meta says of a tool's result whether the call was refused, and so never ran.
	Meta []struct {
		ID     string `json:"id"`
		NotRun string `json:"non_execution_kind"`
	} `json:"tool_result_meta"`

	// A hook's line. It carries the time it was written, not a timestamp.
	HookEvent string    `json:"hook_event"`
	HookID    string    `json:"hook_id"`
	Output    string    `json:"output"`
	Stderr    string    `json:"stderr"`
	ExitCode  int       `json:"exit_code"`
	WrittenAt time.Time `json:"written_at"`
}

// streamBlock is the parts of a message's content block that readStream takes.
type streamBlock struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	Input struct {
		Command    string `json:"command"`
		Background bool   `json:"run_in_background"`
	} `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

// answer is what a tool's result says: a text, or a list of blocks with one.
func (b streamBlock) answer() string {
	var s string
	if json.Unmarshal(b.Content, &s) == nil {
		return Answer(s)
	}
	var parts []struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(b.Content, &parts)
	for _, p := range parts {
		s += p.Text
	}
	return Answer(s)
}

// streamMarks are what a line that readStream parses holds one of.
var streamMarks = [][]byte{[]byte(`"assistant"`), []byte(`"tool_use_result"`), []byte(`"result"`), []byte(`"hyperion"`), []byte(`"hook_event":"Stop"`)}

// readStream reads what a stream file says of the lane's latest run: the lines from the last
// turn a claim asked for. A line that does not parse is skipped: the runner keeps whatever
// claude printed, and the last line may be half written. mod dates a message that carries no
// time of its own; verify is the project's verify command, as in Options.
func readStream(path string, mod time.Time, verify string) (StreamFacts, error) {
	var out StreamFacts
	f, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer f.Close()
	files := map[string]*FileEdit{}
	windows := map[string]int{}
	asked := map[string]Command{} // the calls of git commit and of the full verify with no result yet
	var stops StopHooks
	stopped := func() { // takes what they say, once nothing can change it
		if v, ok := stops.Verify(); ok {
			out.marks = append(out.marks, streamMark{v.Started, EventVerifyStarted, v.ID})
			out.verify.start(v.ID, v.Started)
			if !v.Ended.IsZero() {
				out.verify.end(v.ID, v.Ended, v.Passed)
			}
		}
		stops = StopHooks{}
	}
	model := ""
	br := bufio.NewReader(f)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return StreamFacts{}, err
		}
		// Most of a stream is partial messages: only a line that may matter is parsed.
		var l streamLine
		if slices.ContainsFunc(streamMarks, func(m []byte) bool { return bytes.Contains(line, m) }) &&
			json.Unmarshal(line, &l) == nil {
			switch l.Type {
			case "hyperion":
				stopped()
				out.verify.running = nil // a new turn: whatever the last one left has ended
				if l.Wake == "claim" {
					out, model = StreamFacts{}, ""
					clear(files)
				}
			case "assistant":
				stops.Spoke()
				for _, bl := range l.blocks() {
					if bl.Type != "tool_use" || l.Timestamp.IsZero() {
						continue
					}
					full := bl.Name == "Bash" && RunsVerify(bl.Input.Command, verify)
					out.Calls = append(out.Calls, l.Timestamp)
					out.Work = append(out.Work, workOf(bl.Name, bl.Input.Command, full))
					if full {
						out.marks = append(out.marks, streamMark{l.Timestamp, EventVerifyStarted, bl.ID})
						if !bl.Input.Background { // a background call's result is not its end
							out.verify.start(bl.ID, l.Timestamp)
						}
					}
					if full || bl.Name == "Bash" && runsCommit(bl.Input.Command) {
						asked[bl.ID] = ParseCommand(bl.Input.Command)
					}
				}
				u := l.Message.Usage
				if n := u.Input + u.CacheCreate + u.CacheRead + u.Output; n > 0 && l.Parent == "" {
					out.Context, out.ContextAt, model = n, l.Timestamp, l.Message.Model
					if out.ContextAt.IsZero() {
						out.ContextAt = mod
					}
				}
			case "user":
				addEdit(files, l.Result)
				for _, m := range l.Meta {
					if m.NotRun != "" {
						out.marks = slices.DeleteFunc(out.marks, func(k streamMark) bool { return k.id == m.ID })
					}
				}
				if len(asked) == 0 {
					break
				}
				for _, bl := range l.blocks() {
					c, ok := asked[bl.ToolUseID]
					if !ok {
						continue
					}
					delete(asked, bl.ToolUseID)
					answer := bl.answer()
					out.verify.end(bl.ToolUseID, l.Timestamp, c.Verified(verify, answer, bl.IsError) == Passed)
					if c.Committed(answer, bl.IsError) && !l.Timestamp.IsZero() {
						out.marks = append(out.marks, streamMark{l.Timestamp, EventCommitted, bl.ToolUseID})
					}
				}
			case "system":
				switch {
				case l.HookEvent != "Stop" || l.WrittenAt.IsZero():
				case l.Subtype == "hook_started":
					if stops.Begins(l.HookID) {
						stopped()
					}
					stops.Start(l.HookID, l.WrittenAt)
				case l.Subtype == "hook_response":
					stops.End(l.HookID, l.WrittenAt, l.ExitCode, l.Output, l.Stderr)
				}
			case "result":
				stopped()
				out.verify.running = nil
				out.Worked += time.Duration(l.DurationMS) * time.Millisecond
				for name, m := range l.Models {
					windows[name] = m.Window
				}
			}
		}
		if err == io.EOF {
			break
		}
	}
	stopped()
	out.Window = windows[model]
	cut := max(0, len(out.Calls)-maxCalls)
	out.Calls, out.Work = out.Calls[cut:], out.Work[cut:]
	for _, e := range files {
		out.Files = append(out.Files, *e)
	}
	slices.SortFunc(out.Files, func(a, b FileEdit) int {
		return cmp.Or(cmp.Compare(b.Added+b.Removed, a.Added+a.Removed), cmp.Compare(a.Path, b.Path))
	})
	return out, nil
}

// blocks are the message's content blocks; none for a message that is plain text.
func (l streamLine) blocks() []streamBlock {
	var raw []json.RawMessage
	if json.Unmarshal(l.Message.Content, &raw) != nil {
		return nil
	}
	out := make([]streamBlock, len(raw))
	for i, r := range raw {
		// A tool whose input has another shape still leaves its type, ID and name.
		_ = json.Unmarshal(r, &out[i])
	}
	return out
}

// addEdit counts the lines of an edit or a write from a tool's result. Another tool's result,
// or a refused or failed call's, names no file with a patch and counts nothing.
func addEdit(files map[string]*FileEdit, raw json.RawMessage) {
	var r struct {
		Type    string `json:"type"`
		Path    string `json:"filePath"`
		Content string `json:"content"`
		Patch   *[]struct {
			Lines []string `json:"lines"`
		} `json:"structuredPatch"`
	}
	if json.Unmarshal(raw, &r) != nil || r.Path == "" || r.Patch == nil {
		return
	}
	added, removed := 0, 0
	// A new file has no patch: every line of it was added.
	if r.Type == "create" && r.Content != "" {
		added = strings.Count(strings.TrimSuffix(r.Content, "\n"), "\n") + 1
	}
	for _, h := range *r.Patch {
		for _, l := range h.Lines {
			switch {
			case strings.HasPrefix(l, "+"):
				added++
			case strings.HasPrefix(l, "-"):
				removed++
			}
		}
	}
	e := files[r.Path]
	if e == nil {
		e = &FileEdit{Path: r.Path}
		files[r.Path] = e
	}
	e.Added += added
	e.Removed += removed
}
