package tui

import (
	"testing"

	"github.com/tidefox/gh-hyperion/internal/view"
)

func TestThePanelShowsAStartThatFailedBeforeTheUIOpened(t *testing.T) {
	before := New(Options{StartFailed: "foreman start: it did not start: no harness"})
	defer before.Close()
	m := start(t, 100, 24, foremanTestView(view.ForemanStopped))
	m.startFailed = before.startFailed
	has(t, plain(press(m, "f")), []string{"The last start failed", "no harness"}, nil)
}
