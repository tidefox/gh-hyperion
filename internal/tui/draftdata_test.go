package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/driver"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/opbrief"
	"github.com/tidefox/gh-hyperion/internal/usage"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The drawings' data. The lanes are real journals and streams in a state directory, read as the
// UI reads them; the rest is a View.

// draftNow is the drawings' clock. Their times are local ones.
var draftNow = time.Date(2026, 12, 22, 21, 58, 4, 0, time.Local)

// draftAt is a time of the drawings' evening.
func draftAt(h, m, s int) time.Time { return time.Date(2026, 12, 22, h, m, s, 0, time.Local) }

// draftSecs is a time that many seconds after t.
func draftSecs(t time.Time, s float64) time.Time {
	return t.Add(time.Duration(s * float64(time.Second)))
}

// draftStream writes a headless lane's stream as claude does.
type draftStream struct {
	worktree string
	at       time.Time
	calls    int
	b        strings.Builder
}

func (s *draftStream) line(v map[string]any) {
	v["timestamp"] = s.at.UTC().Format(time.RFC3339Nano)
	raw, _ := json.Marshal(v)
	s.b.Write(append(raw, '\n'))
}

func (s *draftStream) turn(wake string) {
	s.b.WriteString(`{"type":"hyperion","subtype":"turn","session_id":"s","wake":"` + wake + `","resume":false}` + "\n")
}

func (s *draftStream) wait(secs float64) { s.at = draftSecs(s.at, secs) }

func (s *draftStream) says(block map[string]any) {
	s.line(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{block}}})
}

func (s *draftStream) text(t string) { s.says(map[string]any{"type": "text", "text": t}) }

func (s *draftStream) think(secs float64) {
	s.wait(secs)
	s.says(map[string]any{"type": "thinking", "thinking": ""})
}

// call is a tool call with no answer yet.
func (s *draftStream) call(tool string, input map[string]any) string {
	s.calls++
	id := fmt.Sprintf("t%d", s.calls)
	s.says(map[string]any{"type": "tool_use", "id": id, "name": tool, "input": input})
	return id
}

