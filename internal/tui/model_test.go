package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/view"
)

var testNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func sec(n int) *int { return &n }

// testView is a View with the five groups, as view.Build makes it.
func testView() view.View {
	return view.View{
		Project:  "acme-widgets",
		Built:    testNow,
		Snapshot: view.SnapshotInfo{Present: true, Taken: testNow.Add(-30 * time.Second), Age: 30 * time.Second},
		Groups: []view.Group{
			{Name: view.GroupNeedsYou, Status: "Needs you", Items: []view.Item{
				{ID: "PVTI_n1", Ref: "acme/widgets#12", Title: "fix: widget cache", Status: "Needs you", Lane: "1", Tier: "T2", AgeSeconds: sec(7200)},
			}},
			{Name: view.GroupWorking, Status: "In progress", Items: []view.Item{
				{ID: "PVTI_w1", Ref: "acme/widgets#13", Title: "feat: widget sizes", Status: "In progress", Lane: "2"},
				{ID: "PVTI_w2", Ref: "acme/widgets#14", Title: "feat: widget colours", Status: "In progress", Lane: "3"},
			}},
			{Name: view.GroupInReview, Status: "In review", Items: []view.Item{}},
			{Name: view.GroupReady, Status: "Ready", Items: []view.Item{
				{ID: "PVTI_r1", Ref: "acme/widgets#15", Title: "docs: widget guide", Status: "Ready"},
			}},
			{Name: view.GroupInbox, Status: "Inbox", Items: []view.Item{}},
		},
		Lanes: []view.Lane{{Slot: "2", Item: "PVTI_w1", Status: "In progress", State: view.LaneWorking, Harness: "claude", Model: "sonnet"}},
	}
}

type fakeSource struct {
	v       view.View
	err     error
	reloads int
}

func (f *fakeSource) Reload() (view.View, bool, error) {
	f.reloads++
	return f.v, f.reloads == 1, f.err
}

// start is a Model at w x h with v loaded, as the program would have it after its first
// WindowSizeMsg and View.
func start(t *testing.T, w, h int, v view.View) Model {
	t.Helper()
	m := New(Options{Theme: NewTheme(PlainGlyphs()), Now: func() time.Time { return testNow }})
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: w, Height: h})
	return send(m, viewMsg{v: v, changed: true})
}

func send(m Model, msg tea.Msg) Model {
	next, _ := m.Update(msg)
	return next.(Model)
}

func press(m Model, keys ...string) Model {
	for _, k := range keys {
		var msg tea.KeyMsg
		switch k {
		case "up":
			msg = tea.KeyMsg{Type: tea.KeyUp}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "tab":
			msg = tea.KeyMsg{Type: tea.KeyTab}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		m = send(m, msg)
	}
	return m
}

// plain is the drawn screen without its styling.
func plain(m Model) string { return ansi.Strip(m.View()) }

// click presses the left button on the middle of the zone of the row at index i. The zone
// manager records zones in the background after a View, so wait for it.
func click(t *testing.T, m Model, i int) Model {
	t.Helper()
	m.View()
	for n := 0; n < 200 && m.zone.Get(rowID(i)) == nil; n++ {
		time.Sleep(time.Millisecond)
	}
	z := m.zone.Get(rowID(i))
	if z == nil {
		t.Fatalf("row %d has no mouse zone on screen:\n%s", i, plain(m))
	}
	return send(m, tea.MouseMsg{X: z.StartX + 2, Y: z.StartY, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
}

func selectedID(t *testing.T, m Model) string {
	t.Helper()
	it, ok := m.Selected()
	if !ok {
		return ""
	}
	return it.ID
}

func TestQuitKeys(t *testing.T) {
	for _, k := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune("q")},
		{Type: tea.KeyCtrlC},
	} {
		m := start(t, 100, 24, testView())
		_, cmd := m.Update(k)
		if cmd == nil {
			t.Fatalf("%v: no command", k)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Errorf("%v did not quit", k)
		}
	}
	m := start(t, 100, 24, testView())
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyDown}); cmd != nil {
		t.Error("a move key returned a command")
	}
}

