package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func testSettings() SettingsData {
	return SettingsData{
		Host: []Setting{
			{Key: "foreman.model", Value: "acme-model", Source: "foreman-settings.toml", Path: "/h/foreman-settings.toml", About: "the model of every claim"},
			{Key: "foreman.effort", Value: "high", Source: "last run", About: "the effort level of the lanes", Choices: []string{"low", "high", "max"},
				Note: "the running foreman uses low until its next start"},
			{Key: "foreman.lanes", Value: "2", Source: "default", About: "how many lanes run at once"},
			{Key: "harness.order", Value: "claude", Source: "default", About: "which harness claims use"},
			{Key: "pools.main.mode", Value: "gradual", Source: "default", About: "how pool main paces claims", Choices: []string{"gradual", "race", "off"}},
		},
		Policy: []Setting{
			{Key: "commands.verify", Value: "make verify", Source: ".hyperion.toml", Path: "/w/.hyperion.toml", About: "what must pass before a turn ends"},
			{Key: "merge.auto", Value: "off", Source: "default", About: "the auto-merge method"},
		},
	}
}

// settingsOn is the Settings view at w x h over data; f records what is run, reads counts the
// reads of the settings.
func settingsOn(t *testing.T, w, h int, th Theme, f *fakeHyp, data SettingsData, reads *int) Model {
	t.Helper()
	m := New(Options{Dir: "/w", Theme: th, Now: func() time.Time { return testNow },
		Settings: func() (SettingsData, error) {
			if reads != nil {
				*reads++
			}
			return data, nil
		},
		Exec: func(args []string) (string, error) {
			f.calls = append(f.calls, args)
			return f.out, f.err
		}})
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: w, Height: h})
	m = send(m, viewMsg{v: testView(), changed: true})
	return deliver(m, keyMsg(","))
}

func plainSettings(t *testing.T, f *fakeHyp) Model {
	return settingsOn(t, 160, 44, NewTheme(PlainGlyphs()), f, testSettings(), nil)
}

func TestSettingsListsEveryRowWithItsValueAndSource(t *testing.T) {
	for _, w := range []int{80, 120, 160} {
		m := settingsOn(t, w, 60, NewTheme(PlainGlyphs()), &fakeHyp{}, testSettings(), nil)
		out := plain(m)
		has(t, out, []string{"Foreman", "Harness", "Pools", "Project policy", "read-only", "foreman.model", "acme-model", "foreman-settings",
			"last run", "harness.order", "pools.main.mode", "gradual", "commands.verify", "make verify", ".hyperion.toml",
			"the running foreman uses low", "how pool main paces claims"}, nil)
		for _, l := range strings.Split(out, "\n") {
			if cells.StringWidth(l) > w {
				t.Errorf("%d columns: a line is %d wide: %q", w, cells.StringWidth(l), l)
			}
		}
	}
	// The full path is in the chosen row's detail.
	has(t, plain(plainSettings(t, &fakeHyp{})), []string{"from /h/foreman-settings.toml"}, []string{"from /w/.hyperion.toml"})
}

func TestSettingsTabIsReachedByKeyClickAndCommands(t *testing.T) {
	m := start(t, 160, 30, testView())
	for _, got := range []Model{
		press(m, ","),
		clickTop(t, m, "Settings"),
		press(m, "ctrl+p", "s", "e", "t", "t", "enter"),
	} {
		if !got.set.open {
			t.Fatalf("not open:\n%s", plain(got))
		}
		has(t, topOf(got), []string{"[Settings]"}, nil)
	}
	if m = press(m, ",", ","); m.set.open {
		t.Error(", does not go back")
	}
	if m = press(m, ",", "esc"); m.set.open {
		t.Error("esc does not go back")
	}
	for _, key := range []string{"T", "b", "M"} {
		if got := press(m, ",", key); got.set.open {
			t.Errorf("%s leaves the view open", key)
		}
	}
	if got := clickTop(t, press(m, ","), "Telemetry"); got.set.open || !got.trends.open {
		t.Error("a click on another view does not leave")
	}
	has(t, plain(press(plainSettings(t, &fakeHyp{}), "?")), []string{"Keys here", "search", "change"}, nil)
	has(t, plain(press(m, "?")), []string{",                            settings"}, nil)
}

func TestSettingsSearchByNameAndByDescription(t *testing.T) {
	m := do(plainSettings(t, &fakeHyp{}), "/", "E", "F", "F", "O", "R", "T")
	has(t, plain(m), []string{"foreman.effort", "1 of 7", "Foreman"}, []string{"foreman.model", "Harness", "Pools", "Project policy"})
	m = do(plainSettings(t, &fakeHyp{}), "/", "p", "a", "s", "s")
	has(t, plain(m), []string{"commands.verify", "Project policy"}, []string{"foreman.model", "Foreman  "})
	has(t, plain(do(m, "z")), []string{"no setting matches", "passz"}, []string{"commands.verify", "Project policy"})
}