// tool is a tool call and its answer.
func (s *draftStream) tool(tool string, input map[string]any, secs float64, answer string, failed bool, result any) {
	id := s.call(tool, input)
	s.wait(secs)
	l := map[string]any{"type": "user", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": id, "content": answer, "is_error": failed}}}}
	if result != nil {
		l["tool_use_result"] = result
	}
	s.line(l)
}

func (s *draftStream) bash(command, description string, secs float64, answer string, failed bool) {
	s.tool("Bash", map[string]any{"command": command, "description": description}, secs, answer, failed, nil)
}

// draftLane is one lane of the drawings.
type draftLane struct {
	item, ref, title, slot string
	claimed                time.Time
	stream                 func(s *draftStream)
	journal                func(add func(at time.Time, kind string, fields map[string]any))
}

// draftVerify is the project's verify command.
const draftVerify = "go vet ./... && go test ./..."

const draftAsk = "Which rounding rule should tax use? Both pass today's tests. They differ by a cent on some orders." +
	" a) Round each line: Matches the printed receipt. (recommended)" +
	" b) Round the total once: Fewer steps, but a receipt can be a cent off."

var draftLanes = []draftLane{
	{item: "PVTI_41", ref: "acme/widgets#41", title: "Cart total with coupons", slot: "1", claimed: draftAt(21, 46, 0),
		stream: func(s *draftStream) {
			total, test := s.worktree+"/internal/cart/total.go", s.worktree+"/internal/cart/total_test.go"
			s.text("I will write the failing test first, then fix the total.")
			s.wait(20)
			s.tool("Write", map[string]any{"file_path": test}, 0.1, "File created", false, map[string]any{
				"type": "create", "filePath": test, "content": strings.Repeat("line\n", 28), "structuredPatch": []any{}})
			s.wait(5)
			s.bash("go test ./internal/cart", "Run the cart tests", 1.9, "--- FAIL: TestTotal\n2 failed, as expected", true)
			s.wait(5)
			s.text("The test fails for the right reason: a big coupon goes below zero.")
			for i := range 6 {
				s.tool("Read", map[string]any{"file_path": fmt.Sprintf("%s/internal/cart/part%d.go", s.worktree, i)}, 0.4, "package cart", false, nil)
			}
			for range 3 {
				s.tool("Grep", map[string]any{"pattern": "Coupon", "path": s.worktree + "/internal/cart"}, 0.55, "total.go", false, nil)
			}
			s.think(12)
			s.tool("Edit", map[string]any{"file_path": total}, 0.1, "File updated", false, map[string]any{
				"filePath": total, "structuredPatch": []any{map[string]any{"oldStart": 41, "newStart": 41, "lines": []string{
					" func Total(items []Item, c Coupon) Money {",
					"-    return sum(items) - c.Amount",
					"+    total := sum(items) - c.Amount",
					"+    if total < 0 {",
					"+        return 0",
					"+    }",
					"+    return total",
					" }",
				}}}})
			s.wait(5)
			s.bash("go test ./internal/cart", "Run the cart tests", 2.1, "14 passed", false)
			s.wait(5)
			s.bash(`git commit -am "fix(cart): keep a total at zero or above"`, "Commit the fix", 0.1, "1 file changed", false)
			s.wait(5)
			s.text("The rule holds for one coupon and for several. Running every check before I hand this over.")
			s.at = draftAt(21, 57, 26)
			s.call("Bash", map[string]any{"command": draftVerify, "description": "go vet, go test, 31 packages"})
		},
	},
	{item: "PVTI_42", ref: "acme/widgets#42", title: "Pick the rounding rule", slot: "3", claimed: draftAt(21, 49, 44),
		stream: func(s *draftStream) {
			s.text("Tax is added in two places, and they round differently. I can make them agree, but the choice changes what a customer pays, so it is yours.")
			for i := range 9 {
				s.tool("Read", map[string]any{"file_path": fmt.Sprintf("%s/internal/%s/part%d.go", s.worktree, []string{"tax", "receipts"}[i%2], i)}, 0.5, "package tax", false, nil)
			}
			for i := range 5 {
				s.tool("Grep", map[string]any{"pattern": "Round", "path": s.worktree + "/internal/" + []string{"tax", "receipts"}[i%2]}, 0.95, "round.go", false, nil)
			}
			s.bash("go run ./cmd/compare-orders", "Compared 200 sample orders", 6, "3 differ by one cent", false)
			s.wait(1)
			s.b.WriteString(`{"type":"result","stop_reason":"end_turn"}` + "\n")
		},
		journal: func(add func(time.Time, string, map[string]any)) {
			add(draftAt(21, 54, 0), lanerec.KindNeedsYou, map[string]any{"failure_kind": foreman.KindRuling, "reason": draftAsk, "previous_status": "In progress"})
		},
	},
	{item: "PVTI_44", ref: "acme/widgets#44", title: "Search by colour", slot: "2", claimed: draftAt(21, 55, 0),
		stream: func(s *draftStream) {
			s.at = draftAt(21, 58, 2)
			s.call("Read", map[string]any{"file_path": s.worktree + "/internal/search"})
		},
	},
	{item: "PVTI_39", ref: "acme/widgets#39", title: "Fix empty cart crash", slot: "4", claimed: draftAt(21, 38, 0),
		stream: func(s *draftStream) { s.text("An empty cart now shows a friendly page and no error.") },
		journal: func(add func(time.Time, string, map[string]any)) {
			add(draftAt(21, 47, 0), lanerec.KindPush, map[string]any{"sha": "3f2a91c", "pr": 52})
			add(draftAt(21, 51, 0), lanerec.KindReview, map[string]any{"pr": 52})
			add(draftAt(21, 51, 0), lanerec.KindNeedsYou, map[string]any{"failure_kind": foreman.KindGate, "reason": "a human gate holds it", "previous_status": "In review"})
		},
	},
}

// draftState writes the lanes to a new state directory.
func draftState(t *testing.T) string {
	t.Helper()
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range draftLanes {
		wt := "/work/acme-widgets-" + l.slot
		rec := lanerec.Info{Project: "acme-widgets", Item: l.item, Ref: l.ref, Title: l.title, Lane: l.slot,
			Harness: "claude", Model: "claude-sonnet-5-6", Effort: "medium", Runner: lanerec.RunnerHeadless, Worktree: wt}
		if err := lanerec.WriteState(jr, rec); err != nil {
			t.Fatal(err)
		}
		add := func(at time.Time, kind string, fields map[string]any) {
			jr.Now = func() time.Time { return at }
			if _, err := jr.Append("acme-widgets", l.item, kind, fields); err != nil {
				t.Fatal(err)
			}
		}
		add(l.claimed, lanerec.KindClaim, map[string]any{"lane": l.slot, "worktree": wt, "model": rec.Model, "effort": rec.Effort})
		add(l.claimed, usage.KindHeadlessTurn, nil)
		if l.journal != nil {
			l.journal(add)
		}
		s := draftStream{worktree: wt, at: l.claimed.Add(5 * time.Second)}
		s.turn("claim")
		l.stream(&s)
		p, err := jr.File("acme-widgets", l.item, lane.StreamExt)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s.b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return jr.Root
}

// draftCalls is tool calls whose counts over the twelve minutes before the clock are levels, one
// cell each.
func draftCalls(levels string) (calls []time.Time, work []string) {
	start, cells := draftNow.Add(-12*time.Minute), []rune(levels)
	step := 12 * time.Minute / time.Duration(len(cells))
	for i, r := range cells {
		for n := range int(r-'\u2581') + 1 {
			// The first call is at the very start and the last at the very end.
			at := start.Add(time.Duration(i)*step + time.Duration(n)*step/10)
			if i == len(cells)-1 && n == int(r-'\u2581') {
				at = draftNow
			}
			calls = append(calls, at)
			work = append(work, []string{view.WorkRead, view.WorkEdit, view.WorkTest}[i*3/len(cells)])
		}
	}
	return calls, work
}

func draftItem(n int, title, status, priority, size string) view.Item {
	it := view.Item{Title: title, Status: status, Priority: priority, Size: size, Kind: "Issue"}
	if n == 0 {
		it.ID, it.Kind = "PVTI_draft_"+strings.ReplaceAll(title, " ", "_"), "DraftIssue"
		return it
	}
	it.ID, it.Ref = fmt.Sprintf("PVTI_%d", n), fmt.Sprintf("acme/widgets#%d", n)
	return it
}

func draftRun(claimed time.Time, cost float64, out int64, context int, files ...view.FileEdit) *view.Telemetry {
	refused := 0
	r := &view.Telemetry{Claimed: claimed, Model: "claude-sonnet-5-6", Effort: "medium", Refused: &refused,
		CostUSD: cost, Turns: 1, Measured: 1, MeasuredAt: draftNow}
	if out > 0 {
		r.Tokens = &usage.Tokens{Output: out}
	}
	r.Context, r.Window, r.ContextAt = context, 200000, draftNow
	r.Files = files
	return r
}

// draftView is the board and the lanes as the snapshot has them.
func draftView() view.View {
	coupons := draftItem(41, "Cart total with coupons", "In progress", "P1", "M")
	coupons.Lane = "1"
	coupons.Telemetry = draftRun(draftAt(21, 46, 0), 0.31, 13800, 78000,
		view.FileEdit{Path: "internal/cart/total.go", Added: 5, Removed: 1},
		view.FileEdit{Path: "internal/cart/total_test.go", Added: 28},
		view.FileEdit{Path: "docs/pricing.md", Added: 2, Removed: 9})
	coupons.Telemetry.Calls, coupons.Telemetry.Work = draftCalls("▁▂▅▇▆▃▂▁▂▃▆█▇▅▂▁▁▃▅▆▇▅▃▂▄▆▇█▆▄▅▇▆▅")
	coupons.Checks = []view.Check{{Text: "Total never below zero", State: view.CheckMet}, {Text: "Several coupons add up", State: view.CheckMet},
		{Text: "New test file", State: view.CheckMet}, {Text: "Full verify passes", State: view.CheckNow}}

	rounding := draftItem(42, "Pick the rounding rule", "Needs you", "P1", "S")
	rounding.Lane, rounding.From, rounding.Waits = "3", "In progress", foreman.KindRuling+": "+draftAsk
	rounding.Telemetry = draftRun(draftAt(21, 49, 44), 0.12, 5200, 41000)
	rounding.Checks = []view.Check{{Text: "One rounding rule", State: view.CheckOpen}, {Text: "Receipts match the total", State: view.CheckOpen}}

	colour := draftItem(44, "Search by colour", "In progress", "P2", "S")
	colour.Lane = "2"
	colour.Telemetry = draftRun(draftAt(21, 55, 0), 0.06, 0, 0)

	crash := draftItem(39, "Fix empty cart crash", "Needs you", "P1", "XS")
	crash.Lane, crash.From, crash.Waits = "4", "In review", foreman.KindGate+": a human gate holds it"
	crash.PR = &foreman.SnapshotPR{Item: crash.ID, PR: 52, URL: "https://github.com/acme/widgets/pull/52", Head: "3f2a91c",
		State: "open", Verdict: verdictGreen, Checks: foreman.SnapshotChecks{Counted: 6, Passed: 6}, Seen: draftNow}
	crash.Telemetry = draftRun(draftAt(21, 38, 0), 0.18, 0, 0, view.FileEdit{Path: "internal/cart/page.go", Added: 9, Removed: 2})

	export := draftItem(45, "Export orders as CSV", "Ready", "P1", "M")
	export.WaitsOn = []string{"#41"}
	ready := []view.Item{export, draftItem(46, "Faster image upload", "Ready", "P1", "S")}

	done := func(n int, title, priority, size string, cost float64, mins int) view.Item {
		it := draftItem(n, title, "Done", priority, size)
		it.DoneAt = draftNow.Add(-time.Duration(40-n) * 7 * time.Minute)
		it.Telemetry = draftRun(it.DoneAt.Add(-time.Duration(mins)*time.Minute), cost, 0, 0)
		it.Telemetry.Closed = it.DoneAt
		return it
	}
	dones := []view.Item{done(38, "Send receipts by email", "P1", "M", 0.42, 18), done(37, "Trim spaces in names", "P2", "XS", 0.09, 5),
		done(36, "Keep the cart after login", "P1", "S", 0.266, 11), done(35, "Show stock on the list", "P2", "S", 0.22, 9)}
	for n := 34; n > 29; n-- {
		dones = append(dones, done(n, fmt.Sprintf("Older work %d", n), "P2", "S", 0.2, 10))
	}
	inbox := []view.Item{draftItem(0, "Dark mode for receipts", "Inbox", "P3", "S"), draftItem(0, "Bulk edit of prices", "Inbox", "P2", "M")}
	for i := range 5 {
		inbox = append(inbox, draftItem(0, fmt.Sprintf("Later idea %d", i+1), "Inbox", "P3", "S"))
	}
	needs, working := []view.Item{rounding, crash}, []view.Item{coupons, colour}

	v := view.View{Project: "acme-widgets", Built: draftNow,
		Snapshot: view.SnapshotInfo{Present: true, Taken: draftNow.Add(-20 * time.Second), Age: 20 * time.Second},
		BaseCI:   view.BaseCI{Branch: "main", Verdict: foreman.BaseCIPassing, Seen: draftNow},
		Groups: []view.Group{{Name: view.GroupNeedsYou, Status: "Needs you", Items: needs}, {Name: view.GroupWorking, Status: "In progress", Items: working},
			{Name: view.GroupInReview, Status: "In review"}, {Name: view.GroupReady, Status: "Ready", Items: ready}, {Name: view.GroupInbox, Status: "Inbox", Items: inbox}},
		Columns: []view.Column{{Status: "Inbox", Items: inbox}, {Status: "Ready", Items: ready}, {Status: "In progress", Items: working},
			{Status: "In review"}, {Status: "Needs you", Items: needs}, {Status: "Done", Items: dones}},
		VerifyTook: 62 * time.Second,
	}
	for _, it := range []view.Item{coupons, colour, rounding, crash} {
		state := view.LaneWorking
		if it.Status == "Needs you" {
			state = view.LaneNeedsYou
		}
		v.Lanes = append(v.Lanes, view.Lane{Slot: it.Lane, Item: it.ID, Ref: it.Ref, Title: it.Title, Status: it.Status, State: state,
			Harness: "claude", Model: "claude-sonnet-5-6", Worktree: "/work/acme-widgets-" + it.Lane, PR: it.PR,
			Heartbeat: &view.Beat{Time: draftNow, Event: "PreToolUse", Tool: "Bash"}})
	}
	return v
}

// draftPools is the drawings' quota: the week began on Saturday at 22:00.
func draftPools(time.Time) ([]PacePool, error) {
	return []PacePool{{Name: "claude", Harness: "claude", Mode: "even", Window: "seven_day", Target: 0.8, MaxAge: time.Hour, Readings: []PaceReading{
		{Window: "five_hour", Used: 0.18, Short: true, Period: 5 * time.Hour, ResetsAt: draftAt(24, 30, 0)},
		{Window: "seven_day", Used: 0.42, Period: 7 * 24 * time.Hour, ResetsAt: draftAt(22, 0, 0).AddDate(0, 0, 4)},
	}}}, nil
}

// draftOptions is the UI on the drawings' state.
func draftOptions(t *testing.T) Options {
	t.Helper()
	th, err := NamedTheme("tidefox-blue", NerdGlyphs())
	if err != nil {
		t.Fatal(err)
	}
	return Options{Theme: th, Now: func() time.Time { return draftNow }, Lanes: LaneLogs(draftState(t), "acme-widgets"),
		Dir: "/work/acme-widgets", Pace: draftPools, Slots: 4, Verify: draftVerify, Talk: &draftTalker{},
		Getenv: func(string) string { return "" }}
}

// draftModel is the UI at w by h with v read, and every lane but #39 seen.
func draftModel(t *testing.T, w, h int, v view.View, o Options) Model {
	t.Helper()
	m := New(o)
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: w, Height: h})
	m = talkDeliver(m, m.readQuota())
	m = talkDeliver(m, m.listTalks())
	next, cmd := m.Update(viewMsg{v: v, changed: true})
	m = talkDeliver(next.(Model), cmd)
	for _, l := range draftLanes {
		if l.item != "PVTI_39" {
			m.seen.at[l.item] = draftNow
		}
	}
	// The lanes' worktrees are not there to count.
	facts := rowsMsg{}
	for id, f := range m.facts {
		facts[id] = f
	}
	for id, d := range map[string]diffStat{"PVTI_41": {35, 10}, "PVTI_39": {9, 2}} {
		f := facts[id]
		f.diff = &d
		facts[id] = f
	}
	return send(m, facts)
}