func TestListShowsTheViewsGroupsWithCounts(t *testing.T) {
	out := plain(start(t, 100, 24, testView()))
	for _, want := range []string{"Needs you  1", "Working  2", "In review  0", "Ready  1", "Inbox  0", "acme/widgets#13 feat: widget sizes", "snapshot 30s old", "q quit"} {
		if !strings.Contains(out, want) {
			t.Errorf("screen lacks %q:\n%s", want, out)
		}
	}
	at := func(s string) int { return strings.Index(out, s) }
	if !(at("Needs you") < at("Working") && at("Working") < at("In review") && at("In review") < at("Ready") && at("Ready") < at("Inbox")) {
		t.Errorf("groups are not in the view's order:\n%s", out)
	}
}

func TestArrowKeysMoveTheSelection(t *testing.T) {
	m := start(t, 100, 24, testView())
	if _, ok := m.Selected(); ok {
		t.Fatal("the cursor starts on an item, not on the first group")
	}
	m = press(m, "down")
	if got := selectedID(t, m); got != "PVTI_n1" {
		t.Fatalf("after down: %q", got)
	}
	m = press(m, "down") // the Working header
	if _, ok := m.Selected(); ok {
		t.Fatal("expected the Working header")
	}
	m = press(m, "j")
	if got := selectedID(t, m); got != "PVTI_w1" {
		t.Fatalf("after j: %q", got)
	}
	m = press(m, "up")
	if g, _ := m.SelectedGroup(); g.Name != view.GroupWorking {
		t.Fatalf("after up: %q", g.Name)
	}
	m = press(m, "G")
	if got := selectedID(t, m); got != "" {
		if g, _ := m.SelectedGroup(); g.Name != view.GroupInbox {
			t.Fatalf("G: %q", g.Name)
		}
	}
	m = press(m, "down", "down", "down")
	if g, _ := m.SelectedGroup(); g.Name != view.GroupInbox {
		t.Errorf("the cursor left the list: %q", g.Name)
	}
	m = press(m, "g")
	if g, _ := m.SelectedGroup(); g.Name != view.GroupNeedsYou {
		t.Errorf("g: %q", g.Name)
	}
}

func TestEnterCollapsesAndExpandsAGroup(t *testing.T) {
	m := start(t, 100, 24, testView())
	m = press(m, "down", "down") // the Working header
	m = press(m, "enter")
	if !m.Collapsed(view.GroupWorking) {
		t.Fatal("enter did not collapse Working")
	}
	out := plain(m)
	if strings.Contains(out, "widget sizes") || strings.Contains(out, "widget colours") {
		t.Errorf("a collapsed group still lists its items:\n%s", out)
	}
	if !strings.Contains(out, "Working  2") || !strings.Contains(out, "widget guide") {
		t.Errorf("collapsing hid more than the group's items:\n%s", out)
	}
	if g, _ := m.SelectedGroup(); g.Name != view.GroupWorking {
		t.Errorf("the cursor left the collapsed group: %q", g.Name)
	}
	m = press(m, "enter")
	if m.Collapsed(view.GroupWorking) || !strings.Contains(plain(m), "widget sizes") {
		t.Error("enter did not expand Working again")
	}
}

func TestEnterOnAnItemKeepsItSelected(t *testing.T) {
	m := press(start(t, 100, 24, testView()), "down", "enter")
	if got := selectedID(t, m); got != "PVTI_n1" || m.Collapsed(view.GroupNeedsYou) {
		t.Errorf("enter on an item: selected %q, collapsed %v", got, m.Collapsed(view.GroupNeedsYou))
	}
}

