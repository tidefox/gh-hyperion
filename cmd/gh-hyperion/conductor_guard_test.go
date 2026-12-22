package main

import (
	"bytes"
	"strings"
	"testing"
)

// The hook the conversation's launch settings name: it denies what is not a named hyp read,
// and exits 2, which blocks the call, when it cannot judge it.
func TestHookConductorGuard(t *testing.T) {
	run := func(stdin string, args ...string) (int, string) {
		var out, errb bytes.Buffer
		code := hookCmd(append([]string{"conductor-guard"}, args...), strings.NewReader(stdin), &out, &errb)
		return code, out.String()
	}
	const hyp = "/opt/acme/bin/hyp"
	call := func(command string) string {
		return `{"tool_name":"Bash","tool_input":{"command":"` + command + `"}}`
	}
	if code, out := run(call(hyp+" board list"), "--hyp", hyp); code != 0 || out != "" {
		t.Errorf("a read: %d %q", code, out)
	}
	if code, out := run(call(hyp+" board apply --yes set.json"), "--hyp", hyp); code != 0 || !strings.Contains(out, `"deny"`) {
		t.Errorf("an apply with --yes: %d %q", code, out)
	}
	for _, c := range []struct {
		stdin string
		args  []string
	}{
		{"not json", []string{"--hyp", hyp}},
		{"{}", []string{"--hyp", hyp}},
		{call("ls"), nil},
	} {
		if code, _ := run(c.stdin, c.args...); code != 2 {
			t.Errorf("%q %v: exit %d, want 2", c.stdin, c.args, code)
		}
	}
}
