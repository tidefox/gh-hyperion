package tui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/term"
)

// maxFPS bounds how often the screen is redrawn. It is what a held key and the wheel feel like, so
// it is a screen's own rate: a frame costs a millisecond or two to draw, and none is written when
// nothing changed. A busy lane does not set the pace, since its stream is read once a tick.
const maxFPS = 60

// crlfOutput is the terminal's output while its input is in raw mode by Run's own hand. Bubble
// Tea then takes it that the terminal turns a line feed into CR LF, which raw mode stops.
type crlfOutput struct{ term.File }

func (o crlfOutput) Write(p []byte) (int, error) {
	if _, err := o.File.Write(bytes.ReplaceAll(p, []byte("\n"), []byte("\r\n"))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Run opens the UI on in and out (a terminal) and returns when the operator quits or ctx is
// done. It uses the alternate screen and cell-motion mouse reporting, and writes nothing to
// disk but what the operator has opened (seen.go). The only commands it runs are the acts the
// operator confirms (palette.go), the conductor's full harness (conductor.go) and read-only
// git diffs of each lane (diff.go).
func Run(ctx context.Context, o Options, in io.Reader, out io.Writer) error {
	screen := out
	// On Windows Bubbletea reads the console through the file itself, so there the terminal is
	// not asked for its colours.
	var replies *termInput
	if f, ok := in.(*os.File); ok && runtime.GOOS != "windows" && term.IsTerminal(f.Fd()) {
		// Raw mode is set here: Bubbletea does it only for an input that is the terminal.
		state, err := term.MakeRaw(f.Fd())
		if err != nil {
			return err
		}
		defer func() { _ = term.Restore(f.Fd(), state) }()
		replies = newTermInput(f)
		replies.raw = func(on bool) error {
			if !on {
				return term.Restore(f.Fd(), state)
			}
			_, err := term.MakeRaw(f.Fd())
			return err
		}
		in = replies
		if o, ok := out.(term.File); ok {
			screen = crlfOutput{o}
		}
	}
	// Styles draw in full colour; the program brings them down to what the terminal shows.
	profile := colorprofile.Detect(out, os.Environ())
	o.Theme = settleTheme(o.Theme, replies, out, os.Getenv, profile)
	if os.Getenv("NO_COLOR") != "" {
		profile = colorprofile.ANSI // no colours are in the styles, and this keeps bold
	}

	m := New(o)
	defer m.Close()
	m.settle = yesAfter
	m.chart.on = true
	m.chart.motion.on = os.Getenv("HYP_UI_MOTION") != "off"
	m.conductor.tty = replies
	var model tea.Model = m
	if m.theme.Paint {
		model = painted{m, baseSequence(m.theme.Colours)}
	}
	p := tea.NewProgram(model,
		tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(screen),
		tea.WithColorProfile(profile), tea.WithFPS(maxFPS))
	last, err := p.Run()
	if pm, ok := last.(painted); ok {
		last = pm.Model
	}
	// The program has left the alternate screen: this stays on the operator's terminal.
	if lm, ok := last.(Model); ok {
		if note := quitNote(lm); note != "" {
			fmt.Fprint(out, note+"\r\n")
		}
	}
	if err != nil && ctx.Err() != nil {
		return nil // an interrupt is a way to quit
	}
	return err
}

// settleTheme is the theme to draw with: no colours under NO_COLOR, and for an Auto theme the
// one derived from the terminal's answer. With no answer, or a terminal of only 16 colours,
// which cannot show the mixed shades, it stays the ANSI one.
func settleTheme(t Theme, replies *termInput, out io.Writer, getenv func(string) string, profile colorprofile.Profile) Theme {
	if t.Glyphs.Name == "" {
		t = NewTheme(PlainGlyphs())
	}
	if getenv("NO_COLOR") != "" {
		return themeFrom(Palette{}, t.Glyphs)
	}
	switch getenv("TERM") {
	case "", "linux", "dumb":
		return t // these may print the query rather than answer it
	}
	if !t.Auto || replies == nil || (profile != colorprofile.TrueColor && profile != colorprofile.ANSI256) {
		return t
	}
	if c, ok := replies.ask(out, colourTimeout); ok {
		return themeFrom(derive(c), t.Glyphs)
	}
	return t
}

// painted draws a Model on the theme's own background.
type painted struct {
	Model
	base string // the escape sequence that sets the theme's text and background
}

func (p painted) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := p.Model.Update(msg)
	p.Model = next.(Model)
	return p, cmd
}

func (p painted) View() tea.View {
	v := p.Model.View()
	v.Content = paint(v.Content, p.base)
	return v
}

func baseSequence(c Palette) string {
	s := lipgloss.NewStyle().Foreground(c.Text.Color()).Background(c.Background.Color()).Render("x")
	before, _, _ := strings.Cut(s, "x")
	return before
}

// paint sets base at the start of every line and again after every reset in it.
func paint(view, base string) string {
	if base == "" {
		return view
	}
	const reset = "\x1b[0m"
	// Lipgloss ends a style with the short form.
	again := strings.NewReplacer(reset, reset+base, "\x1b[m", "\x1b[m"+base)
	lines := strings.Split(view, "\n")
	for i, l := range lines {
		lines[i] = base + again.Replace(l) + reset
	}
	return strings.Join(lines, "\n")
}