func TestLeftFoldsFromAnItemToItsHeader(t *testing.T) {
	m := press(start(t, 100, 24, testView()), "down", "down", "down", "left") // Working's first item
	if !m.Collapsed(view.GroupWorking) {
		t.Fatal("left did not fold the group")
	}
	if g, ok := m.SelectedGroup(); !ok || g.Name != view.GroupWorking {
		t.Errorf("cursor not on the header: %v", g.Name)
	}
	if _, ok := m.Selected(); ok {
		t.Error("an item is still selected")
	}
	m = press(m, "right")
	if m.Collapsed(view.GroupWorking) {
		t.Error("right did not unfold")
	}
}

func TestAnEmptyGroupDoesNotCollapse(t *testing.T) {
	m := start(t, 100, 24, testView())
	m = press(m, "down", "down", "down", "down", "down") // In review header
	if g, _ := m.SelectedGroup(); g.Name != view.GroupInReview {
		t.Fatalf("at %q", g.Name)
	}
	if m = press(m, "enter"); m.Collapsed(view.GroupInReview) {
		t.Error("an empty group collapsed")
	}
}

func TestClickSelectsAnItem(t *testing.T) {
	m := start(t, 100, 24, testView())
	// rows: 0 Needs you, 1 its item, 2 Working, 3 w1, 4 w2, ...
	m = click(t, m, 4)
	if got := selectedID(t, m); got != "PVTI_w2" {
		t.Fatalf("click selected %q", got)
	}
	if !strings.Contains(plain(m), "PVTI_w2") && !strings.Contains(plain(m), "acme/widgets#14") {
		t.Error("the sidebar does not show the clicked item")
	}
	m = click(t, m, 1)
	if got := selectedID(t, m); got != "PVTI_n1" {
		t.Errorf("second click selected %q", got)
	}
}

func TestClickOnAGroupHeaderCollapsesIt(t *testing.T) {
	m := start(t, 100, 24, testView())
	m = click(t, m, 2)
	if !m.Collapsed(view.GroupWorking) {
		t.Fatal("a click on the header did not collapse the group")
	}
	if strings.Contains(plain(m), "widget sizes") {
		t.Error("items of a collapsed group are drawn")
	}
	m = click(t, m, 2)
	if m.Collapsed(view.GroupWorking) {
		t.Error("a second click did not expand it")
	}
}

