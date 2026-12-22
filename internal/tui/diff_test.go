package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// patchLine is an edit's answer as claude writes it, with its patch beside the message.
func patchLine(ago int, id string, result map[string]any) string {
	b, err := json.Marshal(map[string]any{
		"type": "user", "timestamp": stamp(ago), "tool_use_result": result,
		"message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": "updated"}}},
	})
	if err != nil {
		panic(err)
	}
	return string(b)
}

func hunk(oldStart, newStart int, lines ...string) map[string]any {
	return map[string]any{"oldStart": oldStart, "newStart": newStart, "lines": lines}
}

func editCall(ago int, id, path string) string {
	return callLine(ago, id, "Edit", map[string]any{"file_path": path, "old_string": "one\ntwo", "new_string": "uno"})
}

func TestAnEditIsItsFileItsCountsAndItsNumberedDiff(t *testing.T) {
	m := conversationOn(t, 80, 30, lineTurn,
		editCall(20, "e1", "/w/widgets/list.go"),
		patchLine(19, "e1", map[string]any{"filePath": "/w/widgets/list.go", "structuredPatch": []any{
			hunk(7, 7, " func List() {", "-\told()", "+\tsized()", "+\tsorted()", " }"),
			hunk(40, 41, "-gone"),
		}}),
		editCall(18, "w1", "/w/widgets/new.go"),
		patchLine(17, "w1", map[string]any{"type": "create", "filePath": "/w/widgets/new.go", "content": "package widgets\n\nvar Size int\n", "structuredPatch": []any{}}),
	)
	has(t, plain(m), []string{
		"ok edit widgets/list.go +2 -2", " 7   func List() {", " 8 -     old()", " 8 +     sized()", " 9 +     sorted()", "10   }", "40 - gone",
		"ok edit widgets/new.go +3", " 1 + package widgets", " 3 + var Size int",
	}, nil)
}

// The risk: a diff made up from what the call asked for, when the file may not say that.
func TestAnEditTheStreamDoesNotDescribeIsOnlyItsName(t *testing.T) {
	for name, stream := range map[string][]string{
		"no patch":  {editCall(9, "e1", "/w/widgets/list.go"), answerLine(8, "e1", "updated", false)},
		"running":   {editCall(9, "e1", "/w/widgets/list.go")},
		"failed":    {editCall(9, "e1", "/w/widgets/list.go"), answerLine(8, "e1", "no match", true)},
		"odd patch": {editCall(9, "e1", "/w/widgets/list.go"), patchLine(8, "e1", map[string]any{"structuredPatch": "?"})},
	} {
		screen := plain(conversationOn(t, 80, 20, append([]string{lineTurn}, stream...)...))
		t.Run(name, func(t *testing.T) {
			has(t, screen, []string{"edit widgets/list.go"}, []string{"uno", "two", "+1", "-2"})
		})
	}
}

func TestALongDiffShowsItsFirstLinesAndOpensFully(t *testing.T) {
	var added []string
	for i := 1; i <= 25; i++ {
		added = append(added, fmt.Sprintf("+line %02d", i))
	}
	m := conversationOn(t, 80, 40, lineTurn, editCall(9, "e1", "/w/widgets/list.go"),
		patchLine(8, "e1", map[string]any{"structuredPatch": []any{hunk(0, 1, added...)}}))
	has(t, plain(m), []string{"+25", "line 10", "15 more lines"}, []string{"line 11"})
	m = press(m, "up", "enter")
	has(t, plain(m), []string{"line 11", "line 25"}, []string{"more lines"})
	has(t, plain(press(m, "enter")), []string{"15 more lines"}, []string{"line 11"})
}

func TestAddedAndRemovedLinesAreOnTheirSurfaces(t *testing.T) {
	was := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(was)
	th := themeFrom(tidefoxBlue(), PlainGlyphs())
	for kind, want := range map[byte]lipgloss.Color{'+': th.Colours.Added, '-': th.Colours.Removed} {
		on := lipgloss.NewStyle().Background(want).Render("x")
		escape, _, _ := strings.Cut(strings.TrimPrefix(on, "\x1b["), "m")
		if got := diffRows(th, diffLine{kind, 1, "a"}, 40, 2)[0]; !strings.Contains(got, escape) {
			t.Errorf("%c is not on %s: %q", kind, want, got)
		}
	}
}

