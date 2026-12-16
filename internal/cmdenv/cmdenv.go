// Package cmdenv builds the environment an adapter command runs in (commands.verify,
// commands.pre_pr, commands.scan).
//
// Those commands are the project's own code, and a project's tests may exercise its own
// Hyperion integration. A command that inherits the lane's HYPERION_ variables
// (HYPERION_HARNESS, HYPERION_MODEL, the lane count, ...) then behaves differently under a
// lane than in CI. So an adapter command gets none of them, bar the ones hyp sets for it on
// purpose; docs/adapter.md, "The environment an adapter command gets", says which.
//
// The package imports nothing from the module: the Stop hook runs in the lane, and what it
// imports must not reach a credential.
package cmdenv

import "strings"

// prefix marks every variable Hyperion owns: the lane's (HYPERION_HARNESS, HYPERION_MODEL),
// the operator's (HYPERION_MAX_LANES, HYPERION_PLANNER_MODEL) and the credentials (they are
// HYPERION_ too).
const prefix = "HYPERION_"

// Adapter is env as an adapter command should see it: without any HYPERION_ variable. set
// ("NAME=value") are the variables hyp gives the command on purpose, added after the filter
// so they win over an inherited one of the same name; this is the whole allow-list, and it
// is the caller's, one command at a time (commands.scan gets HYPERION_SCAN_KIND). Callers
// that run a lane's code also drop git redirection and GitHub credentials first, with
// lane.LaneEnv. env is left as it was.
func Adapter(env []string, set ...string) []string {
	out := make([]string, 0, len(env)+len(set))
	for _, e := range env {
		if !strings.HasPrefix(e, prefix) {
			out = append(out, e)
		}
	}
	for _, s := range set {
		name, _, _ := strings.Cut(s, "=")
		kept := out[:0]
		for _, e := range out {
			if k, _, _ := strings.Cut(e, "="); k != name {
				kept = append(kept, e)
			}
		}
		out = append(kept, s)
	}
	return out
}