func TestSettingsLettersInTheSearchBoxDoNothingElse(t *testing.T) {
	f := &fakeHyp{}
	m := do(plainSettings(t, f), "/")
	for _, k := range []string{"q", "b", "T", "M", "p", "c", "f", "n", "t", "?", ",", "y", "/"} {
		next, cmd := m.Update(keyMsg(k))
		m = next.(Model)
		if cmd != nil && !m.searching() {
			t.Fatalf("%s was taken as an act", k)
		}
	}
	if !m.set.open || !m.searching() || m.set.query != "qbTMpcfnt?,y/" || len(f.calls) != 0 {
		t.Fatalf("open %v, query %q, calls %q", m.set.open, m.set.query, f.calls)
	}
	// Esc clears, then leaves the box, then goes back.
	m = press(m, "esc")
	if m.set.query != "" || !m.searching() {
		t.Fatalf("first esc: %q %v", m.set.query, m.searching())
	}
	if m = press(m, "esc"); m.searching() || !m.set.open {
		t.Fatal("second esc did not leave the box")
	}
	if m = press(m, "esc"); m.set.open {
		t.Fatal("third esc did not go back")
	}
}

func TestSettingsChangeRunsItsCommandOnlyOnYes(t *testing.T) {
	f := &fakeHyp{out: "wrote /h/foreman-settings.toml\n"}
	reads := 0
	m := settingsOn(t, 100, 30, NewTheme(PlainGlyphs()), f, testSettings(), &reads)
	m = do(m, "down", "enter") // foreman.effort, a choice
	has(t, plain(m), []string{"low", "high  (now)", "max", "remove the setting"}, nil)
	m = do(m, "down", "enter")
	has(t, plain(m), []string{"hyp settings set -C /w foreman.effort max", "run it? y/n", "until its next start"}, nil)
	if len(f.calls) != 0 {
		t.Fatalf("ran before the yes: %q", f.calls)
	}
	// Enter is not a yes, and n runs nothing.
	if m = do(m, "enter", "n"); len(f.calls) != 0 || m.palette.step != paletteClosed || !m.set.open {
		t.Fatalf("n: ran %q, step %d", f.calls, m.palette.step)
	}
	before := reads
	m = do(m, "enter", "enter", "y")
	// The box starts at the value in force: enter twice confirms it as it is.
	want := []string{"settings", "set", "-C", "/w", "foreman.effort", "high"}
	if len(f.calls) != 1 || !slices.Equal(f.calls[0], want) {
		t.Fatalf("ran %q, want %q", f.calls, want)
	}
	has(t, plain(m), []string{"done", "wrote /h/foreman-settings.toml"}, nil)
	if reads <= before {
		t.Error("the settings were not read again")
	}
}