// draftOpen puts the cursor on an item and reads its conversation.
func draftOpen(t *testing.T, m Model, id string) Model {
	t.Helper()
	m = do(selectItem(t, m, id))
	return talkDeliver(m, m.pollStream())
}

// draftTalker is the drawings' conductor. Its one turn proposes two slices.
type draftTalker struct{ fakeTalker }

const draftSet = `{"changes":[
 {"op":"add","key":"store","title":"Store gift cards and their balance","priority":"P1","size":"S",
  "body":"` + "```hyperion\\nclass = \\\"routine\\\"\\npaths = [\\\"internal/giftcard\\\"]\\ndone_when = \\\"Balance never goes below zero\\\"\\n```" + `"},
 {"op":"add","key":"pay","title":"Pay with a gift card at checkout","priority":"P1","size":"M",
  "body":"` + "```hyperion\\nclass = \\\"routine\\\"\\npaths = [\\\"internal/checkout\\\"]\\ndone_when = \\\"Card and gift card split the total\\\"\\n```" + `"},
 {"op":"block","item":"pay","by":"store"},
 {"op":"promote","item":"store"},
 {"op":"promote","item":"pay"}
]}`

func (f *draftTalker) Turn(_, _ string, on func(driver.StreamEvent)) (TalkResult, error) {
	call := func(id, tool string, input map[string]any) {
		raw, _ := json.Marshal(input)
		on(driver.StreamEvent{Kind: driver.StreamToolCall, Tool: tool, ToolID: id, Input: raw})
		on(driver.StreamEvent{Kind: driver.StreamToolResult, ToolID: id, Text: "read"})
	}
	call("b", "Bash", map[string]any{"command": "hyp board --json", "description": "Read the board"})
	for i := range 11 {
		call(fmt.Sprintf("r%d", i), "Read", map[string]any{"file_path": fmt.Sprintf("/work/acme-widgets/internal/payment/part%d.go", i)})
	}
	on(driver.StreamEvent{Kind: driver.StreamText, Text: "This fits in two small slices. The second needs the first, because both touch the checkout total. Nothing is written until you say yes."})
	return TalkResult{Session: "s-1", Model: "claude-opus-5-6", CostUSD: 0.22, ContextTokens: 31000, ContextWindow: 200000,
		Proposals: []TalkProposal{{ID: "gift-cards", Set: []byte(draftSet), Diff: "+ add 2",
			Command: []string{"hyp", "board", "apply", "gift-cards.json", "--yes"}, CommandLine: "hyp board apply gift-cards.json --yes"}}}, nil
}

