package lane_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/tui"
	"github.com/tidefox/gh-hyperion/internal/view"
)

const (
	trimProject = "acme-widgets"
	trimItem    = "PVTI_a"

	// A partial message that holds the words the readers look for.
	trimPartial = `{"type":"stream_event","event":{"type":"message_start","message":{"role":"assistant","content":[]}},"result":"hyperion"}` + "\n"
	trimTurn    = `{"type":"hyperion","subtype":"turn","wake":"claim"}` + "\n"
	// No timestamp: the file's modification time dates its context.
	trimSay  = `{"type":"assistant","message":{"model":"m1","content":[{"type":"text","text":"see {\"type\":\"stream_event\"}"}],"usage":{"input_tokens":7}}}` + "\n"
	trimCall = `{"type":"assistant","timestamp":"2026-12-20T10:00:00Z","message":{"model":"m1","content":[{"type":"thinking"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"git commit -m x"}}]}}` + "\n"
	// A half-written last line with no newline stays as it is.
	trimEnd = `{"type":"user","timestamp":"2026-12-20T10:01:00Z","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}` + "\n" +
		`{"type":"result","duration_ms":60000,"modelUsage":{"m1":{"contextWindow":200000}}}` + "\n" + `{"type":"res`
)

func trimState(t *testing.T) (*journal.Journal, string) {
	t.Helper()
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path, err := jr.File(trimProject, trimItem, lane.StreamExt)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"claim", "headless_turn", "headless_usage", "close"} {
		if _, err := jr.Append(trimProject, trimItem, kind, nil); err != nil {
			t.Fatal(err)
		}
	}
	items := []board.Item{{ID: trimItem, Title: "a", Status: board.Done}}
	if err := foreman.WriteSnapshot(jr, foreman.BuildSnapshot(trimProject, time.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC), items, nil, nil)); err != nil {
		t.Fatal(err)
	}
	return jr, path
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func conversation(t *testing.T, l *tui.LaneLog) []tui.LaneBlock {
	t.Helper()
	o, err := l.Poll()
	if err != nil {
		t.Fatal(err)
	}
	return o.Blocks
}

func TestTrimStreamKeepsTheConversationAndTelemetry(t *testing.T) {
	jr, path := trimState(t)
	whole := trimTurn + trimPartial + trimSay + trimPartial + trimCall + trimPartial + trimEnd
	write(t, path, whole)
	mod := time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC)
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
	read := func() ([]tui.LaneBlock, view.View) {
		l, err := tui.NewLaneLog(jr.Root, trimProject, trimItem)
		if err != nil {
			t.Fatal(err)
		}
		v, err := view.Build(view.Options{Root: jr.Root, Project: trimProject, Now: mod.Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		return conversation(t, l), v
	}
	blocks, v := read()
	if len(blocks) == 0 || !slices.ContainsFunc(v.Columns, func(c view.Column) bool {
		return slices.ContainsFunc(c.Items, func(i view.Item) bool { return i.Telemetry != nil && i.Telemetry.Context == 7 })
	}) {
		t.Fatalf("the fixture shows nothing to compare: %v, %+v", blocks, v)
	}

	if err := lane.TrimStream(jr, trimProject, trimItem); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := trimTurn + trimSay + trimCall + trimEnd; string(got) != want {
		t.Errorf("stream:\n%s\nwant:\n%s", got, want)
	}
	blocksAfter, vAfter := read()
	if !reflect.DeepEqual(blocks, blocksAfter) {
		t.Errorf("conversation:\n%+v\nwant:\n%+v", blocksAfter, blocks)
	}
	if !reflect.DeepEqual(v, vAfter) {
		t.Errorf("view:\n%+v\nwant:\n%+v", vAfter, v)
	}
	if left, _ := filepath.Glob(path + ".*"); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// A viewer that read part of the stream before the rewrite must not go on from its old offset,
// which is now another place in the file.
func TestAViewerReadsATrimmedStreamFromItsStart(t *testing.T) {
	jr, path := trimState(t)
	start := trimTurn + trimSay
	write(t, path, start)
	l, err := tui.NewLaneLog(jr.Root, trimProject, trimItem)
	if err != nil {
		t.Fatal(err)
	}
	conversation(t, l)
	// What is left after the trim is longer than what was read.
	write(t, path, start+trimPartial+strings.Repeat(trimSay, 3)+trimCall+trimEnd)
	if err := lane.TrimStream(jr, trimProject, trimItem); err != nil {
		t.Fatal(err)
	}
	fresh, err := tui.NewLaneLog(jr.Root, trimProject, trimItem)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := conversation(t, l), conversation(t, fresh); !reflect.DeepEqual(got, want) {
		t.Errorf("conversation:\n%+v\nwant:\n%+v", got, want)
	}
}

func TestTrimStreamLeavesTheFileOnAFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes in a read-only directory")
	}
	jr, path := trimState(t)
	whole := trimTurn + trimPartial + trimSay
	write(t, path, whole)
	// The lock file must exist, so that the temporary file is what fails.
	write(t, strings.TrimSuffix(path, lane.StreamExt)+".turn", "")
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if err := lane.TrimStream(jr, trimProject, trimItem); err == nil {
		t.Error("no error")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != whole {
		t.Errorf("stream = %q, %v", got, err)
	}
}