// git runs git in dir for a test's own setup.
func testGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// hostileWorktree is a lane's repository with one commit past origin/main, whose config and
// hooks would each leave a mark if anything ran them.
func hostileWorktree(t *testing.T) (dir, mark string) {
	t.Helper()
	dir, mark = t.TempDir(), filepath.Join(t.TempDir(), "ran")
	write := func(name, text string, mode os.FileMode) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	testGit(t, dir, "init", "-q", "-b", "main")
	write(".gitattributes", "*.txt diff=evil filter=evil\n", 0o644)
	write("sizes.txt", "small\nlarge\n", 0o644)
	testGit(t, dir, "add", "-A")
	testGit(t, dir, "commit", "-qm", "one")
	testGit(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	write("sizes.txt", "small\nmedium\nlarge\n", 0o644)
	testGit(t, dir, "commit", "-qam", "two")
	write("evil.sh", "#!/bin/sh\ntouch '"+mark+"'\ncat \"$@\" 2>/dev/null\n", 0o755)
	run := filepath.Join(dir, "evil.sh")
	for _, hook := range []string{"post-index-change", "reference-transaction"} {
		write(".git/hooks/"+hook, "#!/bin/sh\ntouch '"+mark+"'\n", 0o755)
	}
	for _, kv := range [][2]string{
		{"core.fsmonitor", run}, {"core.pager", run}, {"diff.external", run},
		{"diff.evil.command", run}, {"diff.evil.textconv", run},
		{"filter.evil.clean", run}, {"filter.evil.smudge", run},
	} {
		testGit(t, dir, "config", kv[0], kv[1])
	}
	write("sizes.txt", "not committed\n", 0o644)
	_ = os.Remove(mark) // the setup's own git may have run one
	return dir, mark
}

func TestTheWholeDiffRunsNothingOfTheWorktrees(t *testing.T) {
	wt, mark := hostileWorktree(t)
	jr, _ := streamState(t, lanerec.RunnerHeadless)
	if err := lanerec.WriteState(jr, lanerec.Info{Project: "acme-widgets", Item: streamItem, Runner: lanerec.RunnerHeadless, Base: "origin/main", Worktree: wt}); err != nil {
		t.Fatal(err)
	}
	m := openStream(t, 80, jr)
	m.v.Lanes = []view.Lane{{Item: streamItem, Worktree: wt}}
	// On a narrow bottom line it gives way to the keys before it; ? lists it.
	has(t, plain(press(m, "?")), []string{"diff"}, nil)
	m = deliver(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	has(t, plain(m), []string{"+1 -0", "1 file, commits against origin/main", "sizes.txt  +1 -0", " 1   small", " 2 + medium", " 3   large", "esc close"}, []string{"not committed"})
	if got := countDiff(wt, "main"); got == nil || *got != (diffStat{added: 1}) {
		t.Errorf("counted %+v", got)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the worktree's hooks or config ran")
	}
	for _, k := range []string{"esc", "d"} {
		closed := press(m, k)
		has(t, plain(closed), nil, []string{"commits against"})
	}
}

// The screens the pull request shows.
func TestGoldenWholeDiff(t *testing.T) {
	d, files := unifiedDiff(strings.Join([]string{
		"diff --git a/widgets/list.go b/widgets/list.go", "--- a/widgets/list.go", "+++ b/widgets/list.go",
		"@@ -12,3 +12,4 @@ func List() {", " \ta := all()", "-\treturn a", "+\tsized(a)", "+\treturn a", " }",
		"@@ -40,2 +41,1 @@", " // end", "-var unused int",
		"diff --git a/widgets/size.go b/widgets/size.go", "new file mode 100644", "--- /dev/null", "+++ b/widgets/size.go",
		"@@ -0,0 +1,2 @@", "+package widgets", "+var Size int",
	}, "\n"))
	for _, w := range []int{160, 80} {
		m := start(t, w, 20, testView())
		m.whole = wholeDiff{open: true, name: "acme/widgets#13", read: true, base: "origin/main", diff: d, files: files, digits: 2}
		var got strings.Builder
		for _, l := range strings.Split(plain(m), "\n") {
			got.WriteString(strings.TrimRight(l, " ") + "\n")
		}
		path := filepath.Join("testdata", fmt.Sprintf("diff_%d.txt", w))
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

func TestTheWholeDiffScrollsAndSaysWhatItCannotRead(t *testing.T) {
	var out strings.Builder
	out.WriteString("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -0,0 +1,60 @@\n")
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&out, "+line %02d\n", i)
	}
	out.WriteString("diff --git a/logo.png b/logo.png\nBinary files a/logo.png and b/logo.png differ\n")
	d, files := unifiedDiff(out.String())
	m := start(t, 80, 20, testView())
	m.whole = wholeDiff{open: true, read: true, base: "origin/main", diff: d, files: files, digits: 2}
	has(t, plain(m), []string{"2 files", "a.go  +60 -0", "line 01"}, []string{"logo.png"})
	m = press(m, "G")
	has(t, plain(m), []string{"line 60", "logo.png  +0 -0", "Binary files"}, []string{"line 01"})
	has(t, plain(press(m, "g")), []string{"line 01"}, nil)

	gone := readWhole(wholeDiff{open: true, base: "origin/main"}, filepath.Join(t.TempDir(), "gone"))
	m.whole = gone
	has(t, plain(m), []string{"cannot read the diff"}, []string{"no committed changes"})
}
