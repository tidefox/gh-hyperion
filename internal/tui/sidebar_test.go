package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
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

func TestSidebarShowsTheSelectedItemsFacts(t *testing.T) {
	m := selectItem(t, start(t, 160, 30, sidebarView()), "PVTI_w1")
	got := plain(m)
	for _, want := range []string{
		"acme/widgets#13", "feat: widget sizes", "tier T1", "lane 2",
		"issue acme/widgets#13", "pull request #21",
		"verdict wait", "reason checks pending", "checks 1 of 4 passed",
		"failing lint", "pending test", "not started attribution", "advisory cover",
		"state working", "harness claude", "last push 5m ago",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("sidebar lacks %q:\n%s", want, got)
		}
	}
}

func TestSidebarLinksAreOSC8Hyperlinks(t *testing.T) {
	m := selectItem(t, start(t, 160, 30, sidebarView()), "PVTI_w1")
	raw := m.View()
	for _, want := range []string{
		ansi.SetHyperlink(sidebarPRURL) + "#21" + ansi.ResetHyperlink(),
		ansi.SetHyperlink("https://github.com/acme/widgets/issues/13") + "acme/widgets#13" + ansi.ResetHyperlink(),
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("no hyperlink %q in the screen", want)
		}
	}
}

func TestSidebarLinksCloseEvenWhenCut(t *testing.T) {
	v := sidebarView()
	// A very long repository name cuts the issue link in the sidebar's width.
	v.Groups[1].Items[0].Ref = "acme/" + strings.Repeat("w", 60) + "#13"
	m := selectItem(t, start(t, 160, 30, v), "PVTI_w1")
	raw := m.View()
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
	if !m.SidebarVisible() || !strings.Contains(plain(m), "pull request #21") {
		t.Fatalf("a wide terminal opens with no sidebar:\n%s", plain(m))
	}
	m = press(m, "s")
	if m.SidebarVisible() || strings.Contains(plain(m), "pull request #21") {
		t.Errorf("s did not hide the sidebar:\n%s", plain(m))
	}
	// The list keeps its 40 and the rule one; the conversation takes the telemetry's room.
	if got, want := m.mainWidth(), 160-listCols-1; got != want {
		t.Errorf("hidden sidebar: main view is %d cells wide, want %d", got, want)
	}
	for i, line := range strings.Split(m.View(), "\n") {
		if w := ansi.StringWidth(line); w != 160 {
			t.Errorf("line %d is %d cells wide, want 160", i, w)
		}
	}
	if !strings.Contains(plain(m), "feat: widget sizes") {
		t.Errorf("the list is gone with the sidebar:\n%s", plain(m))
	}
	m = press(m, "s")
	if !m.SidebarVisible() || !strings.Contains(plain(m), "pull request #21") {
		t.Errorf("a second s did not show the sidebar:\n%s", plain(m))
	}
	if m.mainWidth() >= 160 {
		t.Errorf("shown sidebar: main view is %d cells wide", m.mainWidth())
	}
}

func TestSidebarToggleOnTheBoard(t *testing.T) {
	m := press(start(t, 160, 30, boardView()), "b")
	narrowed := m.mainWidth()
	m = press(m, "s")
	if m.SidebarVisible() || m.mainWidth() != 160 || m.mainWidth() <= narrowed {
		t.Errorf("board with the sidebar hidden: visible %v, main width %d (was %d)", m.SidebarVisible(), m.mainWidth(), narrowed)
	}
	for i, line := range strings.Split(m.View(), "\n") {
		if w := ansi.StringWidth(line); w != 160 {
			t.Errorf("line %d is %d cells wide, want 160", i, w)
		}
	}
}

func TestSidebarToggleOnANarrowTerminal(t *testing.T) {
	m := selectItem(t, start(t, 70, 30, sidebarView()), "PVTI_w1")
	if m.SidebarVisible() || strings.Contains(plain(m), "pull request #21") {
		t.Fatalf("a narrow terminal opens with the sidebar:\n%s", plain(m))
	}
	m = press(m, "s")
	if !m.SidebarVisible() || !strings.Contains(plain(m), "pull request #21") {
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
	if last := wide[len(wide)-1]; !strings.Contains(last, "t telemetry") {
		t.Errorf("wide hint line %q lacks the telemetry key", last)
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
				it.Proof = []string{"hyperion: proof: tier S, verify pass at abc123, paths in scope"}
				it.Usage = &view.Usage{Input: 500, CacheWrite: 1000, CacheRead: 2_500_000, Output: 12_345, CostUSD: 1.234}
			}
		}
	}
	return v
}

func TestSidebarShowsContractProofAndUsage(t *testing.T) {
	m := selectItem(t, start(t, 160, 60, factsView()), "PVTI_w1")
	got := plain(m)
	for _, want := range []string{
		"contract", "acceptance", "one row per widget", "zebra", "bad text here",
		"paths", "internal/export", "done when", "tests pass",
		"proof", "tier S, verify pass",
		"tokens 1.5k in, 12k out, 2.5M cached", "cost $1.23",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("sidebar lacks %q:\n%s", want, got)
		}
	}
	if raw := m.View(); strings.Contains(raw, "\x1b[2J") || strings.Contains(raw, "\x07\n") {
		t.Error("an escape sequence from the item's body reached the screen")
	}
	for i, line := range strings.Split(m.View(), "\n") {
		if w := ansi.StringWidth(line); w != 160 {
			t.Errorf("line %d is %d cells wide, want 160", i, w)
		}
	}
}

func TestSidebarLeavesOutUnknownFacts(t *testing.T) {
	m := selectItem(t, start(t, 160, 60, sidebarView()), "PVTI_w1")
	got := plain(m)
	for _, not := range []string{"contract", "acceptance", "done when", "proof", "tokens", "cost $"} {
		if strings.Contains(got, not) {
			t.Errorf("sidebar shows %q with nothing known:\n%s", not, got)
		}
	}
}