// draftTrends fills v with what the Telemetry view draws.
func draftTrends(v *view.View) {
	hour := draftAt(21, 0, 0)
	reset := draftAt(22, 0, 0).AddDate(0, 0, 4)
	start := reset.AddDate(0, 0, -7)
	q := view.QuotaTrend{Pool: "claude", Start: start, Reset: reset, MaxAge: 24 * time.Hour}
	// The chart is 68 cells wide and 30 of them have begun: each reading is at the start of a cell.
	for k, used := range []float64{0, .01, .02, .05, .08, .09, .1, .12, .15, .2, .24, .26, .28, .33, .36, .37, .4, .42} {
		c := (k*30 + 17) / 18
		q.Readings = append(q.Readings, view.Reading{At: start.Add(7 * 24 * time.Hour * time.Duration(c) / 68).Add(time.Second), Used: used})
	}
	bar := func(from, mins int, state string, n int) view.LaneBar {
		b := view.LaneBar{Item: fmt.Sprintf("PVTI_%d", n), Ref: fmt.Sprintf("acme/widgets#%d", n), State: state}
		b.Start, b.End = hour.Add(time.Duration(from)*time.Minute), hour.Add(time.Duration(from+mins)*time.Minute)
		return b
	}
	v.Trends = view.Trends{
		Since: draftNow.AddDate(0, 0, -30),
		Quota: []view.QuotaTrend{q},
		Lanes: []view.LaneTrack{
			{Slot: "1", Bars: []view.LaneBar{bar(30, 11, view.BarMerged, 36), bar(46, 12, view.BarWorking, 41)}},
			{Slot: "2", Bars: []view.LaneBar{bar(31, 18, view.BarMerged, 38), bar(42, 2, view.BarFailed, 38), bar(55, 3, view.BarWorking, 44)}},
			{Slot: "3", Bars: []view.LaneBar{bar(22, 9, view.BarMerged, 35), bar(35, 5, view.BarMerged, 37), bar(50, 4, view.BarWorking, 42), bar(54, 4, view.BarNeedsYou, 42)}},
			{Slot: "4", Bars: []view.LaneBar{bar(5, 28, view.BarMerged, 34), bar(38, 13, view.BarWorking, 39), bar(51, 7, view.BarNeedsYou, 39)}},
		},
	}
	for i := range 7 {
		green := []int{7, 8, 6, 8, 8, 8, 8}[i]
		d := view.DayNumbers{Day: draftNow.UTC().Truncate(24*time.Hour).AddDate(0, 0, i-6), Known: true,
			Merged: []int{4, 5, 9, 4, 11, 15, 9}[i], Green: green, Evaluated: 8,
			Measured: 1, CostUSD: []float64{2.2, 1.5, 4, 2.2, 4.6, 5.5, 4.1}[i],
			ClaimToMerge: time.Duration([]int{37, 30, 42, 22, 22, 14, 14}[i]) * time.Minute,
			Wakes:        []int{0, 1, 2, 1, 3, 0, 1}[i], Refused: []int{0, 0, 1, 0, 0, 7, 3}[i]}
		if i == 6 {
			d.Evaluated = 9
		}
		v.Trends.Days = append(v.Trends.Days, d)
	}
	for _, c := range []struct {
		n     int
		title string
		usd   float64
	}{{38, "Receipts by email", .42}, {41, "Cart total", .31}, {36, "Keep the cart", .266}, {35, "Show stock", .22}, {39, "Empty cart", .18},
		{42, "Rounding rule", .12}, {37, "Trim spaces", .09}, {44, "Search by colour", .06}} {
		v.Trends.Cost = append(v.Trends.Cost, view.ItemCost{Item: fmt.Sprintf("PVTI_%d", c.n), Ref: fmt.Sprintf("acme/widgets#%d", c.n),
			Title: c.title, CostUSD: c.usd, Last: draftNow})
	}
	for _, e := range []struct {
		h, m, n      int
		kind, detail string
	}{
		{21, 58, 41, view.EventVerifyStarted, ""}, {21, 57, 41, view.EventCommitted, ""}, {21, 55, 44, opbrief.Claimed, ""}, {21, 54, 42, view.EventAsked, draftAsk},
		{21, 51, 39, view.EventReady, ""}, {21, 49, 38, view.EventMerged, ""}, {21, 42, 38, view.EventWoken, "red"}, {21, 40, 37, view.EventMerged, ""},
	} {
		v.Events = append(v.Events, view.Event{Event: opbrief.Event{Time: draftAt(e.h, e.m, 0), Item: fmt.Sprintf("PVTI_%d", e.n), Kind: e.kind, Detail: e.detail}})
	}
}
