package foreman

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// The plan made right after a push arms auto-merge, and what the command said is logged. One
// that fails stops that lane alone.
func TestLoopArmsAutoMergeRightAfterAPush(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"armed":  {nil, "  auto-merge armed (squash)"},
		"failed": {errors.New("not allowed"), "A stopped: op 1 (hyp) failed: not allowed"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeLoop(time.Second)
			f.Once = true
			f.lanes = []LoopLane{{Item: "A", Headless: true}, {Item: "B", Headless: true}}
			f.steps["A"] = []Step{
				{Item: "A", Action: ActPush, Ops: []Op{hypOp("push", "A")}},
				{Item: "A", Action: ActAutoMerge, Ops: []Op{hypOp("automerge", "A")}},
			}
			inner := f.Hyp
			f.Hyp = func(ctx context.Context, argv []string) (string, error) {
				inner(ctx, argv)
				if argv[0] == "automerge" && c.err == nil {
					return "auto-merge armed (squash)\n", nil
				}
				return "", c.err
			}
			f.run(t)
			if got := strings.Join(f.acts, ","); got != "plan A,push A,plan B,plan A,automerge A" {
				t.Fatalf("acts %q", got)
			}
			if log := strings.Join(f.logged, "\n"); !strings.Contains(log, c.want) {
				t.Errorf("log lacks %q:\n%s", c.want, log)
			}
		})
	}
}
