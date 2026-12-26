package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/opbrief"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// screenFits checks that the screen is h lines of w cells.
func screenFits(t *testing.T, what string, m Model, w, h int) {
	t.Helper()
	lines := strings.Split(screenOf(m), "\n")
	if len(lines) != h {
		t.Errorf("%s: %d lines, want %d", what, len(lines), h)
	}
	for i, l := range lines {
		if n := ansi.StringWidth(l); n != w {
			t.Errorf("%s: line %d is %d cells, want %d: %q", what, i+1, n, w, ansi.Strip(l))
			return
		}
	}
}

// wideTitles is the draft's board with long titles in wide characters and odd values.
func wideTitles() view.View {
	v := draftView()
	draftTrends(&v)
	for c := range v.Columns {
		for i := range v.Columns[c].Items {
			it := &v.Columns[c].Items[i]
			it.Title = []string{strings.Repeat("ราคารวมในตะกร้าสินค้า", 6), strings.Repeat("購物車的總金額", 9)}[i%2] + "\x1b[2J\nend"
			it.Priority, it.Size = "P1-very-long-priority-name", "XXL"
			it.WaitsOn = []string{"#41", "#42", "#43", "#44", "#45", "#46"}
		}
	}
	for i := range v.Trends.Cost {
		v.Trends.Cost[i].Title = strings.Repeat("購物車", 20)
	}
	v.Trends.Quota = append(v.Trends.Quota, v.Trends.Quota[0], view.QuotaTrend{Pool: "empty"})
	v.Trends.Quota[1].Pool = "a second pool"
	return v
}

// The risk: a line too long or too short, which wraps the whole screen.
func TestBoardTelemetryAndPacingFitEveryTerminal(t *testing.T) {
	t.Parallel()
	noColour := themeFrom(Palette{}, NerdGlyphs())
	filled, err := NamedTheme("tidefox-blue", PlainGlyphs())
	if err != nil {
		t.Fatal(err)
	}
	views := map[string]view.View{"empty": {Project: "acme-widgets", Built: draftNow}, "draft": draftView(), "wide": wideTitles()}
	halted := draftView()
	halted.Foreman.Halted = &foreman.Pause{}
	halted.Trends.Unread = true
	views["halted"] = halted
	o := draftOptions(t)
	for name, v := range views {
		for _, th := range []Theme{noColour, filled} {
			for _, w := range []int{200, 160, 159, 120, 80, 60, 20} {
				for _, h := range []int{60, 24, 5} {
					o.Theme = th
					m := draftModel(t, w, h, v, o)
					what := fmt.Sprintf("%s %s %dx%d", name, th.Glyphs.Name, w, h)
					for _, keys := range []string{"", "right right", "t", "/ c a r t", "enter esc", "G"} {
						b := press(m, append([]string{"b"}, strings.Fields(keys)...)...)
						screenFits(t, what+" board "+keys, b, w, h)
					}
					for _, keys := range []string{"", "1", "down down down", "G"} {
						b := press(m, append([]string{"T"}, strings.Fields(keys)...)...)
						screenFits(t, what+" telemetry "+keys, b, w, h)
					}
					m.exec = func([]string) (string, error) { return "", errors.New("no hyp here") }
					next, cmd := m.Update(keyMsg("p"))
					p := run(next.(Model), cmd)
					screenFits(t, what+" pace", p, w, h)
				}
			}
		}
	}
}

func boardOn(t *testing.T, w, h int, v view.View) Model {
	t.Helper()
	return press(draftModel(t, w, h, v, draftOptions(t)), "b")
}

func TestCardSaysItsStateByRule(t *testing.T) {
	m := boardOn(t, 160, 44, draftView())
	pr := func(p, n int, failing ...string) *foreman.SnapshotPR {
		return &foreman.SnapshotPR{PR: 7, Checks: foreman.SnapshotChecks{Counted: n, Passed: p, Failing: failing}}
	}
	full := &foreman.SnapshotContract{Acceptance: []string{"works"}, Paths: []string{"internal/cart"}, DoneWhen: "it works"}
	for _, c := range []struct {
		it   view.Item
		want string
	}{
		{view.Item{Status: "Inbox"}, "idea"},
		{view.Item{Status: "Inbox", Size: "S", Contract: full}, "ready to promote"},
		{view.Item{Status: "Inbox", Contract: &foreman.SnapshotContract{Paths: []string{"a"}, Acceptance: []string{"b"}}}, "missing done when, size"},
		{view.Item{Status: "Ready"}, "next free lane"},
		{view.Item{Status: "Ready", WaitsOn: []string{"#1", "#2"}}, "waits on #1, #2"},
		{view.Item{Status: "Needs you"}, "◆ Blocked"},
		{view.Item{Status: "Needs you", Waits: "ruling: a or b?"}, "◆ Blocked: a or b?"},
		{view.Item{Status: "Needs you", Waits: "gate: a human gate holds it"}, "◇ Review: ready to approve"},
		{view.Item{Status: "Needs you", Waits: "conflict: still there"}, "◆ Blocked: still there"},
		{view.Item{Status: "In review", PR: pr(3, 6)}, "☁ CI running"},
		{view.Item{Status: "In review", PR: pr(6, 6)}, "◇ Review: approve PR #7"},
		{view.Item{Status: "In review", PR: pr(5, 6, "lint")}, "☁ CI failed: lint"},
		{view.Item{Status: "In progress", Lane: "9"}, "no sign of work yet"},
		{view.Item{Status: "Done"}, "✓ done"},
	} {
		c.it.ID = "PVTI_x"
		if got := m.cardState(c.it).text.s; got != c.want {
			t.Errorf("%+v says %q, want %q", c.it, got, c.want)
		}
	}
	m.v.Foreman.Halted = &foreman.Pause{}
	if got := m.cardState(view.Item{Status: "Ready"}).text.s; got != "waits for the foreman" {
		t.Errorf("Ready under a halt says %q", got)
	}
}

