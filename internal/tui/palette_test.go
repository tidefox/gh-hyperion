package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

var ctrlP = keyMsg("ctrl+p")

// fakeHyp records the commands the palette runs.
type fakeHyp struct {
	calls [][]string
	out   string
	err   error
}

// paletteOn is a Model with the first item (PVTI_n1) selected and the palette open.
func paletteOn(t *testing.T, f *fakeHyp, src *fakeSource) Model {
	t.Helper()
	o := Options{Dir: "/w", Theme: NewTheme(PlainGlyphs()), Exec: func(args []string) (string, error) {
		f.calls = append(f.calls, args)
		return f.out, f.err
	}}
	if src != nil {
		o.Source = src
	}
	m := New(o)
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m = send(m, viewMsg{v: testView(), changed: true})
	return send(press(m, "g", "down"), ctrlP)
}

// yes confirms the act on screen and delivers its answer; the command returned is what the
// model does next.
func yes(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(keyMsg("y"))
	if cmd == nil {
		t.Fatalf("y ran nothing:\n%s", plain(next.(Model)))
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok { // with a read of the open lane
		msg = batch[0]()
	}
	next, cmd = next.(Model).Update(msg)
	return next.(Model), cmd
}

func TestPaletteListsAndFiltersTheActs(t *testing.T) {
	m := paletteOn(t, &fakeHyp{}, nil)
	out := plain(m)
	for _, want := range []string{"halt", "resume", "hold acme/widgets#12", "release acme/widgets#12", "stop acme/widgets#12", "say acme/widgets#12", "override acme/widgets#12", "pace"} {
		if !strings.Contains(out, want) {
			t.Errorf("the palette lacks %q:\n%s", want, out)
		}
	}
	out = plain(press(m, "o", "v", "r"))
	if !strings.Contains(out, "override") || strings.Contains(out, "halt") {
		t.Errorf("filter ovr:\n%s", out)
	}
	if out = plain(press(m, "esc")); strings.Contains(out, "override") {
		t.Errorf("esc did not close:\n%s", out)
	}
}

func TestEveryActRunsItsCommandOnlyAfterYes(t *testing.T) {
	for _, c := range []struct {
		name, text string
		want       []string
	}{
		{"halt", "", []string{"foreman", "halt", "-C", "/w"}},
		{"halt", "bad deploy", []string{"foreman", "halt", "-C", "/w", "--reason", "bad deploy"}},
		{"resume", "", []string{"foreman", "resume", "-C", "/w"}},
		{"hold", "", []string{"lane", "hold", "-C", "/w", "PVTI_n1"}},
		{"release", "", []string{"lane", "release", "-C", "/w", "PVTI_n1"}},
		{"stop", "", []string{"lane", "stop", "-C", "/w", "PVTI_n1"}},
		{"say", "-q is wrong", []string{"lane", "say", "-C", "/w", "--", "PVTI_n1", "-q is wrong"}},
		{"override", "flaky", []string{"lane", "override", "-C", "/w", "--reason", "flaky", "PVTI_n1"}},
		{"pace", "main race --for 2h", []string{"pace", "main", "race", "--for", "2h"}},
	} {
		f := &fakeHyp{}
		m := press(paletteOn(t, f, nil), c.name, "enter")
		if m.palette.step == paletteAsk {
			m = press(m, c.text, "enter")
		}
		// Neither a second enter nor a stray key confirms.
		m = press(m, "enter", "x")
		if len(f.calls) != 0 || !strings.Contains(plain(m), "run it? y/n") {
			t.Fatalf("%s: ran before y, or did not ask:\n%s", c.name, plain(m))
		}
		if !strings.Contains(plain(m), commandLine(c.want)) {
			t.Errorf("%s: the command line is not shown:\n%s", c.name, plain(m))
		}
		yes(t, m)
		if len(f.calls) != 1 || !slices.Equal(f.calls[0], c.want) {
			t.Errorf("%s: ran %q, want %q", c.name, f.calls, c.want)
		}
	}
}

func TestPaletteRunsNothingWhenItShouldNot(t *testing.T) {
	f := &fakeHyp{}
	m := paletteOn(t, f, nil)
	for _, k := range []string{"n", "esc"} {
		if got := press(m, "stop", "enter", k); got.palette.step != paletteClosed {
			t.Errorf("%s did not cancel", k)
		}
	}
	if got := press(m, "say", "enter", "enter"); got.palette.step != paletteAsk {
		t.Error("say went on with an empty note")
	}
	// With a group header selected there is no item to act on.
	none := send(press(m, "esc", "up"), ctrlP)
	if got := press(none, "stop", "enter"); got.palette.step != paletteList || !strings.Contains(plain(got), "select one first") {
		t.Errorf("stop with no item:\n%s", plain(got))
	}
	// A command that does not fit on the screen cannot be confirmed.
	long := press(m, "say", "enter", strings.Repeat("word ", 90), "enter")
	long = send(long, tea.WindowSizeMsg{Width: 40, Height: 8})
	if _, cmd := long.Update(keyMsg("y")); cmd != nil {
		t.Error("y ran a command that was cut off")
	}
	if len(f.calls) != 0 {
		t.Errorf("ran %q", f.calls)
	}
}

func TestPaletteShowsTheRefusalAndReloads(t *testing.T) {
	f := &fakeHyp{out: "lane hold: no running lane\n", err: errors.New("exit status 1")}
	src := &fakeSource{v: testView()}
	m, cmd := yes(t, press(paletteOn(t, f, src), "hold", "enter"))
	out := plain(m)
	for _, want := range []string{"exit status 1", "lane hold: no running lane"} {
		if !strings.Contains(out, want) {
			t.Errorf("screen lacks %q:\n%s", want, out)
		}
	}
	if cmd == nil {
		t.Fatal("no reload after the act")
	}
	if cmd(); src.reloads != 1 {
		t.Errorf("reloads: %d", src.reloads)
	}
	// An act that ends while a read is running is followed by one more read.
	m = send(press(m, "esc"), ctrlP)
	m.loading = true
	m, cmd = yes(t, press(m, "resume", "enter"))
	if cmd != nil {
		t.Fatal("two reads at once")
	}
	if _, cmd = m.Update(viewMsg{v: testView()}); cmd == nil {
		t.Error("no read after the one that was running")
	}
}
