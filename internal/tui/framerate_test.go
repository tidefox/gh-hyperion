package tui

import "testing"

// Ten redraws a second made a held key and the wheel move in visible jumps.
func TestScrollingIsNotHeldToAFewFramesASecond(t *testing.T) {
	if maxFPS < 30 {
		t.Errorf("at most %d redraws a second: a held key moves in jumps", maxFPS)
	}
}
