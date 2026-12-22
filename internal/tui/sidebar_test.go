package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/usage"
	"github.com/tidefox/gh-hyperion/internal/view"
)

const sidebarPRURL = "https://github.com/acme/widgets/pull/21"

// sidebarView is testView with an open pull request, and a journal entry on the lane, on
// item PVTI_w1.
func sidebarView() view.View {
	v := testView()
	pr := &foreman.SnapshotPR{
		Item: "PVTI_w1", PR: 21, URL: sidebarPRURL, Repo: "acme/widgets", State: "open",
		Verdict: "wait", Reason: "checks pending", Seen: testNow.Add(-90 * time.Second),
		Checks: foreman.SnapshotChecks{
			Counted: 4, Passed: 1,
			Failing: []string{"lint"}, Pending: []string{"test"},
			NotStarted: []string{"attribution"}, Advisory: []string{"cover"},
		},
	}
	for gi := range v.Groups {
		for ii := range v.Groups[gi].Items {
			if v.Groups[gi].Items[ii].ID == "PVTI_w1" {
				v.Groups[gi].Items[ii].PR = pr
				v.Groups[gi].Items[ii].Tier = "T1"
			}
		}
	}
	v.Lanes[0].Last = &view.Entry{Time: testNow.Add(-5 * time.Minute), Kind: "push"}
	return v
}

// selectItem moves the cursor down to the item with this ID.
func selectItem(t *testing.T, m Model, id string) Model {
	t.Helper()
	for i := 0; i < 20 && selectedID(t, m) != id; i++ {
		m = press(m, "down")
	}
	if selectedID(t, m) != id {
		t.Fatalf("could not select %s:\n%s", id, plain(m))
	}
	return m
}

// says matches a fact of the side panel: its name and, at the other end of the line, its value.
func says(screen, name, value string) bool {
	return regexp.MustCompile(regexp.QuoteMeta(name) + ` +` + regexp.QuoteMeta(value)).MatchString(screen)
}

func TestSidebarShowsTheSelectedItemsFacts(t *testing.T) {
	m := selectItem(t, start(t, 160, 40, sidebarView()), "PVTI_w1")
	got := plain(m)
	for name, value := range map[string]string{
		"This lane": "lane 2", "Tier": "T1", "Issue": "acme/widgets#13", "Pull request": "#21",
		"Verdict": "wait", "Reason": "checks pending", "Checks": "1 of 4 passed",
		"Failing": "lint", "Pending": "test", "Not started": "attribution", "Advisory": "cover",
		"Seen": "1m ago", "Last entry": "push 5m ago",
	} {
		if !says(got, name, value) {
			t.Errorf("sidebar lacks %s %q:\n%s", name, value, got)
		}
	}
	if !strings.Contains(got, "feat: widget sizes") {
		t.Errorf("the item's title is nowhere:\n%s", got)
	}
}

func TestSidebarLinksAreOSC8Hyperlinks(t *testing.T) {
	m := selectItem(t, start(t, 160, 30, sidebarView()), "PVTI_w1")
	raw := m.View().Content
	for _, link := range [][2]string{
		{sidebarPRURL, "#21"},
		{"https://github.com/acme/widgets/issues/13", "acme/widgets#13"},
	} {
		// The link's text is styled inside it.
		want := regexp.MustCompile(regexp.QuoteMeta(ansi.SetHyperlink(link[0])) + `(\x1b\[[0-9;]*m)*` +
			regexp.QuoteMeta(link[1]) + `(\x1b\[[0-9;]*m)*` + regexp.QuoteMeta(ansi.ResetHyperlink()))
		if !want.MatchString(raw) {
			t.Errorf("no hyperlink %q to %q in the screen", link[1], link[0])
		}
	}
}

func TestSidebarLinksCloseEvenWhenCut(t *testing.T) {
	v := sidebarView()
	// A very long repository name cuts the issue link in the sidebar's width.
	v.Groups[1].Items[0].Ref = "acme/" + strings.Repeat("w", 60) + "#13"
	m := selectItem(t, start(t, 160, 30, v), "PVTI_w1")
	raw := m.View().Content
	if open, shut := strings.Count(raw, "\x1b]8;;http"), strings.Count(raw, ansi.ResetHyperlink()); open == 0 || open != shut {
		t.Errorf("%d hyperlinks opened, %d closed", open, shut)
	}
	for i, line := range strings.Split(raw, "\n") {
		if w := ansi.StringWidth(line); w != 160 {
			t.Errorf("line %d is %d cells wide, want 160", i, w)
		}
	}
}

