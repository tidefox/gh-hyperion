//go:build unix

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
)

func TestCanClaimStopsWhileARefusalIsRecorded(t *testing.T) {
	root := newClaimRunEnv(t, headlessAdapter, noLanes).root
	jr, err := journal.New("")
	if err != nil {
		t.Fatal(err)
	}
	rec := foreman.ContextRefusal{
		Kind:      foreman.ContextProvenance,
		Reason:    "agent-context file AGENTS.md at commit " + unreviewedCommit + " is not trusted",
		CheckedAt: time.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC),
	}
	if err := foreman.SaveContextRefusal(jr, "acme-widgets", rec); err != nil {
		t.Fatal(err)
	}

	for _, extra := range [][]string{nil, {"--running", "0"}} {
		args := append([]string{"foreman", "can-claim", "-C", root}, extra...)
		code, out, errb := hyp(args...)
		if code != 0 || !strings.HasPrefix(out, "stop: ") {
			t.Fatalf("%v: code %d, out %q, err %q", args, code, out, errb)
		}
		for _, want := range []string{"AGENTS.md", unreviewedCommit, "a code owner other than its author approved"} {
			if !strings.Contains(out, want) {
				t.Errorf("%v lacks %q: %q", args, want, out)
			}
		}
		code, out, errb = hyp(append(args, "--json")...)
		var d claimGateDecision
		if err := json.Unmarshal([]byte(out), &d); code != 0 || err != nil {
			t.Fatalf("%v --json: code %d, %v, out %q, err %q", args, code, err, out, errb)
		}
		if d.Allow || d.StoppedBy != "agent_context" || d.Context == nil || d.Context.Reason != rec.Reason {
			t.Errorf("%v --json: %+v", args, d)
		}
	}

	// A pause is still the reason given.
	if _, err := foreman.SetPause(jr, "acme-widgets", "lunch", clock()); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := hyp("foreman", "can-claim", "-C", root); !strings.HasPrefix(out, "stop: paused") {
		t.Errorf("with a pause: %q", out)
	}
	if code, _, errb := hyp("foreman", "resume", "-C", root); code != 0 {
		t.Fatal(errb)
	}

	if err := foreman.ClearContextRefusal(jr, "acme-widgets"); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := hyp("foreman", "can-claim", "-C", root, "--running", "0"); !strings.HasPrefix(out, "allow") {
		t.Errorf("after a pass: %q", out)
	}

	// One that cannot be read is not taken for none.
	bad := filepath.Join(jr.Root, "acme-widgets", foreman.ForemanItem+".context")
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"foreman", "can-claim", "-C", root}, {"foreman", "can-claim", "-C", root, "--json"}} {
		code, out, errb := hyp(args...)
		if code != 1 || out != "" || !strings.Contains(errb, "agent-context refusal") {
			t.Errorf("%v: code %d, out %q, err %q", args, code, out, errb)
		}
	}
}
