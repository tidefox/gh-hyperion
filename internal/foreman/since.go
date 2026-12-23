// Package foreman holds what the foreman decides, as code that can be tested: the clock a
// pull request's deadlines run on, the retry budget, choke detection and the next step for
// a lane. `hyp foreman run` carries the decisions out (docs/plan.md, "Agents never wait");
// deciding touches neither GitHub, the board nor a lane's process.
package foreman

import (
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// SinceFor is when the clock for a head commit began: the latest push of that commit that
// hyp recorded, else the first time the foreman saw it. Both are journal entries, so the clock
// survives a restart, and a new push after a red wake starts it again. ok is false when
// neither exists yet.
func SinceFor(entries []journal.Entry, head string) (since watch.Since, ok bool) {
	entries = Run(entries)
	for i := len(entries) - 1; i >= 0; i-- {
		if e := entries[i]; e.Kind == lanerec.KindPush && str(e, "sha") == head {
			return watch.Since{Time: e.Time, Source: "push"}, true
		}
	}
	var first time.Time
	for _, e := range entries {
		if e.Kind == lanerec.KindCISeen && str(e, "sha") == head {
			first = e.Time
			break
		}
	}
	if first.IsZero() {
		return watch.Since{}, false
	}
	return watch.Since{Time: first, Source: "seen"}, true
}

func str(e journal.Entry, key string) string {
	s, _ := e.Fields[key].(string)
	return s
}

// Run is the entries of the lane's latest run: those after its latest claim. A lane that was
// claimed again (the item went back to Ready, or its worktree was made anew) must not read a
// push, a pull request or a wake of the run before.
func Run(entries []journal.Entry) []journal.Entry { return entries[LastClaim(entries)+1:] }

// Pushed is the commit of the latest push in this run, or "".
func Pushed(entries []journal.Entry) string {
	es := Run(entries)
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].Kind == lanerec.KindPush {
			return str(es[i], "sha")
		}
	}
	return ""
}

// LastClaim is the index of the latest claim in the journal, or -1: what happened since is
// this run of the lane.
func LastClaim(entries []journal.Entry) int {
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Kind == lanerec.KindClaim {
			return i
		}
	}
	return -1
}

// Operator says whether the lane's latest claim made it operator-run (hyp claim --self). The
// claim line is in the state directory, which the lane's agent does not control.
func Operator(entries []journal.Entry) bool {
	i := LastClaim(entries)
	return i >= 0 && entries[i].Fields["mode"] == lanerec.ModeOperator
}