func TestCardSaysWhatTheLaneIsDoing(t *testing.T) {
	m := boardOn(t, 160, 44, draftView())
	it := view.Item{ID: "PVTI_x", Status: "In progress", Lane: "1"}
	at := draftNow.Add(-31 * time.Second)
	call := func(tool, text string) LaneBlock {
		return LaneBlock{Kind: BlockTool, Tool: tool, Text: text, Status: ToolRunning, Started: at}
	}
	for _, c := range []struct {
		b    LaneBlock
		work string // what the View calls the call at the same time
		want string
	}{
		{call("Read", "a.go"), "", "● Reading"},
		{call("Edit", "a.go"), "", "● Editing"},
		{call("Bash", "go test ./internal/cart"), view.WorkTest, "● Testing"},
		{call("Bash", "git log"), view.WorkRead, "● Reading"},
		{call("Bash", "sleep 5"), "", "● Running a command"},
		{call("Bash", "cd x && "+draftVerify+" 2>&1 | tail"), "", "⌂ Local verify"},
		{call("Bash", draftVerify+" -run TestCart"), "", "● Running a command"},
		{LaneBlock{Kind: BlockText, Text: "I will"}, "", "● Working"},
	} {
		m.facts["PVTI_x"] = laneFacts{doing: c.b}
		it.Telemetry = nil
		if c.work != "" {
			it.Telemetry = &view.Telemetry{StreamFacts: view.StreamFacts{Calls: []time.Time{at}, Work: []string{c.work}}}
		}
		if got := m.cardState(it).text.s; got != c.want {
			t.Errorf("%s %q says %q, want %q", c.b.Tool, c.b.Text, got, c.want)
		}
	}

	// The bar is the time taken against the last verify's: with none, the time alone.
	m.facts["PVTI_x"] = laneFacts{doing: call("Bash", draftVerify)}
	if got := m.cardState(it).share; got != 0.5 {
		t.Errorf("31 of 62 seconds is a share of %v", got)
	}
	m.v.VerifyTook = 0
	if got := m.cardState(it); got.share >= 0 || got.text.s != "⌂ Local verify  31s" {
		t.Errorf("with no earlier verify: %+v", got)
	}

	// The Stop hook's verify runs after the turn, so only the events show it.
	m.facts["PVTI_x"] = laneFacts{doing: LaneBlock{Kind: BlockCard, Card: []string{"turn ended"}}}
	m.v.Events = []view.Event{{Event: opbrief.Event{Item: "PVTI_x", Kind: view.EventVerifyStarted, Time: at}}}
	if got := m.cardState(it).text.s; got != "⌂ Local verify  31s" {
		t.Errorf("the Stop hook's verify says %q", got)
	}
	m.v.Events = append([]view.Event{{Event: opbrief.Event{Item: "PVTI_x", Kind: view.EventVerifyPassed, Time: draftNow}}}, m.v.Events...)
	if got := m.cardState(it).text.s; strings.Contains(got, "verify") {
		t.Errorf("a verify that ended still runs: %q", got)
	}
}

func TestTheBoardTakesTheListsSelectionAlong(t *testing.T) {
	m := selectItem(t, draftModel(t, 160, 44, draftView(), draftOptions(t)), "PVTI_44")
	m = press(m, "b")
	if id := selectedID(t, m); id != "PVTI_44" {
		t.Fatalf("the board opened on %q", id)
	}
	m = press(m, "right", "right") // Done, which the list does not have
	done := selectedID(t, m)
	if m = press(m, "b"); selectedID(t, m) != "PVTI_44" {
		t.Errorf("back on the list: %q", selectedID(t, m))
	}
	if m = press(m, "b"); done == "" || selectedID(t, m) != done {
		t.Errorf("the board forgot its card: %q, want %q", selectedID(t, m), done)
	}
}

