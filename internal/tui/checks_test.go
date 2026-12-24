package tui

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/foreman"
)

// The verify on this machine and the checks in the cloud are told apart by colour, mark and word.
func TestLocalAndCloudChecksAreToldApartOnEveryView(t *testing.T) {
	with := func(keys ...string) Model {
		m := surfaced(t, 160, 44)
		m = inCI(m, "PVTI_44", ciChecks("pending", foreman.SnapshotChecks{Counted: 6, Passed: 3}))
		for _, c := range m.v.Columns { // the board's own copy of the item
			for i := range c.Items {
				if c.Items[i].ID == "PVTI_44" {
					c.Items[i] = m.viewItem("PVTI_44")
				}
			}
		}
		f := m.facts["PVTI_44"]
		f.doing = LaneBlock{}
		m.facts["PVTI_44"] = f
		return press(m, keys...)
	}
	board, onMap := with("b"), with("M")
	wantInk(t, board, "⌂ Local verify", "local", false, "")
	wantInk(t, board, "☁ CI running", "cloud", false, "")
	wantInk(t, onMap, "CI running", "cloud", false, "") // no room for the mark: its half disc and its word say it
	if got := onMap.cardNow(onMap.viewItem("PVTI_41"), mapChecks, 60, 1); !strings.Contains(got.s, "Running the local verify") || got.fg != onMap.theme.Colours.Local {
		t.Errorf("the lane that verifies says %+v", got)
	}

	lane := draftOpen(t, surfaced(t, 160, 44), "PVTI_41")
	wantInk(t, lane, "⌂ Verify", "local", false, "")
	wantInk(t, lane, "☁ CI ─", "cloud", false, "")
	wantInk(t, lane, "⌂ Local verify", "local", true, "")
	wantInk(t, lane, "☁ main", "green", false, "panel") // passed, in the cloud

	// The bar of a check has the colour of its place.
	c := onMap.theme.Colours
	if c.Local == c.Cloud || c.Local == c.Blue || c.Cloud == c.Blue {
		t.Errorf("one colour for two things: %+v", c)
	}
}

// Passed is green and failed red wherever a check ran; its mark still says where.
func TestAResultKeepsTheMarkOfItsPlace(t *testing.T) {
	th, err := NamedTheme("tidefox-blue", NerdGlyphs())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		at   checkPlace
		in   seg
		want string
	}{
		{localCheck, th.green("passed"), "⌂ passed"}, {cloudCheck, th.red("failed"), "☁ failed"}, {noCheck, th.blue("edit"), "edit"},
	} {
		if got := th.placed(c.at, c.in); got.s != c.want || got.fg != c.in.fg {
			t.Errorf("%q in %s, want %q in %s", got.s, got.fg, c.want, c.in.fg)
		}
	}
	m := inCI(mapOn(t, 200, 50, draftView()), "PVTI_44", ciChecks(verdictRed, foreman.SnapshotChecks{Counted: 2, Failing: []string{"lint"}}))
	if got := m.cardNow(m.viewItem("PVTI_44"), mapChecks, 60, 1); got.fg != m.theme.Colours.Red || !strings.HasPrefix(got.s, m.theme.Glyphs.Cloud+" CI failed") {
		t.Errorf("a CI that failed is %+v", got)
	}
}

func TestPlainMarksTellTheTwoChecksApart(t *testing.T) {
	g := PlainGlyphs()
	if g.Local == g.Cloud || g.NeedsYou == g.Review || g.Local+g.Cloud+g.Review == "" {
		t.Errorf("one mark for two things: %+v", g)
	}
	th := NewTheme(g)
	if got := textOf(th.checkCounts(1, 2, 30)); !strings.Contains(got, "= 1 local") || !strings.Contains(got, "% 2 CI") {
		t.Errorf("the checks' counts are %q", got)
	}
	if got := textOf(th.checkCounts(1, 2, 10)); strings.Contains(got, "local") {
		t.Errorf("%q is too long for its column", got)
	}
}
