package view

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

const factsBody = "Words.\n\n```hyperion\nacceptance = [\"one row per widget\"]\npaths = [\"internal/export/\"]\ndone_when = \"tests pass\"\n```\n"

func factsItem(t *testing.T, v View, id string) Item {
	t.Helper()
	for _, c := range v.Columns {
		for _, it := range c.Items {
			if it.ID == id {
				return it
			}
		}
	}
	t.Fatalf("no item %s", id)
	return Item{}
}

func factsState(t *testing.T) (string, *journal.Journal) {
	t.Helper()
	root := t.TempDir()
	jr, err := journal.New(root)
	if err != nil {
		t.Fatal(err)
	}
	items := []board.Item{
		{ID: "PVTI_a", Title: "a", Status: board.InReview, Lane: "1", Body: factsBody},
		{ID: "PVTI_b", Title: "b", Status: board.Ready, Body: "no block"},
		{ID: "PVTI_c", Title: "c", Status: board.Ready, Body: "```hyperion\nnot toml\n```\n"},
	}
	for _, e := range []struct {
		kind   string
		fields map[string]any
	}{
		{"claim", nil},
		{"review_requested", map[string]any{"proof": "hyperion: proof: old run"}},
		{"claim", nil},
		{"review_requested", map[string]any{"proof": "hyperion: proof: first"}},
		{"review_requested", map[string]any{"proof": "hyperion: proof: first"}},
		{"review_requested", map[string]any{"proof": "hyperion: proof: second"}},
	} {
		if _, err := jr.Append("acme-widgets", "PVTI_a", e.kind, e.fields); err != nil {
			t.Fatal(err)
		}
	}
	if err := foreman.WriteSnapshot(jr, foreman.BuildSnapshot("acme-widgets", fixtureNow, items, nil, nil)); err != nil {
		t.Fatal(err)
	}
	return root, jr
}

func writeStream(t *testing.T, root, text string) {
	t.Helper()
	p := filepath.Join(root, "acme-widgets", "PVTI_a.stream.jsonl")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// factsTurn appends one headless turn to PVTI_a's journal and stream.
func factsTurn(t *testing.T, root string, jr *journal.Journal, wake string, cost float64, lines ...string) {
	t.Helper()
	for _, e := range []struct {
		kind   string
		fields map[string]any
	}{
		{"headless_turn", nil},
		{"headless_usage", map[string]any{"input": 10, "cache_write": 20, "cache_read": 30, "output": 40, "cost_usd": cost}},
	} {
		if _, err := jr.Append("acme-widgets", "PVTI_a", e.kind, e.fields); err != nil {
			t.Fatal(err)
		}
	}
	writeStream(t, root, `{"type":"hyperion","subtype":"turn","wake":"`+wake+`"}`+"\n"+strings.Join(lines, "\n")+"\n")
}

const factsResult = `{"type":"result","duration_ms":60000,"total_cost_usd":9,"modelUsage":{"m1":{"contextWindow":200000}}}`

func factsMessage(at, parent string, input int) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":"%s","parent_tool_use_id":%s,"message":{"model":"m1","content":[{"type":"tool_use","id":"t"}],"usage":{"input_tokens":%d}}}`, at, parent, input)
}

