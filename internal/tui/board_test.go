package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// boardView is testView with the board's six columns, as view.Build makes them.
func boardView() view.View {
	v := testView()
	byStatus := map[string][]view.Item{}
	for _, g := range v.Groups {
		byStatus[g.Status] = append(byStatus[g.Status], g.Items...)
	}
	byStatus["Done"] = []view.Item{{ID: "PVTI_d1", Ref: "acme/widgets#9", Title: "fix: widget crash", Status: "Done", Size: "S", AgeSeconds: sec(172800), DoneAt: testNow.Add(-time.Minute)}}
	for _, st := range []string{"Inbox", "Ready", "In progress", "In review", "Needs you", "Done"} {
		items := byStatus[st]
		if items == nil {
			items = []view.Item{}
		}
		v.Columns = append(v.Columns, view.Column{Status: st, Items: items})
	}
	return v
}

// manyCards is boardView with n cards in the Ready column.
func manyCards(n int) view.View {
	v := boardView()
	items := make([]view.Item, n)
	for i := range items {
		items[i] = view.Item{ID: fmt.Sprintf("PVTI_m%d", i), Ref: fmt.Sprintf("acme/widgets#%d", 100+i), Title: fmt.Sprintf("card %d", i), Status: "Ready"}
	}
	v.Columns[1].Items = items
	return v
}

func wheel(m Model, x int, b tea.MouseButton) Model {
	return send(m, tea.MouseMsg{X: x, Y: 5, Button: b, Action: tea.MouseActionPress})
}

func TestBKeySwitchesBetweenListAndBoard(t *testing.T) {
	m := start(t, 200, 24, boardView())
	if strings.Contains(plain(m), "Done today") {
		t.Fatalf("the list showed a board column:\n%s", plain(m))
	}
	m = press(m, "b")
	for _, want := range []string{"Inbox  0", "Ready  1", "Working  3", "In review  0", "Done today  1"} {
		if !strings.Contains(plain(m), want) {
			t.Errorf("board lacks the column header %q:\n%s", want, plain(m))
		}
	}
	m = press(m, "b")
	if strings.Contains(plain(m), "Done today") || !strings.Contains(plain(m), "Working") {
		t.Errorf("b did not go back to the list:\n%s", plain(m))
	}
}

