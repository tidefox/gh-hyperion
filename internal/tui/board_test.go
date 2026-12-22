package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// boardView is testView with the board's six columns, as view.Build makes them.
func boardView() view.View {
	v := testView()
	byStatus := map[string][]view.Item{}
	for _, g := range v.Groups {
		byStatus[g.Status] = append(byStatus[g.Status], g.Items...)
	}
	byStatus["Done"] = []view.Item{{ID: "PVTI_d1", Ref: "acme/widgets#9", Title: "fix: widget crash", Status: "Done", Tier: "T1", AgeSeconds: sec(172800)}}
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
	if strings.Contains(plain(m), "In progress  2") {
		t.Fatalf("the list showed a board column:\n%s", plain(m))
	}
	m = press(m, "b")
	for _, want := range []string{"Inbox  0", "Ready  1", "In progress  2", "In review  0", "Needs you  1", "Done  1"} {
		if !strings.Contains(plain(m), want) {
			t.Errorf("board lacks the column header %q:\n%s", want, plain(m))
		}
	}
	m = press(m, "b")
	if strings.Contains(plain(m), "In progress  2") || !strings.Contains(plain(m), "Working") {
		t.Errorf("b did not go back to the list:\n%s", plain(m))
	}
}

func TestCardShowsIDTitleLaneTierAndAge(t *testing.T) {
	m := press(start(t, 200, 24, boardView()), "b")
	s := plain(m)
	for _, want := range []string{"#12 fix: widget cache", "lane 1  T2  2h", "#9 fix: widget crash", "T1  2d"} {
		if !strings.Contains(s, want) {
			t.Errorf("board lacks %q:\n%s", want, s)
		}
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
		t.Errorf("In progress, second card: selected %q", id)
	}
	m = press(m, "down")
	if id := selectedID(t, m); id != "PVTI_w2" {
		t.Errorf("down past the last card moved to %q", id)
	}
	m = press(m, "up", "g")
	if id := selectedID(t, m); id != "PVTI_w1" {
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
	m := press(start(t, 200, 24, boardView()), "b", "right", "right", "down")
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
		for _, st := range []string{"Inbox", "Ready", "In progress", "In review", "Needs you", "Done"} {
			if strings.Contains(plain(m), st+"  ") {
				n++
			}
		}
		return n
	}
	if got := count(wide); got != 6 {
		t.Errorf("wide terminal shows %d columns, want 6:\n%s", got, plain(wide))
	}
	got := count(narrow)
	if got < 1 || got >= 6 {
		t.Errorf("narrow terminal shows %d columns, want fewer than 6 and at least 1:\n%s", got, plain(narrow))
	}
	for i, l := range strings.Split(plain(narrow), "\n") {
		if w := len([]rune(l)); w > 60 {
			t.Errorf("line %d is %d cells wide on a 60 wide terminal", i, w)
		}
	}
}

func TestBoardScrollsAcrossColumnsToKeepTheCursorOnScreen(t *testing.T) {
	m := press(start(t, 60, 24, boardView()), "b")
	m = press(m, "right", "right", "right", "right", "right")
	if m.bd.col != 5 || !strings.Contains(plain(m), "Done  1") || !strings.Contains(plain(m), "#9 fix: widget crash") {
		t.Errorf("the last column is not on screen:\n%s", plain(m))
	}
	if !strings.Contains(plain(m), "<") {
		t.Errorf("no sign of the columns scrolled off to the left:\n%s", plain(m))
	}
	m = press(m, "h", "h", "h", "h", "h")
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
	if !strings.Contains(s, "#12 fix: widget cache") {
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

func TestBoardKeepsTheCardUnderTheCursorAcrossReloads(t *testing.T) {
	m := press(start(t, 200, 24, boardView()), "b", "right", "right", "down")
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
