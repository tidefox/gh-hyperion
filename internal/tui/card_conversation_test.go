package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// statusView is testView with PVTI_w1 in the group of the status, holding the pull request.
func statusView(status string, pr *foreman.SnapshotPR) view.View {
	v := testView()
	w1 := v.Groups[1].Items[0]
	w1.Status, w1.PR = status, pr
	v.Groups[1].Items = v.Groups[1].Items[1:]
	for i := range v.Groups {
		if v.Groups[i].Name == status {
			v.Groups[i].Items = []view.Item{w1}
		}
	}
	return v
}

// cardAsked is the UI at w columns on a lane that stopped to ask, with the lane selected.
func cardAsked(t *testing.T, w, h int) (Model, *journal.Journal) {
	t.Helper()
	jr, _ := streamState(t, lanerec.RunnerHeadless)
	appendStream(t, jr, lines(recorded()[:11]...))
	ask(t, jr, question)
	m := New(Options{Theme: NewTheme(PlainGlyphs()), Lanes: LaneLogs(jr.Root, "acme-widgets"),
		Getenv: func(string) string { return "" }})
	m.now = jr.Now
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: w, Height: h})
	m = send(m, viewMsg{v: statusView(view.GroupNeedsYou, nil), changed: true})
	m = selectItem(t, m, streamItem)
	m.pane.loading = false // press dropped the read the selection asked for
	return run(m, m.pollStream()), jr
}

func ask(t *testing.T, jr *journal.Journal, q string) {
	t.Helper()
	if _, err := jr.Append("acme-widgets", streamItem, lanerec.KindNeedsYou, map[string]any{"failure_kind": "ruling", "reason": q}); err != nil {
		t.Fatal(err)
	}
}

func TestTheCardEndsTheConversationAndLettersNeedItsFocus(t *testing.T) {
	m, _ := cardAsked(t, 160, 30)
	has(t, plain(m), []string{"I'll add sizes", "! Question for you", "b) a TTL of one minute", "gives this card the focus"}, nil)
	if got := press(m, "b"); got.palette.step != paletteClosed {
		t.Fatalf("a letter answered without the focus:\n%s", plain(got))
	}
	m = deliver(m, enterKey())
	has(t, plain(m), []string{">! Question for you", "a letter shows the hyp command", "letter choose"}, []string{"gives this card"})
	if got := press(m, "b"); got.palette.step != paletteConfirm {
		t.Errorf("b with the focus:\n%s", plain(got))
	}
	if got := press(m, "esc", "b"); got.palette.step != paletteClosed {
		t.Errorf("a letter answered after esc:\n%s", plain(got))
	}
}

func TestAClickElsewhereTakesTheFocusFromTheCard(t *testing.T) {
	m, _ := cardAsked(t, 160, 30)
	m = deliver(m, enterKey())
	m = send(m, tea.MouseMsg{X: 50, Y: 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if got := press(m, "b"); got.palette.step != paletteClosed {
		t.Errorf("a letter answered:\n%s", plain(got))
	}
}

func TestANewQuestionDoesNotKeepTheFocus(t *testing.T) {
	m, jr := cardAsked(t, 160, 30)
	m = deliver(m, enterKey())
	ask(t, jr, "Drop the old widgets? a) yes b) no")
	m = send(m, viewMsg{v: statusView(view.GroupNeedsYou, nil)})
	has(t, plain(m), []string{"Drop the old widgets?"}, nil)
	if got := press(m, "a"); got.palette.step != paletteClosed {
		t.Errorf("a letter answered a question that arrived under it:\n%s", plain(got))
	}
}

func approvalPR() *foreman.SnapshotPR {
	return &foreman.SnapshotPR{PR: 41, URL: "https://github.com/acme/widgets/pull/41",
		Checks: foreman.SnapshotChecks{Counted: 4, Passed: 2, Failing: []string{"lint"}, Pending: []string{"build"}}}
}

func TestAnItemWaitingForApprovalShowsChecksAndTheLinkAndNoAct(t *testing.T) {
	for _, status := range []string{view.GroupInReview, view.GroupNeedsYou} {
		jr, _ := streamState(t, lanerec.RunnerHeadless)
		appendStream(t, jr, lines(recorded()[:2]...))
		if status == view.GroupNeedsYou {
			if _, err := jr.Append("acme-widgets", streamItem, lanerec.KindNeedsYou, map[string]any{"failure_kind": foreman.KindGate, "reason": "a person decides"}); err != nil {
				t.Fatal(err)
			}
		}
		m := New(Options{Theme: NewTheme(PlainGlyphs()), Lanes: LaneLogs(jr.Root, "acme-widgets"),
			Getenv: func(string) string { return "" }})
		t.Cleanup(m.Close)
		m = send(m, tea.WindowSizeMsg{Width: 100, Height: 30})
		m = send(m, viewMsg{v: statusView(status, approvalPR()), changed: true})
		m = deliver(selectItem(t, m, streamItem), enterKey())
		screen := plain(m)
		has(t, screen, []string{"checks: 2 of 4 passed", "FAIL lint failed", "running build", "https://github.com/acme/widgets/pull/41"},
			[]string{"o) ", "a) "})
		for _, b := range m.bindings() {
			for _, not := range []string{"approve", "merge"} {
				if strings.Contains(b.what, not) {
					t.Errorf("%s: a key that would %s", status, not)
				}
			}
		}
		if status == view.GroupInReview {
			has(t, screen, []string{"In review: approval is on GitHub"}, []string{"x) "})
			if got := press(m, "x"); got.palette.step != paletteClosed {
				t.Errorf("x acted:\n%s", plain(got))
			}
		} else {
			has(t, screen, []string{"Waits for your approval"}, nil)
		}
	}
}

// The screens the pull request shows.
func TestGoldenCard(t *testing.T) {
	for _, w := range []int{160, 80} {
		m, _ := cardAsked(t, w, 24)
		var got strings.Builder
		for _, l := range strings.Split(plain(deliver(m, enterKey())), "\n") {
			got.WriteString(strings.TrimRight(l, " ") + "\n")
		}
		path := filepath.Join("testdata", fmt.Sprintf("card_%d.txt", w))
		if *update {
			if err := os.WriteFile(path, []byte(got.String()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Error(err) // and the screen is printed below
		}
		if got.String() != string(want) {
			t.Errorf("%d columns differ from %s:\n%s", w, path, got.String())
		}
	}
}
