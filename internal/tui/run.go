package tui

import (
	"context"
	"io"

	tea "github.com/charmbracelet/bubbletea"
)

// Run opens the UI on in and out (a terminal) and returns when the operator quits or ctx is
// done. It uses the alternate screen and cell-motion mouse reporting, and writes nothing to
// disk. The only commands it runs are the acts the operator confirms (palette.go) and the rex
// commands that reach the conductor (conductor.go).
func Run(ctx context.Context, o Options, in io.Reader, out io.Writer) error {
	m := New(o)
	defer m.Close()
	p := tea.NewProgram(m,
		tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out),
		tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err := p.Run()
	if err != nil && ctx.Err() != nil {
		return nil // an interrupt is a way to quit
	}
	return err
}
