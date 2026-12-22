package view

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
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

const factsResult = `{"type":"result","total_cost_usd":0.25,"usage":{"input_tokens":10,"cache_creation_input_tokens":20,"cache_read_input_tokens":30,"output_tokens":40}}` + "\n"

func TestBuildItemCarriesContractProofAndUsage(t *testing.T) {
	root, _ := factsState(t)
	writeStream(t, root, factsResult+"not json\n"+`{"type":"assistant","message":{"content":[]}}`+"\n"+factsResult+`{"type":"result","total_`)
	v := build(t, Options{Root: root, Project: "acme-widgets", Now: fixtureNow})
	if len(v.Problems) != 0 {
		t.Fatalf("problems: %v", v.Problems)
	}
	a := factsItem(t, v, "PVTI_a")
	want := &foreman.SnapshotContract{Acceptance: []string{"one row per widget"}, Paths: []string{"internal/export"}, DoneWhen: "tests pass"}
	if !reflect.DeepEqual(a.Contract, want) {
		t.Errorf("contract = %+v", a.Contract)
	}
	if want := []string{"hyperion: proof: first", "hyperion: proof: second"}; !reflect.DeepEqual(a.Proof, want) {
		t.Errorf("proof = %q", a.Proof)
	}
	if want := (&Usage{Input: 20, CacheWrite: 40, CacheRead: 60, Output: 80, CostUSD: 0.5}); !reflect.DeepEqual(a.Usage, want) {
		t.Errorf("usage = %+v", a.Usage)
	}
	for _, id := range []string{"PVTI_b", "PVTI_c"} {
		if it := factsItem(t, v, id); it.Contract != nil || it.Proof != nil || it.Usage != nil {
			t.Errorf("%s has facts nobody knows: %+v", id, it)
		}
	}
}

func TestReloadSeesNewUsage(t *testing.T) {
	root, _ := factsState(t)
	writeStream(t, root, factsResult)
	l := NewLoader(Options{Root: root, Project: "acme-widgets", Now: fixtureNow})
	for i, want := range []float64{0.25, 0.5} {
		if i > 0 {
			writeStream(t, root, factsResult)
		}
		v, _, err := l.Reload()
		if err != nil {
			t.Fatal(err)
		}
		if u := factsItem(t, v, "PVTI_a").Usage; u == nil || u.CostUSD != want {
			t.Errorf("reload %d: usage = %+v, want cost %v", i, u, want)
		}
	}
}

func TestBuildLoadsASnapshotWithNoContract(t *testing.T) {
	v := build(t, options(t, stateDir(t)))
	if len(v.Problems) != 0 || v.Snapshot.Taken.Equal(time.Time{}) {
		t.Fatalf("old snapshot did not load: %v", v.Problems)
	}
	if it := factsItem(t, v, "PVTI_v4"); it.Contract != nil || it.Usage != nil {
		t.Errorf("facts from nowhere: %+v", it)
	}
}
