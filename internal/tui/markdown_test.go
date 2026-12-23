package tui

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

const wideTable = "Two ways:\n\n" +
	"| Slice | Files | Done when | Size | Why it is needed now |\n|---|---|:-:|--:|---|\n" +
	"| Store gift cards and their balance | `internal/giftcard/store.go` | Balance never goes below zero | S | The checkout needs a balance to take from |\n" +
	"| บัตรของขวัญ และยอดคงเหลือ | internal/checkout | 残高がゼロを下回らない | M | รองรับหลายสกุลเงิน |\n"

func tidefox(t *testing.T) Theme {
	t.Helper()
	th, err := NamedTheme("tidefox-blue", NerdGlyphs())
	if err != nil {
		t.Fatal(err)
	}
	return th
}

// mdText is the drawn lines without colours and the spaces at their ends.
func mdText(t Theme, s string, w int) []string {
	out := markdown(t, s, w)
	for i := range out {
		out[i] = strings.TrimRight(ansi.Strip(out[i]), " ")
	}
	return out
}

func same(t *testing.T, got []string, want ...string) {
	t.Helper()
	if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
		t.Errorf("drawn as\n%s\nwant\n%s", g, w)
	}
}

func TestMarkdownTables(t *testing.T) {
	th := tidefox(t)
	same(t, mdText(th, wideTable, 60),
		"Two ways:",
		"",
		"Slice          Files       Done when    Size   Why it is",
		"                                               needed now",
		strings.Repeat("─", 60),
		"Store gift     internal/    Balance        S   The checkout",
		"cards and      giftcard/   never goes          needs a",
		"their          store.go    below zero          balance to",
		"balance                                        take from",
		"",
		"บัตรของขวัญ      internal/   残高がゼロ      M   รองรับหลายสกุลเ",
		"และยอดคงเหลือ   checkout    を下回らな          งิน",
		"                               い")
	// What fits is as wide as what it holds.
	same(t, mdText(th, "| a | b |\n|---|---|\n| one | 2 |\n| three | 4 |", 76), "a       b", "─────────", "one     2", "three   4")
	// Where the words do not fit side by side each row is a list.
	got := strings.Join(mdText(th, wideTable, 30), "\n")
	for _, want := range []string{"Slice: Store gift cards and", "Size: S", "Files: internal/checkout"} {
		if !strings.Contains(got, want) {
			t.Errorf("at 30 cells it lacks %q:\n%s", want, got)
		}
	}
	// Nothing of any cell is lost at any width.
	flat := func(s string) string { return regexp.MustCompile(`[\s─]+`).ReplaceAllString(s, "") }
	for w := 2; w < 120; w++ {
		all := flat(strings.Join(mdText(th, "| h | i |\n|---|---|\n| internal/giftcard/store.go | 残高がゼロ |", w), ""))
		for _, r := range "internalgiftcardstorego残高がゼロ" {
			if !strings.ContainsRune(all, r) {
				t.Fatalf("at %d cells %q is lost: %q", w, r, all)
			}
		}
	}
}

func TestMarkdownTextIsLaidOut(t *testing.T) {
	th := tidefox(t)
	same(t, mdText(th, "# The **plan**\n\nSome *words* and `code`,\nand more.\n\n## Next\nGo.", 40),
		"The plan", "Some words and code, and more.", "", "Next", "Go.")
	same(t, mdText(th, "- one\n  - nested item that has to wrap\n    1. deeper\n- two\n\n9. nine\n10. ten", 24),
		"• one", "  • nested item that has", "    to wrap", "    1. deeper", "• two", "", " 9. nine", "10. ten")
	same(t, mdText(th, "> quoted words here\n\n```go\nfunc A() {\n    return\n}\n```\n---", 16),
		"quoted words", "here", "", "  func A() {", "      return", "  }", "", "────────────────")
	same(t, mdText(th, "> quoted words here", 18), "│ quoted words", "│ here")
	// A long line of code goes on further in, and none of it is lost.
	same(t, mdText(th, "```\nabc def ghi jkl mno pqr\n```", 20), "  abc def ghi", "    jkl mno pqr")
	// Prose is no wider than is good to read.
	for _, l := range mdText(th, strings.Repeat("words and ", 40), 120) {
		if ansi.StringWidth(l) > proseCells {
			t.Errorf("a line of %d cells", ansi.StringWidth(l))
		}
	}
}

