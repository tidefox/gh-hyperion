package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const tailItem = "PVTI_tail1"

// tailEnv is a project with a lane of the given runner for tailItem.
func tailEnv(t *testing.T, runner string) *claimEnv {
	t.Helper()
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	rec := lanerec.Info{Project: "acme-widgets", Item: tailItem, Ref: "acme/widgets#77", Harness: "claude", Runner: runner, Worktree: t.TempDir()}
	if err := lanerec.WriteState(e.jr, rec); err != nil {
		t.Fatal(err)
	}
	if _, err := e.jr.Append("acme-widgets", tailItem, "claim", nil); err != nil {
		t.Fatal(err)
	}
	return e
}

func tailStream(t *testing.T, e *claimEnv, lines ...string) {
	t.Helper()
	p, err := e.jr.File("acme-widgets", tailItem, lane.StreamExt)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		t.Fatal(err)
	}
}

const (
	streamLineText   = `{"type":"assistant","message":{"content":[{"type":"text","text":"## Plan\nread **it**"}]}}`
	streamLineCall   = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test ./..."}}]}}`
	streamLineAnswer = `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`
	streamLineEnd    = `{"type":"result","stop_reason":"end_turn"}`
)

func TestLaneTailPrintsTheStreamAsPlainText(t *testing.T) {
	e := tailEnv(t, lanerec.RunnerHeadless)
	tailStream(t, e, streamLineText, streamLineCall, streamLineAnswer, streamLineEnd)
	for _, ref := range []string{tailItem, "acme/widgets#77", "#77", "77"} {
		code, out, errb := hyp("lane", "tail", "-C", e.root, ref)
		if code != 0 {
			t.Fatalf("%s: code %d, stderr %q", ref, code, errb)
		}
		want := "## Plan\nread **it**\n> Bash go test ./... [ok]\n+-- turn ended: end_turn\n+--\n"
		if out != want {
			t.Errorf("%s: printed %q, want %q", ref, out, want)
		}
	}
}

func TestLaneTailOfAPaneLaneSaysItHasNoStream(t *testing.T) {
	e := tailEnv(t, "")
	code, out, errb := hyp("lane", "tail", "-C", e.root, tailItem)
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	for _, want := range []string{"no stream", " claim\n", "no heartbeat yet"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
}

func TestLaneTailFindsAnItemByTheSnapshot(t *testing.T) {
	e := tailEnv(t, "")
	if err := lanerec.RemoveState(e.jr, "acme-widgets", tailItem); err != nil {
		t.Fatal(err)
	}
	s := foreman.Snapshot{Version: foreman.SnapshotVersion, Project: "acme-widgets", Taken: time.Now(),
		Items: []foreman.SnapshotItem{{ID: tailItem, Ref: "acme/widgets#77"}}}
	if err := foreman.WriteSnapshot(e.jr, s); err != nil {
		t.Fatal(err)
	}
	if code, out, errb := hyp("lane", "tail", "-C", e.root, "#77"); code != 0 || !strings.Contains(out, "claim") {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
	}
}

func TestLaneTailRefuses(t *testing.T) {
	e := tailEnv(t, "")
	if code, _, errb := hyp("lane", "tail", "-C", e.root, "#7"); code != 1 || !strings.Contains(errb, "no lane") {
		t.Errorf("unknown item: code %d, stderr %q", code, errb)
	}
	if code, _, _ := hyp("lane", "tail", "-C", e.root); code != 2 {
		t.Errorf("no item: code %d", code)
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestLaneTailFollows(t *testing.T) {
	e := tailEnv(t, lanerec.RunnerHeadless)
	tailStream(t, e, streamLineText, streamLineCall)
	ctx, cancel := context.WithCancel(context.Background())
	var out lockedBuffer
	done := make(chan error, 1)
	go func() { done <- doLaneTail(ctx, e.root, tailItem, true, time.Millisecond, &out) }()
	wait := func(want string) {
		t.Helper()
		for range 2000 {
			if strings.Contains(out.String(), want) {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("never printed %q:\n%s", want, out.String())
	}
	wait("read **it**")
	if strings.Contains(out.String(), "go test") {
		t.Errorf("printed a call before its result:\n%s", out.String())
	}
	tailStream(t, e, streamLineAnswer, streamLineEnd)
	wait("turn ended")
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, once := range []string{"read **it**", "> Bash go test ./... [ok]", "turn ended"} {
		if n := strings.Count(out.String(), once); n != 1 {
			t.Errorf("%q printed %d times:\n%s", once, n, out.String())
		}
	}
}
