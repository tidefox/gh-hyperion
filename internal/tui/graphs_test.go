package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/view"
)

func blueTheme(t *testing.T) Theme {
	t.Helper()
	th, err := NamedTheme("tidefox-blue", NerdGlyphs())
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func TestTheActivityHasAColourForEachKindOfWork(t *testing.T) {
	th := blueTheme(t)
	c := th.Colours
	want := map[string]Colour{view.WorkRead: c.Dim, view.WorkEdit: c.Blue, view.WorkTest: c.Local, view.WorkRun: c.Secondary}
	kinds := []string{view.WorkRead, view.WorkEdit, view.WorkTest, view.WorkRun}
	bars := th.activity([]int{3, 5, 9, 1}, kinds)
	if len(bars) != 4 {
		t.Fatalf("%d parts", len(bars))
	}
	for i, k := range kinds {
		if bars[i].fg != want[k] {
			t.Errorf("a cell of %s is %s, want %s", k, bars[i].fg, want[k])
		}
	}
	if got := th.activity([]int{0, 1}, []string{"", view.WorkEdit}); got[0].fg != c.Border {
		t.Errorf("a time without calls is %s", got[0].fg)
	}
	// The legend has the kinds that are there, each sample in the colour of its cells.
	legend := th.workLegend([]string{view.WorkTest, view.WorkEdit, view.WorkTest}, 60)
	if got := textOf(legend); !strings.Contains(got, view.WorkEdit) || !strings.Contains(got, view.WorkTest) || strings.Contains(got, view.WorkRead) {
		t.Errorf("the legend is %q", got)
	}
	for _, s := range legend {
		if strings.HasPrefix(s.s, "■") && s.fg != c.Blue && s.fg != c.Local {
			t.Errorf("a sample is %s", s.fg)
		}
	}
	// All four fit the panel, by shorter names.
	if got := textOf(th.workLegend(kinds, 34)); got != "■ read   ■ edit   ■ test   ■ run" {
		t.Errorf("in the panel the legend is %q", got)
	}
	// Without colour there is no sample to look at.
	plainTheme := NewTheme(PlainGlyphs())
	plainTheme.Colours = Palette{}
	if got := textOf(plainTheme.workLegend(kinds, 60)); strings.Contains(got, "■") {
		t.Errorf("without colour the legend is %q", got)
	}
}

func TestAMetersColourIsItsLevel(t *testing.T) {
	th := blueTheme(t)
	for share, want := range map[float64]Colour{0: th.Colours.Blue, .74: th.Colours.Blue, .75: th.Colours.Text, .89: th.Colours.Text, .9: th.Colours.Red, 1.2: th.Colours.Red} {
		if got := th.level(share); got != want {
			t.Errorf("at %.2f: %s, want %s", share, got, want)
		}
		if got := th.levelText(share, "x"); got.bold != (share >= levelHigh) {
			t.Errorf("at %.2f the figure's weight is %v", share, got.bold)
		}
	}
}

func TestEverySeriesOfTheLanesChartIsInItsLegend(t *testing.T) {
	v := draftView()
	draftTrends(&v)
	m := press(draftModel(t, 160, 44, v, draftOptions(t)), "T")
	out := plain(m)
	at := slices.IndexFunc(strings.Split(out, "\n"), func(l string) bool {
		return strings.Contains(l, "working") && strings.Contains(l, "needs you") && strings.Contains(l, "merged") && strings.Contains(l, "failed")
	})
	if at < 0 {
		t.Errorf("no legend:\n%s", out)
	}
}
