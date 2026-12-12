// Package hook is what `hyp hook <event>` does inside a lane: the three hooks a harness
// calls (docs/plan.md, "Agents never wait" and "Verification before CI").
//
// A harness runs them with its own JSON on standard input and reads their answer from
// standard output, in Claude Code's hook contract: PreToolUse answers with a permission
// decision, Stop with a block decision. The hooks run in the lane, which holds no GitHub
// credential, so nothing here may reach the board or the App; a test keeps those packages
// out of the imports.
package hook

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// maxInput bounds what a hook reads: a harness sends the tool's whole input, which can hold a
// file's content.
const maxInput = 8 << 20

// Input is the part of a harness's hook JSON the hooks read. Fields a harness leaves out are
// empty.
type Input struct {
	SessionID        string          `json:"session_id"`
	Cwd              string          `json:"cwd"`
	Event            string          `json:"hook_event_name"`
	ToolName         string          `json:"tool_name"`
	ToolInput        json.RawMessage `json:"tool_input"`
	StopHookActive   bool            `json:"stop_hook_active"`
	Message          string          `json:"message"`           // a Notification's text
	NotificationType string          `json:"notification_type"` // permission_prompt, idle_prompt, ...
}

// ReadInput reads a hook's JSON from r.
func ReadInput(r io.Reader) (Input, error) {
	var in Input
	data, err := io.ReadAll(io.LimitReader(r, maxInput+1))
	if err != nil {
		return in, err
	}
	if len(data) > maxInput {
		return in, errors.New("hook input is too large")
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return in, fmt.Errorf("hook input is not JSON: %w", err)
	}
	return in, nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}
