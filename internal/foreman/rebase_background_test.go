package foreman

import (
	"testing"
	"time"
)

// A rebase runs the project's verify, so it runs beside the loop as a push does: the other
// lanes are ticked, its own lane is left alone, it takes one of the two slots, and stopping
// the loop waits for it.
func TestLoopRunsARebaseBesideItself(t *testing.T) {
	b := newBgLoop(100*time.Second, "A", "B", "C")
	b.pushed["B"] = true
	rebase := Step{Item: "A", Action: ActRebase, Ops: []Op{hypOp("rebase", "A")}}
	b.steps["A"] = []Step{rebase}
	b.on(30, "running", nil)
	b.on(70, "finished", func() { b.finish("A", "", nil) })
	b.run(t)

	// B is looked at while A rebases, and C's push takes the other slot.
	b.want(t, "", "tick A; start A; tick B; tick C; start C")
	b.want(t, "running", "tick B") // A and C are left alone at the interval
	b.want(t, "finished", "end A; tick A; end C")
	b.wantLog(t, "A rebase running in the background (1 of 2)", 1)
	b.wantLog(t, "A rebase finished", 1)
}
