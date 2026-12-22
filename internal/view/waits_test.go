package view

import (
	"reflect"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
)

func TestWaitsOnNamesWhatIsNotDone(t *testing.T) {
	root := t.TempDir()
	jr, err := journal.New(root)
	if err != nil {
		t.Fatal(err)
	}
	issue := func(id string, n int, status string) board.Item {
		return board.Item{ID: id, Repo: "acme/acme-widgets", Number: n, Status: status}
	}
	items := []board.Item{
		{ID: "PVTI_a", Status: board.Ready, Body: "```hyperion\ndepends_on = [\"PVTI_done\", \"PVTI_b\", \"PVTI_draft\", \"PVTI_gone\"]\n```\n"},
		issue("PVTI_b", 41, board.InProgress),
		issue("PVTI_done", 40, board.Done),
		{ID: "PVTI_draft", Status: board.Inbox},
	}
	if err := foreman.WriteSnapshot(jr, foreman.BuildSnapshot("acme-widgets", fixtureNow, items, nil, nil)); err != nil {
		t.Fatal(err)
	}
	v := build(t, Options{Root: root, Project: "acme-widgets", Now: fixtureNow})
	// PVTI_gone is off the board: the foreman's pick does not wait for it.
	if got, want := factsItem(t, v, "PVTI_a").WaitsOn, []string{"#41", "PVTI_draft"}; !reflect.DeepEqual(got, want) {
		t.Errorf("waits on %q, want %q", got, want)
	}
	if got := factsItem(t, v, "PVTI_b").WaitsOn; got != nil {
		t.Errorf("an item with no contract waits on %q", got)
	}
}
