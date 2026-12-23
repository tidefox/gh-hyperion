package view

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/hook"
)

// StopHook is what a stream says of one Stop hook.
type StopHook struct {
	ID             string
	Started, Ended time.Time // Ended is zero while it runs
	Passed         bool
	Said           string // why the turn may not end, or what the hook warns of

	ours bool // it is `hyp hook verify`
}

// StopHooks are the Stop hooks of the latest end of a turn. The harness runs all it is given side
// by side, the operator's own among them, and names none of them in the stream.
type StopHooks struct {
	hooks []StopHook
	spoke bool
}

// Spoke says that the model went on: a hook that starts now is of another end of a turn.
func (h *StopHooks) Spoke() { h.spoke = true }

// Begins says whether a hook that starts now is the first of its end of a turn.
func (h *StopHooks) Begins(id string) bool {
	return len(h.hooks) == 0 || h.spoke || slices.ContainsFunc(h.hooks, func(one StopHook) bool { return one.ID == id })
}

// Start adds a hook that has started, forgetting those of an earlier end.
func (h *StopHooks) Start(id string, at time.Time) {
	if h.Begins(id) {
		*h = StopHooks{}
	}
	h.hooks = append(h.hooks, StopHook{ID: id, Started: at})
}

// End takes a hook's answer. The verify hook signs its own on standard error (hook.VerifyMark).
func (h *StopHooks) End(id string, at time.Time, exit int, output, stderr string) {
	for i := range h.hooks {
		one := &h.hooks[i]
		if one.ID != id {
			continue
		}
		one.Ended, one.ours = at, strings.Contains(output+stderr, hook.VerifyMark)
		one.Said = strings.TrimSpace(strings.ReplaceAll(output, hook.VerifyMark, ""))
		one.Passed = exit == 0 && one.Said == ""
		var said struct{ Reason, SystemMessage string }
		if json.Unmarshal([]byte(one.Said), &said) == nil {
			one.Said = said.Reason
			if one.Said == "" {
				one.Said = said.SystemMessage
			}
		}
	}
}

// Verify is the full verify among the hooks. Every lane has its hook, so it runs while one that
// may be it does, and one hook alone is it. ok is false when none has started, and when all have
// ended and none can be told to be it.
func (h *StopHooks) Verify() (v StopHook, ok bool) {
	for _, one := range h.hooks {
		if one.ours {
			return one, true
		}
	}
	for _, one := range h.hooks {
		if one.Ended.IsZero() {
			return one, true
		}
	}
	if len(h.hooks) == 1 {
		return h.hooks[0], true
	}
	return StopHook{}, false
}
