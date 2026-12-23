package tui

import (
	"slices"
	"testing"
)

// The board may move while a diff waits for its yes. What is written must be the diff read.
func TestABoardThatMovedNeedsAnotherYes(t *testing.T) {
	var calls [][]string
	diff := "~ edit PVTI_46\n    priority: P1 -> P2"
	m := boardOn(t, 160, 44, draftView())
	m.boardSelect("PVTI_46")
	m.exec = func(args []string) (string, error) {
		calls = append(calls, args)
		return diff, nil
	}
	wrote := func() int {
		n := 0
		for _, c := range calls {
			if slices.Contains(c, "--yes") {
				n++
			}
		}
		return n
	}
	m = do(m, "e", "ctrl+u", "P2", "enter")
	diff = "~ edit PVTI_46\n    priority: P0 -> P2"
	if m = do(m, "y"); wrote() != 0 {
		t.Fatalf("wrote a diff that was not shown: %q", calls)
	}
	has(t, plain(m), []string{"priority: P0 -> P2", "The board changed", "run it? y/n"}, []string{"P1 -> P2"})
	if m = do(m, "y"); wrote() != 1 {
		t.Errorf("after a yes to the new diff: %q", calls)
	}
	has(t, plain(m), []string{"done"}, nil)
}
