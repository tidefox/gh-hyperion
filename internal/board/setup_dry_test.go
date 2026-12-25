package board_test

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

func setupWith(t *testing.T, s *boardtest.Server, o board.SetupOptions) *board.Report {
	t.Helper()
	rep, err := board.SetupWith(context.Background(), board.Config{Board: acme, Token: boardtest.Token, API: s.URL}, o)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// A dry run reports what a real run reports, on each kind of write, and only reads.
func TestSetupDryRunReportsTheSameAndWritesNothing(t *testing.T) {
	for _, project := range []string{"project-new.json", "project-no-status.json", "project-extra-status.json"} {
		server := func() *boardtest.Server {
			return boardtest.New(t).On("Project", project).On("StatusUse", "setup-items-unused.json").
				On("UpdateField", "setup-update-field.json").On("CreateField", "setup-create-field.json")
		}
		want := setupWith(t, server(), board.SetupOptions{})
		s := server()
		got := setupWith(t, s, board.SetupOptions{DryRun: true})
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: dry run = %+v, real run = %+v", project, got, want)
		}
		for _, op := range s.Ops() {
			if op != "Project" && op != "StatusUse" {
				t.Errorf("%s: a dry run sent %s", project, op)
			}
		}
	}
}

// Keeping means the write that renames and adds still names the unused option by its ID: one
// left out of the list is removed by GitHub.
func TestSetupKeepUnusedSendsTheUnusedOption(t *testing.T) {
	s := boardtest.New(t).On("Project", "project-new.json").On("StatusUse", "setup-items.json").
		On("UpdateField", "setup-update-field.json").On("CreateField", "setup-create-field.json")
	rep := setupWith(t, s, board.SetupOptions{KeepUnused: true})
	if !slices.Contains(rep.Notes, `Status: kept unused option "Todo"`) {
		t.Errorf("notes = %q", rep.Notes)
	}
	if slices.Contains(rep.Changes, `Status: removed unused option "Todo"`) {
		t.Errorf("changes = %q", rep.Changes)
	}
	req, ok := s.Last("UpdateField")
	if !ok || !slices.ContainsFunc(opts(t, req), func(o map[string]any) bool { return o["name"] == "Todo" && o["id"] != nil }) {
		t.Errorf("the unused option was not sent with its ID: %v", req.Vars)
	}
}
