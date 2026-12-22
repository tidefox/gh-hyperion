package tui

import (
	"context"
	"io"
	"os"
	"runtime"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/term"
	"github.com/muesli/termenv"
)

// maxFPS bounds how often the screen is redrawn: a busy lane's stream gains lines faster than
// anyone reads them.
const maxFPS = 10

// Run opens the UI on in and out (a terminal) and returns when the operator quits or ctx is
// done. It uses the alternate screen and cell-motion mouse reporting, and writes nothing to
// disk but what the operator has opened (seen.go). The only commands it runs are the acts the
// operator confirms (palette.go), the rex commands and the full harness that reach the
// conductor (conductor.go) and read-only git diffs of each lane (diff.go).
func Run(ctx context.Context, o Options, in io.Reader, out io.Writer) error {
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
	}
	o.Theme = settleTheme(o.Theme, replies, out, os.Getenv)

	m := New(o)
	defer m.Close()
	m.conductor.tty = replies
	var model tea.Model = m
	if m.theme.Paint {
		model = painted{m, baseSequence(m.theme.Colours)}
	}
	p := tea.NewProgram(model,
		tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out),
		tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithFPS(maxFPS))
	_, err := p.Run()
	if err != nil && ctx.Err() != nil {
		return nil // an interrupt is a way to quit
	}
	return err
}

// settleTheme is the theme to draw with: no colours under NO_COLOR, and for an Auto theme the
// one derived from the terminal's answer. With no answer, or a terminal of only 16 colours,
// which cannot show the mixed shades, it stays the ANSI one.
func settleTheme(t Theme, replies *termInput, out io.Writer, getenv func(string) string) Theme {
	if t.Glyphs.Name == "" {
		t = NewTheme(PlainGlyphs())
	}
	if getenv("NO_COLOR") != "" {
		// Lipgloss drops bold too for NO_COLOR; with no colours in the styles, this keeps it.
		lipgloss.SetColorProfile(termenv.ANSI)
		return themeFrom(Palette{}, t.Glyphs)
	}
	switch getenv("TERM") {
	case "", "linux", "dumb":
		return t // these may print the query rather than answer it
	}
	profile := lipgloss.ColorProfile()
	if !t.Auto || replies == nil || (profile != termenv.TrueColor && profile != termenv.ANSI256) {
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

func (p painted) View() string { return paint(p.Model.View(), p.base) }

func baseSequence(c Palette) string {
	s := lipgloss.NewStyle().Foreground(c.Text).Background(c.Background).Render("x")
	before, _, _ := strings.Cut(s, "x")
	return before
}

// paint sets base at the start of every line and again after every reset in it.
func paint(view, base string) string {
	if base == "" {
		return view
	}
	const reset = "\x1b[0m"
	lines := strings.Split(view, "\n")
	for i, l := range lines {
		lines[i] = base + strings.ReplaceAll(l, reset, reset+base) + reset
	}
	return strings.Join(lines, "\n")
}