func TestClickOutsideTheRowsDoesNothing(t *testing.T) {
	m := start(t, 100, 24, testView())
	m.View()
	before := m.cursor
	m = send(m, tea.MouseMsg{X: 90, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m = send(m, tea.MouseMsg{X: 3, Y: 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	if m.cursor != before || len(m.collapsed) != 0 {
		t.Errorf("a click off the rows changed the state: cursor %d, collapsed %v", m.cursor, m.collapsed)
	}
}

func TestWheelMovesTheSelection(t *testing.T) {
	m := start(t, 100, 24, testView())
	m = send(m, tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if got := selectedID(t, m); got != "PVTI_n1" {
		t.Errorf("wheel down: %q", got)
	}
	m = send(m, tea.MouseMsg{Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress})
	if _, ok := m.Selected(); ok {
		t.Error("wheel up did not go back to the header")
	}
}

func TestSidebarFoldsOnANarrowTerminal(t *testing.T) {
	wide := start(t, 100, 24, testView())
	wide = press(wide, "down", "down", "down")
	if !wide.SidebarVisible() || !strings.Contains(plain(wide), "lane 2") {
		t.Fatalf("the wide layout has no sidebar:\n%s", plain(wide))
	}

	narrow := start(t, 60, 24, testView())
	narrow = press(narrow, "down", "down", "down")
	if narrow.SidebarVisible() || strings.Contains(plain(narrow), "lane 2") {
		t.Fatalf("the narrow layout did not fold the sidebar:\n%s", plain(narrow))
	}
	if !strings.Contains(plain(narrow), "feat: widget sizes") {
		t.Error("the narrow layout lost the list")
	}
	narrow = press(narrow, "tab")
	if !narrow.SidebarVisible() || !strings.Contains(plain(narrow), "lane 2") {
		t.Errorf("tab did not show the sidebar:\n%s", plain(narrow))
	}
	narrow = press(narrow, "esc")
	if narrow.SidebarVisible() {
		t.Error("esc did not fold it again")
	}

	// Resizing refolds a model that was wide.
	wide = send(wide, tea.WindowSizeMsg{Width: 70, Height: 24})
	if wide.SidebarVisible() {
		t.Error("a resize to 70 columns kept the sidebar")
	}
}

func TestEveryLineFitsTheTerminal(t *testing.T) {
	for _, w := range []int{20, 40, 79, 80, 120} {
		m := press(start(t, w, 12, testView()), "down", "down", "down")
		lines := strings.Split(plain(m), "\n")
		if len(lines) != 12 {
			t.Errorf("width %d: %d lines, want 12", w, len(lines))
		}
		for i, l := range lines {
			if got := ansi.StringWidth(l); got > w {
				t.Errorf("width %d: line %d is %d cells: %q", w, i, got, l)
			}
		}
	}
}

func TestKeyHintLineIsTheLastLine(t *testing.T) {
	for _, w := range []int{100, 60} {
		lines := strings.Split(plain(start(t, w, 24, testView())), "\n")
		last := lines[len(lines)-1]
		for _, want := range []string{"enter", "fold", "q", "quit"} {
			if !strings.Contains(last, want) {
				t.Errorf("width %d: hint line %q lacks %q", w, last, want)
			}
		}
		if (w < foldBelow) != strings.Contains(last, "tab") {
			t.Errorf("width %d: hint line %q mentions tab wrongly", w, last)
		}
	}
}

func TestTheCursorStaysOnScreenInALongList(t *testing.T) {
	v := testView()
	for i := 0; i < 30; i++ {
		v.Groups[1].Items = append(v.Groups[1].Items, view.Item{ID: "PVTI_x" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Ref: "acme/widgets#9", Title: "feat: more"})
	}
	m := start(t, 100, 10, v)
	m = press(m, "G")
	if !strings.Contains(plain(m), "Inbox") {
		t.Errorf("the last row is off screen:\n%s", plain(m))
	}
	m = press(m, "g")
	if !strings.Contains(plain(m), "Needs you") {
		t.Errorf("the first row is off screen:\n%s", plain(m))
	}
}

func TestANewViewKeepsTheSelection(t *testing.T) {
	m := press(start(t, 100, 24, testView()), "down", "down", "down", "down") // PVTI_w2
	v := testView()
	v.Groups[0].Items = nil // Needs you empties: the rows shift up
	m = send(m, viewMsg{v: v, changed: true})
	if got := selectedID(t, m); got != "PVTI_w2" {
		t.Errorf("selection is %q after a reload", got)
	}
	v = testView()
	v.Groups[1].Items = v.Groups[1].Items[:1] // the selected item is gone
	m = send(m, viewMsg{v: v, changed: true})
	if _, ok := m.Selected(); ok {
		if got := selectedID(t, m); got == "PVTI_w2" {
			t.Error("a vanished item is still selected")
		}
	}
}

func TestACollapsedGroupStaysCollapsedOnReload(t *testing.T) {
	m := press(start(t, 100, 24, testView()), "down", "down", "enter")
	m = send(m, viewMsg{v: testView(), changed: true})
	if !m.Collapsed(view.GroupWorking) || strings.Contains(plain(m), "widget sizes") {
		t.Error("a reload unfolded the group")
	}
}

func TestSnapshotAgeIsDrawnAndStaleIsNamed(t *testing.T) {
	v := testView()
	v.Snapshot = view.SnapshotInfo{Present: true, Taken: testNow.Add(-20 * time.Minute), Age: 20 * time.Minute, Stale: true}
	if out := plain(start(t, 100, 24, v)); !strings.Contains(out, "stale: snapshot 20m old") {
		t.Errorf("a stale snapshot is not drawn as stale:\n%s", out)
	}
	v.Snapshot = view.SnapshotInfo{Stale: true}
	v.Problems = []string{"no board snapshot yet: the foreman has not run for this project"}
	out := plain(start(t, 100, 24, v))
	if !strings.Contains(out, "no snapshot: the foreman has not run") || !strings.Contains(out, "no board snapshot yet") {
		t.Errorf("a missing snapshot is not said:\n%s", out)
	}
	v = testView()
	if strings.Contains(plain(start(t, 100, 24, v)), "stale") {
		t.Error("a fresh snapshot is drawn as stale")
	}
	v.Foreman.Halted = &foreman.Pause{Since: testNow, Reason: "test"}
	if out := plain(start(t, 100, 24, v)); !strings.Contains(out, "foreman halted") {
		t.Errorf("a halted foreman is not said:\n%s", out)
	}
}

func TestFirstLoadAndErrors(t *testing.T) {
	m := New(Options{})
	defer m.Close()
	if !strings.Contains(plain(m), "reading the state directory") {
		t.Errorf("before the first View:\n%s", plain(m))
	}
	m = send(m, viewMsg{err: os.ErrPermission})
	if !strings.Contains(plain(m), "cannot read the state directory") {
		t.Errorf("after a failed first load:\n%s", plain(m))
	}
	m = send(m, viewMsg{v: testView(), changed: true})
	m = send(m, viewMsg{err: os.ErrPermission})
	out := plain(m)
	if !strings.Contains(out, "reload:") || !strings.Contains(out, "widget sizes") {
		t.Errorf("a failed reload should keep the last View and say so:\n%s", out)
	}
}

func TestTickReloadsFromTheSource(t *testing.T) {
	src := &fakeSource{v: testView()}
	m := New(Options{Source: src, Theme: NewTheme(PlainGlyphs())})
	defer m.Close()
	cmd := m.Init()
	if cmd == nil {
		t.Fatal("Init returned no command")
	}
	next, cmd := m.Update(tickMsg(testNow))
	m = next.(Model)
	if cmd == nil || !m.loading {
		t.Fatalf("a tick did not start a reload (loading %v)", m.loading)
	}
	// A tick while a reload is out starts no second one.
	if _, again := m.Update(tickMsg(testNow)); again == nil {
		t.Error("a tick while loading dropped the clock")
	}
	if src.reloads != 0 {
		t.Fatalf("commands ran by themselves: %d reloads", src.reloads)
	}
	msg := m.reload()()
	m = send(m, msg)
	if m.loading || len(m.rows) == 0 {
		t.Errorf("reload not taken: loading %v, rows %d", m.loading, len(m.rows))
	}
}

func TestItemsFromBuildFixture(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join("..", "..", "testdata", "view", "state")
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(root, rel), 0o700)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(root, rel), b, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	l := view.NewLoader(view.Options{Root: root, Project: "acme-widgets", Now: testNow})
	m := New(Options{Source: l, Theme: NewTheme(PlainGlyphs()), Now: func() time.Time { return testNow }})
	defer m.Close()
	m = send(m, tea.WindowSizeMsg{Width: 110, Height: 30})
	m = send(m, m.reload()())
	v, _, _ := l.Reload()
	out := plain(m)
	for _, g := range v.Groups {
		if !strings.Contains(out, g.Name) {
			t.Errorf("the screen lacks the view's group %q:\n%s", g.Name, out)
		}
		for _, it := range g.Items {
			if !strings.Contains(out, it.Title) {
				t.Errorf("the screen lacks %q of group %s", it.Title, g.Name)
			}
		}
	}
}
