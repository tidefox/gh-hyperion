package main

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func serveRunner(t *testing.T, h *hook.Handlers) {
	t.Helper()
	path, stop, err := hook.Serve(context.Background(), *h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	t.Setenv(hook.SocketEnv, path)
}

// A hook that asks the runner needs no state directory, and the verdict is the exit status
// the runner saw.
func TestHooksAskTheRunner(t *testing.T) {
	wt, jr := hookLane(t)
	rec, err := lanerec.ReadState(jr, "acme-widgets", "PVTI_h1")
	if err != nil {
		t.Fatal(err)
	}
	// The runner's verify runs its own command: here one that the environment decides.
	rec.Root = t.TempDir()
	writeFile(t, filepath.Join(rec.Root, ".hyperion.toml"), strings.Replace(goodAdapter, `"make verify"`, `"exit $CODE"`, 1))
	serveRunner(t, runnerHandlers(jr, rec, func(ctx context.Context, dir, command string, timeout time.Duration) (string, int, bool) {
		return hook.ShellEnv(ctx, dir, command, []string{"CODE=3"}, timeout)
	}, io.Discard))
	// The hook's own view has no record at all.
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	in := hookJSON(map[string]any{"cwd": wt, "session_id": "s1", "hook_event_name": "PostToolUse", "tool_name": "Bash"})
	if code, out, errb := runHook("heartbeat", in); code != 0 || out != "" || errb != "" {
		t.Fatalf("heartbeat: %d %q %q", code, out, errb)
	}
	if b, err := hook.ReadBeat(jr, rec.Project, rec.Item); err != nil || b.Tool != "Bash" || time.Since(b.Time) > time.Minute {
		t.Errorf("beat = %+v, %v", b, err)
	}
	code, out, errb := runHook("verify", hookJSON(map[string]any{"cwd": wt, "session_id": "s1", "hook_event_name": "Stop"}))
	if code != 0 || !strings.Contains(out, `"block"`) || !strings.Contains(errb, hook.VerifyMark) {
		t.Fatalf("verify: %d %q %q", code, out, errb)
	}
	es, _ := jr.Read(rec.Project, rec.Item)
	if len(es) != 1 || es[0].Kind != lanerec.KindVerifyFailed || es[0].Fields["exit"] != float64(3) {
		t.Errorf("journal = %+v", es)
	}
}

func TestHookVerifyWithNoRunnerWritesNoVerdict(t *testing.T) {
	wt, jr := hookLane(t)
	t.Setenv(hook.SocketEnv, filepath.Join(t.TempDir(), "none"))
	code, out, _ := runHook("verify", hookJSON(map[string]any{"cwd": wt, "hook_event_name": "Stop"}))
	if code != 0 || !strings.Contains(out, "verify did not run") {
		t.Fatalf("code %d, out %q", code, out)
	}
	if es, _ := jr.Read("acme-widgets", "PVTI_h1"); len(es) != 0 {
		t.Errorf("journal = %+v", es)
	}
}

func TestLaneReportAsksTheRunner(t *testing.T) {
	s, gh, sub, jr := foremanEnv(t)
	recordReportLane(t, jr, sub)
	jr.Append("acme-widgets", "PVTI_claim0102", "claim", nil)
	rec, err := lanerec.ReadState(jr, "acme-widgets", "PVTI_claim0102")
	if err != nil {
		t.Fatal(err)
	}
	serveRunner(t, runnerHandlers(jr, rec, nil, io.Discard))

	// -C names no lane: the runner's lane is the one reported.
	code, out, errb := hyp("lane", "report", "-C", t.TempDir(), "the task is unclear")
	if code != 0 || !strings.Contains(out, "PVTI_claim0102 moved to Needs you") {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	if set, _ := s.Last("SetStatus"); set.Vars["item"] != "PVTI_claim0102" {
		t.Errorf("SetStatus %v", set.Vars)
	}
	if len(gh.comments) != 1 {
		t.Errorf("comments %q", gh.comments)
	}
}