func TestIssueURL(t *testing.T) {
	for _, c := range []struct {
		name string
		it   view.Item
		want string
	}{
		{"an issue", view.Item{Ref: "acme/widgets#13", Kind: "issue"}, "https://github.com/acme/widgets/issues/13"},
		{"no kind", view.Item{Ref: "acme/widgets#13"}, "https://github.com/acme/widgets/issues/13"},
		{"the host of its pull request", view.Item{Ref: "acme/widgets#13", PR: &foreman.SnapshotPR{URL: "https://git.example.test/acme/widgets/pull/2"}}, "https://git.example.test/acme/widgets/issues/13"},
		{"a pull request URL with no host", view.Item{Ref: "acme/widgets#13", PR: &foreman.SnapshotPR{URL: "pull/2"}}, "https://github.com/acme/widgets/issues/13"},
		{"a draft", view.Item{Ref: "acme/widgets#13", Kind: "draft"}, ""},
		{"no reference", view.Item{ID: "PVTI_x"}, ""},
		{"no repository", view.Item{Ref: "#13"}, ""},
		{"a number that is not one", view.Item{Ref: "acme/widgets#x"}, ""},
		{"a reference of three parts", view.Item{Ref: "a/b/c#1"}, ""},
	} {
		if got := issueURL(c.it); got != c.want {
			t.Errorf("%s: issueURL = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSidebarToggleOnAWideTerminal(t *testing.T) {
	m := selectItem(t, start(t, 160, 30, sidebarView()), "PVTI_w1")
	if !m.SidebarVisible() || !strings.Contains(plain(m), "Pull request") {
		t.Fatalf("a wide terminal opens with no sidebar:\n%s", plain(m))
	}
	m = press(m, "s")
	if m.SidebarVisible() || strings.Contains(plain(m), "Pull request") {
		t.Errorf("s did not hide the sidebar:\n%s", plain(m))
	}
	// The list keeps its 40 and the margins six; the conversation takes the telemetry's room.
	if got, want := m.mainWidth(), 160-listCols-6; got != want {
		t.Errorf("hidden sidebar: main view is %d cells wide, want %d", got, want)
	}
	for i, line := range strings.Split(m.View().Content, "\n") {
		if w := ansi.StringWidth(line); w != 160 {
			t.Errorf("line %d is %d cells wide, want 160", i, w)
		}
	}
	if !strings.Contains(plain(m), "feat: widget sizes") {
		t.Errorf("the list is gone with the sidebar:\n%s", plain(m))
	}
	m = press(m, "s")
	if !m.SidebarVisible() || !strings.Contains(plain(m), "Pull request") {
		t.Errorf("a second s did not show the sidebar:\n%s", plain(m))
	}
	if m.mainWidth() >= 160 {
		t.Errorf("shown sidebar: main view is %d cells wide", m.mainWidth())
	}
}

func TestSidebarToggleOnTheBoard(t *testing.T) {
	m := press(start(t, 160, 30, boardView()), "b")
	if m.SidebarVisible() || m.mainWidth() != 160 {
		t.Fatalf("the board does not open with the whole width: sidebar %v, main width %d", m.SidebarVisible(), m.mainWidth())
	}
	m = press(m, "s")
	if !m.SidebarVisible() || m.mainWidth() >= 160 {
		t.Errorf("s did not show the sidebar beside the board: visible %v, main width %d", m.SidebarVisible(), m.mainWidth())
	}
	if hidden := press(m, "s"); hidden.SidebarVisible() || hidden.mainWidth() != 160 {
		t.Errorf("a second s did not hide it: main width %d", hidden.mainWidth())
	}
	for i, line := range strings.Split(m.View().Content, "\n") {
		if w := ansi.StringWidth(line); w != 160 {
			t.Errorf("line %d is %d cells wide, want 160", i, w)
		}
	}
}

func TestSidebarToggleOnANarrowTerminal(t *testing.T) {
	m := selectItem(t, start(t, 70, 30, sidebarView()), "PVTI_w1")
	if m.SidebarVisible() || strings.Contains(plain(m), "Pull request") {
		t.Fatalf("a narrow terminal opens with the sidebar:\n%s", plain(m))
	}
	m = press(m, "s")
	if !m.SidebarVisible() || !strings.Contains(plain(m), "Pull request") {
		t.Errorf("s did not show the sidebar on a narrow terminal:\n%s", plain(m))
	}
	m = press(m, "s")
	if m.SidebarVisible() {
		t.Errorf("a second s left the sidebar on a narrow terminal:\n%s", plain(m))
	}
	// Widening the terminal after hiding on a wide one does not bring a narrow one's state along.
	m = send(m, tea.WindowSizeMsg{Width: 160, Height: 30})
	if !m.SidebarVisible() {
		t.Error("widening the terminal did not open the sidebar beside the list")
	}
}

func TestSidebarHintIsOnTheWideHintLine(t *testing.T) {
	wide := strings.Split(plain(start(t, 160, 30, sidebarView())), "\n")
	// The telemetry is on screen there, so its key is in ? only.
	if last := wide[len(wide)-1]; !strings.Contains(last, "ctrl+p all commands") {
		t.Errorf("wide hint line %q", last)
	}
	if help := plain(press(start(t, 160, 30, sidebarView()), "?")); !regexp.MustCompile(`t tab s +telemetry`).MatchString(help) {
		t.Errorf("? lacks the telemetry key:\n%s", help)
	}
}

// factsView is sidebarView with a contract, proof lines and usage on item PVTI_w1.
func factsView() view.View {
	v := sidebarView()
	for gi := range v.Groups {
		for ii := range v.Groups[gi].Items {
			if it := &v.Groups[gi].Items[ii]; it.ID == "PVTI_w1" {
				it.Contract = &foreman.SnapshotContract{
					Acceptance: []string{"one row per widget, with a header line that names every column zebra", "bad \x1b[2Jtext\x07\nhere"},
					Paths:      []string{"internal/export"},
					DoneWhen:   "tests pass",
				}
				for _, text := range it.Contract.Acceptance {
					it.Checks = append(it.Checks, view.Check{Text: text, State: view.CheckOpen})
				}
				it.Checks = append(it.Checks, view.Check{Text: it.Contract.DoneWhen, State: view.CheckMet})
				it.Proof = []string{"hyperion: proof: tier S, verify pass at abc123, paths in scope"}
				it.Telemetry = &view.Telemetry{
					Claimed: testNow.Add(-20 * time.Minute), Turns: 1, Measured: 1, MeasuredAt: testNow.Add(-time.Minute),
					Tokens: &usage.Tokens{Input: 500, CacheWrite: 1000, CacheRead: 2_500_000, Output: 12_345}, CostUSD: 1.234,
				}
			}
		}
	}
	return v
}

func TestSidebarShowsContractProofAndUsage(t *testing.T) {
	m := selectItem(t, start(t, 160, 60, factsView()), "PVTI_w1")
	got := plain(m)
	for _, want := range []string{
		"one row per widget", "zebra", "bad text here",
		"Paths", "internal/export", "Done when", "1 of 3", "+ tests pass",
		"Proof", "tier S, verify pass",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("sidebar lacks %q:\n%s", want, got)
		}
	}
	for name, value := range map[string]string{"Tokens in": "1.5k", "Tokens out": "12.3k", "Tokens cached": "2.5M", "Cost": "$1.23"} {
		if !says(got, name, value) {
			t.Errorf("sidebar lacks %s %q:\n%s", name, value, got)
		}
	}
	if raw := m.View().Content; strings.Contains(raw, "\x1b[2J") || strings.Contains(raw, "\x07\n") {
		t.Error("an escape sequence from the item's body reached the screen")
	}
	for i, line := range strings.Split(m.View().Content, "\n") {
		if w := ansi.StringWidth(line); w != 160 {
			t.Errorf("line %d is %d cells wide, want 160", i, w)
		}
	}
}

func TestSidebarLeavesOutUnknownFacts(t *testing.T) {
	m := selectItem(t, start(t, 160, 60, sidebarView()), "PVTI_w1")
	got := plain(m)
	for _, not := range []string{"Done when", "Proof", "Paths", "Tokens", "Cost", "Files", "Activity"} {
		if strings.Contains(got, not) {
			t.Errorf("sidebar shows %q with nothing known:\n%s", not, got)
		}
	}
}

// telemetryOf is factsView with item PVTI_w1's telemetry replaced.
func telemetryOf(r *view.Telemetry) view.View {
	v := factsView()
	for gi := range v.Groups {
		for ii := range v.Groups[gi].Items {
			if it := &v.Groups[gi].Items[ii]; it.ID == "PVTI_w1" {
				it.Telemetry = r
			}
		}
	}
	return v
}

// fullTelemetry has every figure, each measured old before testNow.
func fullTelemetry(old time.Duration) *view.Telemetry {
	at, refused := testNow.Add(-old), 2
	return &view.Telemetry{
		Claimed: testNow.Add(-old - 42*time.Minute), Model: "claude-sonnet-5-5", Effort: "high", Wakes: 1, Refused: &refused,
		Tokens: &usage.Tokens{Input: 40, CacheWrite: 31_000, CacheRead: 1_200_000, Output: 18_400}, CostUSD: 0.84,
		Turns: 2, Measured: 2, MeasuredAt: at,
		StreamFacts: view.StreamFacts{
			Worked: 11 * time.Minute, Context: 62_000, Window: 200_000, ContextAt: at,
			Calls: []time.Time{at.Add(-30 * time.Minute), at.Add(-29 * time.Minute), at.Add(-12 * time.Minute), at},
			Files: []view.FileEdit{
				{Path: "internal/widgets/size.go", Added: 84, Removed: 12},
				{Path: "internal/widgets/a/very/deeply/nested/package/size_test.go", Added: 40},
			},
		},
	}
}

func TestTelemetryShowsEveryFigure(t *testing.T) {
	got := plain(selectItem(t, start(t, 160, 60, telemetryOf(fullTelemetry(time.Minute))), "PVTI_w1"))
	for name, value := range map[string]string{
		"Time": "43m 00s", "In turns": "11m 00s", "Cost": "$0.84", "Tokens in": "31k", "Tokens out": "18.4k",
		"Tokens cached": "1.2M", "Context": "62k of 200k", "Activity": "last 31 min", "Model": "Sonnet 5.5",
		"Effort": "high", "Refused commands": "2", "Wakes": "1", "Files": "+124 -12",
	} {
		if !says(got, name, value) {
			t.Errorf("telemetry lacks %s %q:\n%s", name, value, got)
		}
	}
	for _, want := range []string{"Done when", "tests pass", "+84 -12", "size_test.go", "+40 -0", "#"} {
		if !strings.Contains(got, want) {
			t.Errorf("telemetry lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "m old") || strings.Contains(got, "h old") {
		t.Errorf("a fresh figure shows an age:\n%s", got)
	}
}

func TestTelemetryShowsTheAgeOfAnOldFigure(t *testing.T) {
	got := plain(selectItem(t, start(t, 160, 60, telemetryOf(fullTelemetry(3*time.Hour))), "PVTI_w1"))
	for name, value := range map[string]string{"Cost": "3h old", "Tokens out": "3h old", "Context": "3h old", "Activity": "3h old"} {
		if !says(got, name, value) {
			t.Errorf("%s shows no age:\n%s", name, got)
		}
	}
	// Cost, tokens, context and activity: four ages.
	if n := strings.Count(got, "3h old"); n != 4 {
		t.Errorf("%d ages, want 4:\n%s", n, got)
	}
}

// A pane lane measures no more than its claim: nothing else may appear, as a zero or otherwise.
func TestTelemetryLeavesOutWhatWasNotMeasured(t *testing.T) {
	r := &view.Telemetry{Claimed: testNow.Add(-time.Hour)}
	got := plain(selectItem(t, start(t, 160, 60, telemetryOf(r)), "PVTI_w1"))
	for name, value := range map[string]string{"Time": "1h 00m", "Wakes": "0"} {
		if !says(got, name, value) {
			t.Errorf("telemetry lacks %s %q:\n%s", name, value, got)
		}
	}
	for _, not := range []string{"In turns", "Cost", "Tokens", "Context", "Activity", "Effort", "Refused", "Files"} {
		if strings.Contains(got, not) {
			t.Errorf("telemetry shows %q with nothing measured:\n%s", not, got)
		}
	}
}

func TestTelemetryFollowsTheSelectionAndTShowsItWhenNarrow(t *testing.T) {
	m := selectItem(t, start(t, 80, 60, telemetryOf(fullTelemetry(time.Minute))), "PVTI_w1")
	if strings.Contains(plain(m), "$0.84") {
		t.Fatalf("a narrow terminal opens with the telemetry:\n%s", plain(m))
	}
	if m = press(m, "t"); !says(plain(m), "Cost", "$0.84") {
		t.Fatalf("t did not show it:\n%s", plain(m))
	}
	if m = press(m, "t", "down", "t"); strings.Contains(plain(m), "$0.84") {
		t.Errorf("another item shows the first one's numbers:\n%s", plain(m))
	}
}

func TestGoldenTelemetry(t *testing.T) {
	for _, w := range []int{160, 80} {
		m := selectItem(t, start(t, w, 40, telemetryOf(fullTelemetry(time.Minute))), "PVTI_w1")
		// Outside a Rex block, so the hint line is the same wherever the test runs.
		m.conductor.getenv = func(string) string { return "" }
		if w < threeFrom {
			m = press(m, "t")
		}
		var got strings.Builder
		for _, l := range strings.Split(plain(m), "\n") {
			got.WriteString(strings.TrimRight(l, " ") + "\n")
		}
		path := filepath.Join("testdata", fmt.Sprintf("telemetry_%d.txt", w))
		if *update {
			if err := os.WriteFile(path, []byte(got.String()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got.String() != string(want) {
			t.Errorf("%d columns differs from %s (go test -run Golden -update rewrites it):\n%s", w, path, got.String())
		}
	}
}