func TestMarkdownStylesWithinThePalette(t *testing.T) {
	th := tidefox(t)
	out := strings.Join(markdown(th, "# Head\n\na **bold** *slanted* `code`\n\n```\nx\n```\n\n> q\n\n"+wideTable, 60), "\n")
	cells := screenCells(t, out, 60, strings.Count(out, "\n")+1)
	bold := ""
	for _, row := range cells {
		for _, c := range row {
			if strings.HasPrefix(c.fg, "#") || strings.HasPrefix(c.bg, "#") || strings.HasPrefix(c.fg, "colour") {
				t.Fatalf("%v is not of the palette", c)
			}
			if c.bold {
				bold += c.ch
			}
		}
	}
	if !strings.HasPrefix(bold, "Headbold") {
		t.Errorf("bold is %q", bold)
	}
	// Every cell is painted: no line has a hole for the terminal's own background.
	for _, l := range strings.Split(out, "\n") {
		if n := ansi.StringWidth(l); n != 60 || strings.HasSuffix(strings.TrimSuffix(l, "\x1b[m"), "\x1b[m ") {
			t.Errorf("a line of %d cells: %q", n, l)
		}
	}
	// With no surfaces, marks tell code apart.
	same(t, mdText(NewTheme(PlainGlyphs()), "- run `go vet`\n\n```\ngo vet\n```", 40), "- run `go vet`", "", "| go vet")
}

func TestMarkdownLinksSayWhereTheyGo(t *testing.T) {
	th := tidefox(t)
	out := strings.Join(markdown(th, "[the guide](https://example.com/a) [store](docs/store.md) <https://b.example> [x](javascript:y)", 72), "\n")
	if !strings.Contains(out, "\x1b]8;;https://example.com/a") || strings.Contains(out, "\x1b]8;;docs") || strings.Contains(out, "\x1b]8;;javascript") {
		t.Errorf("links: %q", out)
	}
	if got := ansi.Strip(out); !strings.Contains(got, "the guide (example.com) store (docs/store.md) https://b.example x") {
		t.Errorf("drawn as %q", got)
	}
}

// The risk: text a model repeats moves the cursor, sets a title or draws a picture.
func TestMarkdownPassesNoEscape(t *testing.T) {
	th := tidefox(t)
	style := regexp.MustCompile(`\x1b\[[0-9;:]*m|\x1b\]8;;[^\x07\x1b]*(\x07|\x1b\\)`)
	for _, s := range []string{
		"\x1b[2J\x1b]0;title\x07text \x9b31m", "&#27;[2J &#x1b;]0;x&#7;", "`\x1b[2J`", "```\n\x1b[2J&#27;\n```", "[a](https://e.com/\x1b[2J)",
		"[a](https://e.com/&#27;[2J)", "![i](/etc/passwd)", "<b \x1b[2J>", "| \x1b[2J | &#27;[1m |\n|--|--|\n| &#x9b;2J | b |",
	} {
		for _, l := range markdown(th, s, 40) {
			for _, r := range style.ReplaceAllString(l, "") {
				if r < 0x20 || r >= 0x7f && r < 0xa0 {
					t.Errorf("%q leaves %q in %q", s, r, l)
				}
			}
		}
	}
}

// A text cut off anywhere, as while it is written, is drawn, in whole lines, and what is above
// the last block does not move.
func TestMarkdownCutOffAnywhere(t *testing.T) {
	th := tidefox(t)
	full := "Intro **bold\n\n" + wideTable + "\n- a\n  - b `c\n\n```go\nx := 1\n```\n> q\n\n1. z [l](http://a.b"
	for i := range len(full) {
		for _, w := range []int{1, 7, 40, 76} {
			for _, l := range markdown(th, full[:i], w) {
				if n := ansi.StringWidth(l); n != w && w > 2 { // a wide character does not fit one cell
					t.Fatalf("cut at %d, %d cells: a line of %d: %q", i, w, n, l)
				}
			}
		}
	}
	// A table whose second line is not written yet keeps its lines.
	same(t, mdText(th, "| a | b |\n| -", 40), "| a | b |", "| -")
	head := mdText(th, full[:len("Intro **bold\n\n")+200], 76)
	if head[0] != mdText(th, full, 76)[0] {
		t.Errorf("the first line moved: %q", head[0])
	}
}

func TestMarkdownOfAnyDepthDoesNotOverflow(t *testing.T) {
	th := tidefox(t)
	var b strings.Builder
	for i := range 60 {
		fmt.Fprintf(&b, "%s- level %d\n", strings.Repeat("  ", i), i)
	}
	for _, s := range []string{b.String(), strings.Repeat("> ", 200) + "deep", strings.Repeat("ยาว", 400), strings.Repeat("|", 300) + "\n" + strings.Repeat("|-", 299) + "|"} {
		for _, l := range markdown(th, s, 40) {
			if n := ansi.StringWidth(l); n != 40 {
				t.Fatalf("a line of %d cells: %q", n, l)
			}
		}
	}
}

func BenchmarkMarkdown(b *testing.B) {
	th, _ := NamedTheme("tidefox-blue", NerdGlyphs())
	for b.Loop() {
		markdown(th, wideTable, 76)
	}
}
