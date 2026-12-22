package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/hook"
)

// No foreman wakes the operator's conversation, so a refusal must not tell it to end its turn.
func TestConductorRefusalDoesNotEndTheTurn(t *testing.T) {
	const hyp = "/opt/acme/bin/hyp"
	var out, errb bytes.Buffer
	in := `{"tool_name":"Bash","tool_input":{"command":"ls"}}`
	if code := hookCmd([]string{"conductor-guard", "--hyp", hyp}, strings.NewReader(in), &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	var answer struct {
		Output struct {
			Event    string `json:"hookEventName"`
			Decision string `json:"permissionDecision"`
			Reason   string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	o := answer.Output
	if o.Event != "PreToolUse" || o.Decision != "deny" {
		t.Errorf("not a refusal: %+v", o)
	}
	if strings.Contains(o.Reason, hook.NoWaitMessage) || !strings.HasPrefix(o.Reason, "this conversation can only read and propose") {
		t.Errorf("reason: %q", o.Reason)
	}
}
