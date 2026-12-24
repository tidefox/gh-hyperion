package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// skewAdapter is an adapter from a newer hyp: it names a key this binary does not know.
const skewAdapter = goodAdapter + "\n[review]\nfuture_key = \"x\"\n"

// The foreman's skew check rests on `hyp adapter check` telling an adapter this hyp cannot
// read (exit 1, the reasons on standard output) from a missing one (exit 2).
func TestAdapterCheckSaysUnknownKeyWithExitOne(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(skewAdapter), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errb := hyp("adapter", "check", "-C", root)
	if code != 1 || !strings.Contains(out, "unknown key") || !strings.Contains(out, "future_key") {
		t.Fatalf("adapter check with an unknown key: code %d, out %q, err %q", code, out, errb)
	}
}

// A lane's verify hook that cannot load the adapter because it is newer than this hyp says so,
// and it is not the lane's fault: no verify_failed entry (which counts toward the lane's
// tries), no failure entry, and the verify command never runs.
func TestHookVerifyOnNewerAdapterIsNotTheLanesFault(t *testing.T) {
	wt, jr := hookLane(t)
	rec, err := lanerec.ReadState(jr, "acme-widgets", "PVTI_h1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rec.Root, ".hyperion.toml"), []byte(skewAdapter), 0o644); err != nil {
		t.Fatal(err)
	}
	var ran []string
	old := verifyRunner
	t.Cleanup(func() { verifyRunner = old })
	verifyRunner = func(_ context.Context, dir, command string, _ time.Duration) (string, int, bool) {
		ran = append(ran, command)
		return "", 0, false
	}
	stop := hookJSON(map[string]any{"cwd": wt, "session_id": "s1", "hook_event_name": "Stop"})
	// Three stops: more than the two tries a failing verify allows.
	for i := 0; i < 3; i++ {
		code, out, _ := runHook("verify", stop)
		var ans map[string]any
		if err := json.Unmarshal([]byte(out), &ans); err != nil || code != 0 {
			t.Fatalf("stop %d: code %d, out %q, %v", i, code, out, err)
		}
		msg, _ := ans["systemMessage"].(string)
		if ans["decision"] != nil || !strings.Contains(msg, "the adapter on main is newer than this hyp, rebuild it") || !strings.Contains(msg, "future_key") {
			t.Fatalf("stop %d: %q", i, out)
		}
		if strings.Contains(msg, "failed") {
			t.Errorf("stop %d blames the lane: %q", i, msg)
		}
	}
	if len(ran) != 0 {
		t.Errorf("verify ran against an adapter that did not load: %v", ran)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_h1")
	for _, e := range es {
		if e.Kind == lanerec.KindVerifyFailed || e.Kind == lanerec.KindFailure {
			t.Errorf("a skewed adapter was counted against the lane: %+v", e)
		}
	}
}

// With the adapter readable again, the same lane verifies as before and starts with all its
// tries.
func TestHookVerifyAfterRebuildCountsTriesFromZero(t *testing.T) {
	wt, jr := hookLane(t)
	rec, _ := lanerec.ReadState(jr, "acme-widgets", "PVTI_h1")
	path := filepath.Join(rec.Root, ".hyperion.toml")
	os.WriteFile(path, []byte(skewAdapter), 0o644)
	stop := hookJSON(map[string]any{"cwd": wt, "session_id": "s1", "hook_event_name": "Stop"})
	runHook("verify", stop)
	runHook("verify", stop)
	os.WriteFile(path, []byte(goodAdapter), 0o644)
	old := verifyRunner
	t.Cleanup(func() { verifyRunner = old })
	verifyRunner = func(_ context.Context, dir, command string, _ time.Duration) (string, int, bool) {
		return "FAIL", 1, false
	}
	_, out, _ := runHook("verify", stop)
	var ans map[string]any
	if err := json.Unmarshal([]byte(out), &ans); err != nil || ans["decision"] != "block" {
		t.Fatalf("first real failure must block for a retry, not end the lane: %q (%v)", out, err)
	}
}
