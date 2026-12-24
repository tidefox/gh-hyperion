package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// summaryWorktree is a worktree whose lane wrote s as its summary.
func summaryWorktree(t *testing.T, s string) string {
	t.Helper()
	wt := t.TempDir()
	if err := os.Mkdir(filepath.Join(wt, lanerec.Dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, lanerec.Dir, lanerec.FilePRSummary), []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return wt
}

// panelOn is the map on id, whose lane's worktree is wt, with its summary read.
func panelOn(t *testing.T, w, h int, id, wt string) Model {
	t.Helper()
	v := draftView()
	for i := range v.Lanes {
		if v.Lanes[i].Item == id {
			v.Lanes[i].Worktree = wt
		}
	}
	m := mapOn(t, w, h, v)
	m.chart.sel, m.summary = id, summaryState{}
	if m.w < threeFrom {
		m.detail = true
	}
	if cmd := m.pollSummary(); cmd != nil {
		m = send(m, cmd())
	}
	return m
}

// panel is the panel's text, a line each.
func panel(m Model) string {
	w := teleCols - 4
	if m.w < threeFrom {
		w = m.w - 4
	}
	var b strings.Builder
	for _, l := range m.sidebar(w) {
		b.WriteString(strings.TrimRight(ansi.Strip(l), " ") + "\n")
	}
	return b.String()
}

func TestThePanelStartsWithTheWholeQuestion(t *testing.T) {
	for _, w := range []int{160, 80} {
		m := panelOn(t, w, 44, "PVTI_42", t.TempDir())
		got := panel(m)
		words := strings.Join(strings.Fields(got), " ")
		for _, want := range []string{"Which rounding rule should tax use?", "They differ by a cent on some orders.",
			"a) Round each line Matches the printed receipt. Recommended.", "b) Round the total once Fewer steps, but a receipt can be a cent off."} {
			if !strings.Contains(words, want) {
				t.Errorf("%d columns lack %q:\n%s", w, want, got)
			}
		}
		if q, numbers := strings.Index(got, "Which rounding"), strings.Index(got, "This lane"); q < 0 || q > numbers {
			t.Errorf("%d columns: the question is not above the numbers:\n%s", w, got)
		}
		for _, l := range []string{"\na) Round each line", "\nb) Round the total once"} {
			if !strings.Contains(got, l) {
				t.Errorf("%d columns: %q has no line of its own:\n%s", w, l, got)
			}
		}
	}
}

func TestThePanelShowsTheSummaryUnderTheQuestion(t *testing.T) {
	var s strings.Builder
	for i := range 30 {
		fmt.Fprintf(&s, "- point %d\n", i)
	}
	got := panel(panelOn(t, 160, 44, "PVTI_42", summaryWorktree(t, s.String())))
	_, after, ok := strings.Cut(got, "Summary\n")
	if !ok || strings.Index(got, "Round the total") > strings.Index(got, "Summary\n") {
		t.Fatalf("no summary under the question:\n%s", got)
	}
	lines := strings.Split(after, "\n")
	if len(lines) < summaryRows || !strings.Contains(lines[summaryRows-1], "19 more lines") || strings.Trim(lines[summaryRows], "─") != "" {
		t.Errorf("not %d lines ending in the count:\n%s", summaryRows, got)
	}
}

func TestThePanelWithNothingToSayIsAsBefore(t *testing.T) {
	m := panelOn(t, 160, 44, "PVTI_41", t.TempDir())
	got, rule := panel(m), "\n"+strings.Repeat("─", 34)+"\n"
	if strings.Contains(got, "Summary") || !strings.HasPrefix(strings.TrimLeft(got, "\n"), "Cart total with coupons\nacme/widgets#41"+rule+"Latest steps\n") || !strings.Contains(got, rule+"This lane") {
		t.Errorf("the panel changed:\n%s", got)
	}
}

func TestOnlyTheMapsPanelHasTheQuestionAndSummary(t *testing.T) {
	m := panelOn(t, 160, 44, "PVTI_42", summaryWorktree(t, "what was done\n"))
	has(t, panel(m), []string{"Which rounding", "what was done"}, nil)
	m = do(m, "M") // the lane list's panel
	has(t, panel(m), []string{"This lane"}, []string{"Which rounding", "what was done"})
}

func TestWhatThePanelShowsIsSafeToDraw(t *testing.T) {
	hostile := "seen\x1b[2J\u202egnp.exe <b>bold</b> <!-- in a comment --> `List<b>` List<T>\n\n" +
		"<!--\nhidden words\n-->\n\n<div onclick=\"x\">\ninside\n</div>\n"
	got := panel(panelOn(t, 160, 44, "PVTI_42", summaryWorktree(t, hostile)))
	has(t, got, []string{"seen", "bold", "in a comment", "hidden words", "inside", "List<b>", "List<T>"},
		[]string{"\x1b", "\u202e", "<b>bold", "</b>", "<!--", "-->", "<div", "</div>", "onclick"})

	m := panelOn(t, 160, 44, "PVTI_42", t.TempDir())
	it := m.viewItem("PVTI_42")
	it.Waits = "ruling: Use <img src=x>\u202e List<T> or <b>[]T</b>?"
	p := &factPanel{m: m, w: 34}
	p.ask(it)
	var b strings.Builder
	for _, l := range p.out {
		b.WriteString(ansi.Strip(l) + "\n")
	}
	has(t, b.String(), []string{"List<T>", "[]T"}, []string{"<img", "<b>", "\u202e"})
}

func TestASummaryIsReadOnlyFromARegularFile(t *testing.T) {
	outside := summaryWorktree(t, "another's words\n")
	file := filepath.Join(outside, lanerec.Dir, lanerec.FilePRSummary)
	for name, make := range map[string]func(dir, p string) error{
		"missing":  func(string, string) error { return nil },
		"symlink":  func(_, p string) error { return os.Symlink(file, p) },
		"fifo":     func(_, p string) error { return syscall.Mkfifo(p, 0o600) },
		"a folder": func(_, p string) error { return os.Mkdir(p, 0o755) },
		"a linked folder": func(dir, _ string) error {
			if err := os.Remove(dir); err != nil {
				return err
			}
			return os.Symlink(filepath.Join(outside, lanerec.Dir), dir)
		},
	} {
		wt := t.TempDir()
		dir := filepath.Join(wt, lanerec.Dir)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := make(dir, filepath.Join(dir, lanerec.FilePRSummary)); err != nil {
			t.Fatal(err)
		}
		if s, cut := readLaneSummary(wt); s != "" || cut {
			t.Errorf("%s: read %q", name, s)
		}
	}
}

func TestALongSummaryIsCut(t *testing.T) {
	wt := summaryWorktree(t, strings.Repeat("0123456789\n", 2000))
	s, cut := readLaneSummary(wt)
	if !cut || len(s) > summaryBytes || !strings.HasSuffix(s, "0123456789") {
		t.Errorf("read %d bytes, cut %v", len(s), cut)
	}
	// A cut file says so, however few lines what was read makes.
	wt = summaryWorktree(t, "start\n"+strings.Repeat("x", 2*summaryBytes))
	got := panel(panelOn(t, 160, 44, "PVTI_41", wt))
	has(t, got, []string{"start", "the file is cut here"}, nil)
}

func TestTheSummaryIsReadForTheSelectedItemAlone(t *testing.T) {
	m := panelOn(t, 160, 44, "PVTI_41", summaryWorktree(t, "of the coupons\n"))
	has(t, panel(m), []string{"of the coupons"}, nil)
	if cmd := m.pollSummary(); cmd != nil {
		t.Error("it was read again with nothing changed")
	}
	m.chart.sel = "PVTI_42"
	has(t, panel(m), nil, []string{"of the coupons"})
	m.chart.sel = "PVTI_41"
	m = send(m, tickMsg(draftNow))
	if !m.summary.reading {
		t.Error("the clock did not have it read again")
	}
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	m = next.(Model)
	m.summary = summaryState{}
	if cmd := m.pollSummary(); cmd != nil {
		t.Error("it was read with the panel off the screen")
	}
}