func TestInboxAndDoneOpenUnderTheCursor(t *testing.T) {
	m := boardOn(t, 160, 60, draftView())
	m.boardSelect("PVTI_41")
	if s := plain(m); strings.Contains(s, "Older work 34") || strings.Contains(s, "Later idea 1") || !strings.Contains(s, "5 more") {
		t.Fatalf("with the cursor in Working:\n%s", s)
	}
	if s := plain(press(m, "right", "right")); !strings.Contains(s, "Older work 34") {
		t.Errorf("Done did not open:\n%s", s)
	}
	if s := plain(press(m, "h", "h")); !strings.Contains(s, "Later idea 1") {
		t.Errorf("Inbox did not open:\n%s", s)
	}
	// The wheel reaches the rest with the cursor elsewhere.
	for range 9 {
		m = wheel(m, 150, tea.MouseWheelDown)
	}
	if s := plain(m); !strings.Contains(s, "Older work 30") {
		t.Errorf("the wheel does not reach the end of Done:\n%s", s)
	}
}

func TestFilterNarrowsTheCards(t *testing.T) {
	m := boardOn(t, 160, 44, draftView())
	total := len(m.v.Columns[0].Items) + 2 + 2 + 2 + 9
	m = press(m, "/", "C", "a", "r", "t")
	s := plain(m)
	if !strings.Contains(s, fmt.Sprintf("/ Cart▌   3 of %d cards", total)) || strings.Contains(s, "Search by colour") || !strings.Contains(s, "Cart total with coupons") {
		t.Fatalf("filtered by cart:\n%s", s)
	}
	// p, b and q are text here, not keys.
	if q := press(m, " ", "p", "1"); !strings.Contains(plain(q), "/ Cart p1") || q.palette.step != paletteClosed {
		t.Errorf("a letter was taken as a key:\n%s", plain(q))
	}
	if q := send(m, tea.PasteMsg{Content: " p1\nx"}); q.bd.filter != "Cart p1 x" {
		t.Errorf("pasted: %q", q.bd.filter)
	}
	m = press(m, "enter")
	if m.filtering() || !strings.Contains(plain(m), "/ Cart  ") {
		t.Fatalf("enter did not keep the filter:\n%s", plain(m))
	}
	if id := selectedID(t, m); id == "" {
		t.Error("no card is selected among those left")
	}
	if m = press(m, "esc"); m.bd.filter != "" || !m.board || !strings.Contains(plain(m), "Search by colour") {
		t.Errorf("esc did not clear the filter:\n%s", plain(m))
	}
	if m = press(m, "/", "4", "4", "enter"); selectedID(t, m) != "PVTI_44" {
		t.Errorf("a number finds %q", selectedID(t, m))
	}
	// What needs the operator is never hidden from n.
	if m = press(m, "n"); m.bd.filter != "" || !strings.HasPrefix(selectedID(t, m), "PVTI_") || selectedID(t, m) == "PVTI_44" {
		t.Errorf("n behind a filter: %q, filter %q", selectedID(t, m), m.bd.filter)
	}
	if m = press(boardOn(t, 160, 44, draftView()), "/", "z", "z", "z", "enter", "p"); m.palette.step != paletteClosed || !strings.Contains(plain(m), "select one first") {
		t.Errorf("an act on no card:\n%s", plain(m))
	}
}

// The risk: a board write without its diff and a yes, or one of another field or card.
func TestPromoteAndEditFromACard(t *testing.T) {
	for _, c := range []struct {
		keys []string
		want map[string]string
	}{
		{[]string{"p", "go"}, map[string]string{"op": "promote", "item": "PVTI_46", "said": "go"}},
		{[]string{"e", "ctrl+u", "p2 m"}, map[string]string{"op": "edit", "item": "PVTI_46", "priority": "P2", "size": "M"}},
		{[]string{"e", "ctrl+u", "l"}, map[string]string{"op": "edit", "item": "PVTI_46", "size": "L"}},
	} {
		var calls [][]string
		var got struct{ Changes []map[string]string }
		m := boardOn(t, 160, 44, draftView())
		m.boardSelect("PVTI_46")
		m.exec = func(args []string) (string, error) {
			calls = append(calls, args)
			b, err := os.ReadFile(args[len(args)-1])
			if err != nil {
				return "", err
			}
			return "the diff", json.Unmarshal(b, &got)
		}
		for _, k := range c.keys {
			if k == "ctrl+u" {
				if m.palette.text != "P1 S" {
					t.Errorf("edit begins with %q", m.palette.text)
				}
				m = send(m, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
				continue
			}
			m = press(m, k)
		}
		m = deliver(m, enterKey())
		if len(calls) != 1 || slices.Contains(calls[0], "--yes") || !strings.Contains(plain(m), "the diff") {
			t.Fatalf("%v: before the yes: %q\n%s", c.keys, calls, plain(m))
		}
		if len(got.Changes) != 1 || fmt.Sprint(got.Changes[0]) != fmt.Sprint(c.want) {
			t.Errorf("%v wrote %v, want %v", c.keys, got.Changes, c.want)
		}
		m = deliver(m, keyMsg("y"))
		// The diff is read once more before the write (acts_yes_test.go).
		if len(calls) != 3 || slices.Contains(calls[1], "--yes") || !slices.Contains(calls[2], "--yes") {
			t.Errorf("%v: after the yes: %q", c.keys, calls)
		}
	}
}