func TestSettingsTextBoxAndRemoval(t *testing.T) {
	f := &fakeHyp{}
	m := do(plainSettings(t, f), "enter") // foreman.model, a text box with its value
	has(t, plain(m), []string{"> acme-model", "Emptied, the setting is removed."}, nil)
	m = do(m, "2", "q", "backspace", "enter")
	has(t, plain(m), []string{"hyp settings set -C /w foreman.model acme-model2"}, nil)
	m = do(m, "n", "enter")
	m = send(m, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m = do(m, "enter")
	has(t, plain(m), []string{"foreman.model ''", "removes the setting"}, nil)
	if do(m, "y"); len(f.calls) != 1 || f.calls[0][len(f.calls[0])-1] != "" {
		t.Fatalf("ran %q", f.calls)
	}
	// A value that starts with a dash is not a flag.
	m = do(plainSettings(t, f), "enter")
	m = send(m, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m = do(m, "-", "x", "enter")
	has(t, plain(m), []string{"hyp settings set -C /w -- foreman.model -x"}, nil)
}

func TestSettingsShowsARefusal(t *testing.T) {
	f := &fakeHyp{out: "settings: project.max_lanes is 2, got 9\n", err: errors.New("exit status 1")}
	m := do(plainSettings(t, f), "down", "down", "enter", "backspace", "9", "enter", "y")
	has(t, plain(m), []string{"refused or failed", "project.max_lanes is 2, got 9"}, nil)
	if m = do(m, "esc"); !m.set.open || m.palette.step != paletteClosed {
		t.Error("esc did not go back to the settings")
	}
}

func TestSettingsPolicyIsReadOnly(t *testing.T) {
	f := &fakeHyp{}
	m := do(plainSettings(t, f), "G") // merge.auto, the last
	has(t, footOf(m), []string{"/ search"}, []string{"enter change"})
	m = do(m, "enter")
	if m.set.edit.key != "" || m.palette.step != paletteClosed || len(f.calls) != 0 {
		t.Fatalf("policy was opened for a change:\n%s", plain(m))
	}
	has(t, footOf(m), []string{"merge.auto is set in .hyperion.toml through a pull request"}, nil)
}

func TestSettingsClicks(t *testing.T) {
	at := func(m Model, s string) int {
		return slices.IndexFunc(strings.Split(plain(m), "\n"), func(l string) bool { return strings.Contains(l, s) })
	}
	m := plainSettings(t, &fakeHyp{})
	m = send(m, leftClick(10, at(m, "harness.order")))
	if m.set.sel != "harness.order" || m.set.edit.key != "" {
		t.Fatalf("chose %q", m.set.sel)
	}
	if m = send(m, leftClick(10, at(m, "harness.order"))); m.set.edit.key != "harness.order" {
		t.Fatalf("a second click opened %q", m.set.edit.key)
	}
	m = do(m, "esc")
	if m = send(m, leftClick(10, at(m, "search settings"))); !m.searching() {
		t.Error("a click on the search box does not focus it")
	}
	m = plainSettings(t, &fakeHyp{})
	m = do(m, "down", "enter")
	m = send(m, leftClick(10, at(m, "  max")))
	m = send(m, leftClick(10, at(m, "max")))
	has(t, plain(m), []string{"foreman.effort max", "run it?"}, nil)
}

// On a short screen the chosen row stays on it, and the search box does not scroll away.
func TestSettingsScrollsToTheChosenRow(t *testing.T) {
	for _, h := range []int{12, 18, 24} {
		m := settingsOn(t, 80, h, NewTheme(PlainGlyphs()), &fakeHyp{}, testSettings(), nil)
		for range 8 {
			i, rows := m.chosenSetting()
			has(t, plain(m), []string{"> " + rows[i].Key, "search settings"}, nil)
			m = press(m, "down")
		}
		for range 8 {
			m = press(m, "up")
			i, rows := m.chosenSetting()
			has(t, plain(m), []string{"> " + rows[i].Key, "search settings"}, nil)
		}
		has(t, plain(m), []string{"Foreman"}, nil)
	}
}

// With no colours the chosen row and the policy are still told apart, by mark and word.
func TestSettingsWithoutColour(t *testing.T) {
	th := themeFrom(Palette{}, NerdGlyphs())
	m := settingsOn(t, 120, 40, th, &fakeHyp{}, testSettings(), nil)
	raw := m.View().Content
	if strings.Contains(raw, "38;") || strings.Contains(raw, "48;") {
		t.Error("a colour is drawn")
	}
	has(t, plain(m), []string{th.Glyphs.Cursor + " foreman.model", "read-only", th.Glyphs.Line + th.Glyphs.Line}, nil)
}

// The read is a command of its own: opening the view draws at once, and an old answer is dropped.
func TestSettingsReadDoesNotBlock(t *testing.T) {
	block := make(chan struct{})
	m := New(Options{Theme: NewTheme(PlainGlyphs()), Now: func() time.Time { return testNow },
		Settings: func() (SettingsData, error) { <-block; return testSettings(), nil }})
	t.Cleanup(m.Close)
	m = send(send(m, tea.WindowSizeMsg{Width: 100, Height: 24}), viewMsg{v: testView(), changed: true})
	next, cmd := m.Update(keyMsg(",")) // returns, though the reader would not
	m = next.(Model)
	has(t, plain(m), []string{"Reading the settings"}, nil)
	if cmd == nil {
		t.Fatal("nothing is read")
	}
	close(block)
	m = send(m, settingsMsg{seq: m.set.seq - 1, data: testSettings()})
	has(t, plain(m), []string{"Reading the settings"}, nil)
	has(t, plain(run(m, cmd)), []string{"foreman.model"}, nil)

	failed := send(m, settingsMsg{seq: m.set.seq, err: errors.New("pools.toml: bad")})
	has(t, plain(failed), []string{"cannot read the settings: pools.toml: bad"}, nil)
}

// A yes to a change waits as long as any other (yes.go).
func TestSettingsYesTooSoonRunsNothing(t *testing.T) {
	f := &fakeHyp{}
	m := plainSettings(t, f)
	m.settle = yesAfter
	if m = do(m, "enter", "enter", "y"); len(f.calls) != 0 {
		t.Fatalf("ran %q", f.calls)
	}
	has(t, plain(m), []string{"nothing run"}, nil)
}