func TestCardShowsWhatIsKnown(t *testing.T) {
	m := press(start(t, 200, 24, boardView()), "b")
	s := plain(m)
	for _, want := range []string{"#12 ", "2h", "fix: widget cache", "! needs you", "#9 S", "2d", "fix: widget crash"} {
		if !strings.Contains(s, want) {
			t.Errorf("board lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "$") {
		t.Errorf("a cost nothing reported is drawn:\n%s", s)
	}
}

func TestBoardKeysMoveAcrossColumnsAndCards(t *testing.T) {
	m := press(start(t, 200, 24, boardView()), "b")
	// The cursor starts on the first column (Inbox), which is empty.
	if id := selectedID(t, m); id != "" {
		t.Fatalf("selected %q in an empty column", id)
	}
	m = press(m, "right")
	if id := selectedID(t, m); id != "PVTI_r1" {
		t.Errorf("Ready: selected %q", id)
	}
	m = press(m, "l", "down", "j")
	if id := selectedID(t, m); id != "PVTI_w2" {
		t.Errorf("Working, third card: selected %q", id)
	}
	m = press(m, "down")
	if id := selectedID(t, m); id != "PVTI_w2" {
		t.Errorf("down past the last card moved to %q", id)
	}
	m = press(m, "up", "g")
	if id := selectedID(t, m); id != "PVTI_n1" {
		t.Errorf("home: selected %q", id)
	}
	m = press(m, "G")
	if id := selectedID(t, m); id != "PVTI_w2" {
		t.Errorf("end: selected %q", id)
	}
	m = press(m, "h", "h", "h", "h")
	if m.bd.col != 0 {
		t.Errorf("left past the first column: col %d", m.bd.col)
	}
}

func TestEnterOpensTheSelectedCardAndEscCloses(t *testing.T) {
	m := press(start(t, 60, 24, boardView()), "b", "l")
	if m.SidebarVisible() {
		t.Fatal("the sidebar is open before enter, on a narrow screen")
	}
	m = press(m, "enter")
	if !m.SidebarVisible() || !strings.Contains(plain(m), "acme/widgets#15") {
		t.Errorf("enter did not open the card:\n%s", plain(m))
	}
	m = press(m, "esc")
	if m.SidebarVisible() {
		t.Error("esc did not close the card")
	}
	// Enter on an empty column opens nothing.
	m = press(m, "h", "enter")
	if m.SidebarVisible() {
		t.Error("enter opened an empty column")
	}
}

func TestSidebarFollowsTheBoardSelection(t *testing.T) {
	m := press(start(t, 200, 24, boardView()), "b", "right", "right", "down", "down")
	if !strings.Contains(plain(m), "acme/widgets#14") {
		t.Errorf("sidebar does not show the selected card:\n%s", plain(m))
	}
}

func TestClickOnACardSelectsAndOpensIt(t *testing.T) {
	m := press(start(t, 60, 24, boardView()), "b", "right")
	m.View()
	for n := 0; n < 200 && m.zone.Get(cardID(1, 0, 1)) == nil; n++ {
		time.Sleep(time.Millisecond)
	}
	z := m.zone.Get(cardID(1, 0, 1)) // the card's second line is part of it too
	if z == nil {
		t.Fatalf("no zone for the Ready card:\n%s", plain(m))
	}
	m = press(m, "left") // the cursor elsewhere first
	m = send(m, tea.MouseMsg{X: z.StartX + 1, Y: z.StartY, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if id := selectedID(t, m); id != "PVTI_r1" || !m.detail {
		t.Errorf("click: selected %q, opened %v", id, m.detail)
	}
}

func TestNarrowTerminalsShowFewerColumns(t *testing.T) {
	wide := press(start(t, 200, 24, boardView()), "b")
	narrow := press(start(t, 60, 24, boardView()), "b")
	count := func(m Model) int {
		n := 0
		for _, st := range []string{"Inbox", "Ready", "Working", "In review", "Done today"} {
			if strings.Contains(plain(m), st+"  ") {
				n++
			}
		}
		return n
	}
	if got := count(wide); got != 5 {
		t.Errorf("wide terminal shows %d columns, want 5:\n%s", got, plain(wide))
	}
	got := count(narrow)
	if got < 1 || got >= 5 {
		t.Errorf("narrow terminal shows %d columns, want fewer than 5 and at least 1:\n%s", got, plain(narrow))
	}
	for i, l := range strings.Split(plain(narrow), "\n") {
		if w := len([]rune(l)); w > 60 {
			t.Errorf("line %d is %d cells wide on a 60 wide terminal", i, w)
		}
	}
}

func TestBoardScrollsAcrossColumnsToKeepTheCursorOnScreen(t *testing.T) {
	m := press(start(t, 60, 24, boardView()), "b")
	m = press(m, "right", "right", "right", "right")
	if m.bd.col != 4 || !strings.Contains(plain(m), "Done today  1") || !strings.Contains(plain(m), "fix: widget crash") {
		t.Errorf("the last column is not on screen:\n%s", plain(m))
	}
	if !strings.Contains(plain(m), "<") {
		t.Errorf("no sign of the columns scrolled off to the left:\n%s", plain(m))
	}
	m = press(m, "h", "h", "h", "h")
	if !strings.Contains(plain(m), "Inbox  0") || !strings.Contains(plain(m), ">") {
		t.Errorf("back on the first column:\n%s", plain(m))
	}
}

func TestWheelScrollsTheColumnUnderThePointer(t *testing.T) {
	m := press(start(t, 200, 12, manyCards(30)), "b")
	_, _, cw := m.boardLayout(m.mainWidth())
	x := (cw + 1) + 2 // inside the second column (Ready)
	if !strings.Contains(plain(m), "card 0") || strings.Contains(plain(m), "card 20") {
		t.Fatalf("unexpected start:\n%s", plain(m))
	}
	for i := 0; i < 20; i++ {
		m = wheel(m, x, tea.MouseButtonWheelDown)
	}
	s := plain(m)
	if strings.Contains(s, "card 0 ") || !strings.Contains(s, "card 20") {
		t.Errorf("the wheel did not scroll Ready:\n%s", s)
	}
	if !strings.Contains(s, "fix: widget cache") {
		t.Errorf("the wheel scrolled another column:\n%s", s)
	}
	for i := 0; i < 100; i++ {
		m = wheel(m, x, tea.MouseButtonWheelDown)
	}
	if !strings.Contains(plain(m), "card 29") {
		t.Errorf("the last card cannot be reached:\n%s", plain(m))
	}
	for i := 0; i < 100; i++ {
		m = wheel(m, x, tea.MouseButtonWheelUp)
	}
	if !strings.Contains(plain(m), "card 0") {
		t.Errorf("the first card cannot be reached:\n%s", plain(m))
	}
	// A wheel off the columns (over the sidebar) scrolls nothing and does not panic.
	wheel(m, 190, tea.MouseButtonWheelDown)
}

func TestKeysScrollALongColumn(t *testing.T) {
	m := press(start(t, 200, 12, manyCards(30)), "b", "right")
	m = press(m, "G")
	if id := selectedID(t, m); id != "PVTI_m29" || !strings.Contains(plain(m), "card 29") {
		t.Errorf("end: selected %q:\n%s", id, plain(m))
	}
	m = press(m, "g")
	if !strings.Contains(plain(m), "card 0") {
		t.Errorf("home did not scroll back:\n%s", plain(m))
	}
	m = press(m, "pgdown")
	if id := selectedID(t, m); id == "PVTI_m0" || id == "" {
		t.Errorf("pgdown did not move: %q", id)
	}
}

func TestLongColumnCountsWhatIsHidden(t *testing.T) {
	m := press(start(t, 160, 12, manyCards(30)), "b", "right")
	if s := plain(m); !strings.Contains(s, "27 more") || strings.Contains(s, "above") {
		t.Errorf("at the top:\n%s", s)
	}
	if s := plain(press(m, "G")); !strings.Contains(s, "27 above") || strings.Contains(s, "more") || !strings.Contains(s, "card 29") {
		t.Errorf("at the end:\n%s", s)
	}
}

func TestBoardKeepsTheCardUnderTheCursorAcrossReloads(t *testing.T) {
	m := press(start(t, 200, 24, boardView()), "b", "right", "right", "down", "down")
	v := boardView()
	v.Columns[2].Items = append([]view.Item{{ID: "PVTI_new", Ref: "acme/widgets#99", Title: "feat: new", Status: "In progress"}}, v.Columns[2].Items...)
	m = send(m, viewMsg{v: v, changed: true})
	if id := selectedID(t, m); id != "PVTI_w2" {
		t.Errorf("after the reload selected %q, want PVTI_w2", id)
	}
	// The card leaves: the cursor stays on its place, cut to what is there.
	v = boardView()
	v.Columns[2].Items = v.Columns[2].Items[:1]
	m = send(m, viewMsg{v: v, changed: true})
	if id := selectedID(t, m); id != "PVTI_w1" {
		t.Errorf("after the card left selected %q, want PVTI_w1", id)
	}
}

func TestBoardSurvivesAViewWithNoColumns(t *testing.T) {
	m := press(start(t, 100, 24, testView()), "b", "right", "down", "enter", "G", "pgdown")
	if s := plain(m); s == "" {
		t.Error("nothing drawn")
	}
	m = wheel(m, 3, tea.MouseButtonWheelDown)
	if _, ok := m.Selected(); ok {
		t.Error("a card is selected on a board with no columns")
	}
}

func TestBoardQuitsAndHintsItsKeys(t *testing.T) {
	m := press(start(t, 200, 24, boardView()), "b")
	if !strings.Contains(plain(m), "b lanes") || strings.Contains(plain(m), "enter open") {
		t.Errorf("an empty column has nothing to open:\n%s", plain(m))
	}
	if m = press(m, "right"); !strings.Contains(plain(m), "enter open") {
		t.Errorf("no board hints:\n%s", plain(m))
	}
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")}); cmd == nil {
		t.Error("q did not quit from the board")
	}
	if !strings.Contains(plain(press(m, "b")), "b board") {
		t.Error("the list has no hint for the board")
	}
}

// The risk: a card drawn in the wrong column, or old work counted as today's.
func TestNeedsYouSitsWhereItCameFromAndDoneIsTodayOnly(t *testing.T) {
	v := boardView()
	ask := func(id, from string, pr *foreman.SnapshotPR, lane string) view.Item {
		return view.Item{ID: id, Title: id, Status: "Needs you", From: from, PR: pr, Lane: lane}
	}
	v.Columns[4].Items = []view.Item{
		ask("from-ready", "Ready", nil, "1"), ask("with-pr", "", &foreman.SnapshotPR{}, "1"),
		ask("with-lane", "", nil, "1"), ask("bare", "", nil, ""),
	}
	v.Columns[5].Items = []view.Item{
		{ID: "today", Status: "Done", DoneAt: testNow.Add(-time.Hour)},
		{ID: "yesterday", Status: "Done", DoneAt: testNow.Add(-24 * time.Hour)},
		{ID: "no-record", Status: "Done"},
	}
	got := map[string][]string{}
	for _, c := range start(t, 160, 24, v).boardColumns() {
		for _, it := range c.items {
			got[c.title] = append(got[c.title], it.ID)
		}
	}
	for title, want := range map[string][]string{
		"Inbox": {"bare"}, "Ready": {"from-ready", "PVTI_r1"}, "Working": {"with-lane", "PVTI_w1", "PVTI_w2"},
		"In review": {"with-pr"}, "Done today": {"today"},
	} {
		if !slices.Equal(got[title], want) {
			t.Errorf("%s holds %v, want %v", title, got[title], want)
		}
	}
}

// The risk: a card moved without the diff on screen and a yes to it.
func TestPromoteShowsTheDiffAndAppliesOnlyOnYes(t *testing.T) {
	for _, answer := range []string{"y", "n", "refused"} {
		f := &fakeHyp{}
		var file, set string
		m := paletteOn(t, f, nil)
		m.exec = func(args []string) (string, error) {
			f.calls = append(f.calls, args)
			file = args[len(args)-1]
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			set = string(b)
			out := "promote PVTI_n1\n    status: Inbox -> Ready\n"
			if answer == "refused" {
				return out, fmt.Errorf("exit status 1")
			}
			return out, nil
		}
		m = press(m, "p", "r", "o", "m", "enter", "s", "h", "i", "p")
		m = deliver(m, enterKey())
		if len(f.calls) != 1 || slices.Contains(f.calls[0], "--yes") || !strings.Contains(set, `"op":"promote"`) || !strings.Contains(set, `"said":"ship"`) {
			t.Fatalf("before the yes: %q, set %s", f.calls, set)
		}
		switch answer {
		case "y":
			if s := plain(m); !strings.Contains(s, "    status: Inbox -> Ready") || !strings.Contains(s, "board apply --yes") {
				t.Fatalf("the diff and command are not shown:\n%s", s)
			}
			m = deliver(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
			if len(f.calls) != 2 || !slices.Equal(f.calls[1], []string{"board", "apply", "--yes", "-C", "/w", f.calls[0][4]}) {
				t.Errorf("after the yes: %q", f.calls)
			}
		case "n":
			m = press(m, "n")
		case "refused":
			if s := plain(m); !strings.Contains(s, "refused or failed") || strings.Contains(s, "y/n") {
				t.Errorf("a refused set is offered:\n%s", s)
			}
		}
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Errorf("%s: the change set was left behind", answer)
		}
	}
}

// widgetBoard is a made-up acme-widgets board with something in every column.
func widgetBoard() view.View {
	v := boardView()
	cost := func(c float64) *view.Telemetry { return &view.Telemetry{CostUSD: c} }
	item := func(n int, status, prio, size, title string, age int) view.Item {
		return view.Item{ID: fmt.Sprintf("PVTI_%d", n), Ref: fmt.Sprintf("acme/widgets#%d", n), Title: title, Status: status, Priority: prio, Size: size, AgeSeconds: sec(age)}
	}
	sizes := item(13, "In progress", "P1", "M", "feat: let a widget list be sorted by size and by colour at once", 5400)
	sizes.Lane, sizes.Telemetry = "2", cost(1.24)
	cache := item(12, "Needs you", "P0", "S", "fix: widget cache", 7200)
	cache.From, cache.Waits, cache.Lane, cache.Telemetry = "In progress", "ruling: keep the old cache key?", "1", cost(0.8)
	review := item(11, "In review", "P2", "S", "docs: widget guide", 93000)
	review.Lane, review.PR = "3", &foreman.SnapshotPR{PR: 21, Reason: "waits for approval", Checks: foreman.SnapshotChecks{Counted: 4, Passed: 4}}
	done := item(9, "Done", "P2", "XS", "fix: widget crash", 172800)
	done.DoneAt, done.Telemetry = testNow.Add(-time.Hour), cost(0.31)
	var inbox []view.Item
	for n := range 9 {
		inbox = append(inbox, item(30+n, "Inbox", "", "", fmt.Sprintf("idea: widget export %d", n+1), 3600*(n+1)))
	}
	for i, items := range [][]view.Item{inbox, {item(15, "Ready", "P1", "L", "feat: widget colours", 600)}, {sizes}, {review}, {cache}, {done}} {
		v.Columns[i].Items = items
	}
	v.Lanes = []view.Lane{{Slot: "2", Item: "PVTI_13", Heartbeat: &view.Beat{Time: testNow.Add(-40 * time.Second), Tool: "Bash"}}}
	return v
}

func TestCardWithoutAnIssueNumberSaysDraft(t *testing.T) {
	m := start(t, 160, 24, boardView())
	got := ansi.Strip(m.card(view.Item{ID: "PVTI_x", Title: "idea: widget export", Status: "Inbox"}, 30, false)[0])
	if strings.TrimSpace(got) != "draft" {
		t.Errorf("first line = %q", got)
	}
}

func TestGoldenBoard(t *testing.T) {
	t.Setenv("REX_BLOCK", "") // CI has none, and the conductor hints show only with one
	for _, w := range []int{160, 80} {
		var got strings.Builder
		for _, l := range strings.Split(plain(press(start(t, w, 24, widgetBoard()), "b", "right", "right")), "\n") {
			got.WriteString(strings.TrimRight(l, " ") + "\n")
		}
		path := filepath.Join("testdata", fmt.Sprintf("board_%d.txt", w))
		if *update {
			if err := os.WriteFile(path, []byte(got.String()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Error(err)
		}
		if got.String() != string(want) {
			t.Errorf("%d columns differ from %s:\n%s", w, path, got.String())
		}
	}
}