func TestBuildItemCarriesContractProofAndTelemetry(t *testing.T) {
	root, jr := factsState(t)
	for _, e := range []struct {
		kind   string
		fields map[string]any
	}{
		{"claim", map[string]any{"model": "sonnet", "effort": "high", "worktree": "/wt"}},
		{"review_requested", map[string]any{"proof": "hyperion: proof: third"}},
		{"wake", nil},
		{"permission_denied", nil},
	} {
		if _, err := jr.Append("acme-widgets", "PVTI_a", e.kind, e.fields); err != nil {
			t.Fatal(err)
		}
	}
	// An earlier run's lines, which the next claim's turn leaves behind.
	writeStream(t, root, `{"type":"user","tool_use_result":{"filePath":"/wt/old.go","structuredPatch":[{"lines":["+x"]}]}}`+"\n")
	factsTurn(t, root, jr, "claim", 0.25,
		factsMessage("2026-12-20T10:00:00Z", "null", 1000),
		`{"type":"user","tool_use_result":{"type":"update","filePath":"/wt/a.go","structuredPatch":[{"lines":[" c","-old","+new","+more"]}]}}`,
		`{"type":"user","tool_use_result":{"type":"create","filePath":"/wt/b.go","content":"1\n2\n3\n4\n5\n","structuredPatch":[]}}`,
		`{"type":"user","tool_use_result":"Error: refused"}`,
		factsResult)
	// A subagent's message is a call, but its context is not the lane's.
	factsTurn(t, root, jr, "verify", 0.5, factsMessage("2026-12-20T10:05:00Z", `"t9"`, 5), "not json", factsResult, `{"type":"result","total_`)

	v := build(t, Options{Root: root, Project: "acme-widgets", Now: fixtureNow})
	if len(v.Problems) != 0 {
		t.Fatalf("problems: %v", v.Problems)
	}
	a := factsItem(t, v, "PVTI_a")
	want := &foreman.SnapshotContract{Acceptance: []string{"one row per widget"}, Paths: []string{"internal/export"}, DoneWhen: "tests pass"}
	if !reflect.DeepEqual(a.Contract, want) {
		t.Errorf("contract = %+v", a.Contract)
	}
	if want := []string{"hyperion: proof: third"}; !reflect.DeepEqual(a.Proof, want) {
		t.Errorf("proof = %q", a.Proof)
	}
	r := a.Telemetry
	if r == nil {
		t.Fatal("no telemetry")
	}
	// The cost is the journal's per-turn figures, not the stream's running totals.
	if r.CostUSD != 0.75 || r.Tokens == nil || *r.Tokens != (usage.Tokens{Input: 20, CacheWrite: 40, CacheRead: 60, Output: 80}) || r.Turns != 2 || r.Measured != 2 {
		t.Errorf("cost %v, tokens %+v, turns %d/%d", r.CostUSD, r.Tokens, r.Measured, r.Turns)
	}
	if r.Model != "sonnet" || r.Effort != "high" || r.Wakes != 1 || r.Refused == nil || *r.Refused != 1 {
		t.Errorf("record: %+v", r)
	}
	if r.Context != 1000 || r.Window != 200000 || len(r.Calls) != 2 || r.Worked != 2*time.Minute {
		t.Errorf("stream: context %d of %d, %d calls, worked %s", r.Context, r.Window, len(r.Calls), r.Worked)
	}
	if want := []FileEdit{{Path: "b.go", Added: 5}, {Path: "a.go", Added: 2, Removed: 1}}; !reflect.DeepEqual(r.Files, want) {
		t.Errorf("files = %+v", r.Files)
	}
	for _, id := range []string{"PVTI_b", "PVTI_c"} {
		if it := factsItem(t, v, id); it.Contract != nil || it.Proof != nil || it.Telemetry != nil {
			t.Errorf("%s has facts nobody knows: %+v", id, it)
		}
	}
}

func TestTelemetryOfAPaneLaneMeasuresNoCost(t *testing.T) {
	root, _ := factsState(t)
	r := factsItem(t, build(t, Options{Root: root, Project: "acme-widgets", Now: fixtureNow}), "PVTI_a").Telemetry
	if r == nil || r.Tokens != nil || r.CostUSD != 0 || r.Refused != nil || r.Context != 0 || r.Files != nil {
		t.Errorf("telemetry = %+v", r)
	}
}

func TestReloadSeesANewStream(t *testing.T) {
	root, jr := factsState(t)
	factsTurn(t, root, jr, "claim", 0.25, factsResult)
	l := NewLoader(Options{Root: root, Project: "acme-widgets", Now: fixtureNow})
	for i, want := range []time.Duration{time.Minute, 2 * time.Minute} {
		if i > 0 {
			writeStream(t, root, factsResult+"\n")
		}
		v, _, err := l.Reload()
		if err != nil {
			t.Fatal(err)
		}
		if r := factsItem(t, v, "PVTI_a").Telemetry; r == nil || r.Worked != want {
			t.Errorf("reload %d: telemetry = %+v, want worked %s", i, r, want)
		}
	}
}

func TestBuildLoadsASnapshotWithNoContract(t *testing.T) {
	v := build(t, options(t, stateDir(t)))
	if len(v.Problems) != 0 || v.Snapshot.Taken.Equal(time.Time{}) {
		t.Fatalf("old snapshot did not load: %v", v.Problems)
	}
	if it := factsItem(t, v, "PVTI_v4"); it.Contract != nil || it.Telemetry != nil && (it.Telemetry.Tokens != nil || it.Telemetry.CostUSD != 0) {
		t.Errorf("facts from nowhere: %+v", it)
	}
}
