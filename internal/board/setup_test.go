package board_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

func setup(t *testing.T, s *boardtest.Server) (*board.Report, error) {
	t.Helper()
	return board.Setup(context.Background(), board.Config{Board: acme, Token: boardtest.Token, API: s.URL})
}

func opts(t *testing.T, r boardtest.Request) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, o := range r.Vars["options"].([]any) {
		out = append(out, o.(map[string]any))
	}
	return out
}

func TestSetupFixesANewProject(t *testing.T) {
	s := boardtest.New(t).On("Project", "project-new.json").On("StatusUse", "setup-items.json").
		On("UpdateField", "setup-update-field.json").On("CreateField", "setup-create-field.json")
	rep, err := setup(t, s)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges := []string{
		`Status: renamed option "In Progress" to "In progress"`,
		`Status: removed unused option "Todo"`,
		"Status: added options Inbox, Ready, In review, Needs you",
		"Lane: created (text)",
		"Priority: created (single select with P0, P1, P2, P3)",
		"Size: created (single select with XS, S, M, L, XL)",
		"Tier: created (single select with owner, auto)",
	}
	if !reflect.DeepEqual(rep.Changes, wantChanges) {
		t.Errorf("changes = %q", rep.Changes)
	}
	if len(rep.Notes) != 1 || !strings.Contains(rep.Notes[0], `kept option "Backlog"`) || !strings.Contains(rep.Notes[0], "2 items") {
		t.Errorf("notes = %q", rep.Notes)
	}
	want := []string{"Project", "StatusUse", "UpdateField", "CreateField", "CreateField", "CreateField", "CreateField"}
	if got := s.Ops(); !reflect.DeepEqual(got, want) {
		t.Fatalf("ops = %v, want %v", got, want)
	}
	// The one write to Status names every option it keeps by ID, so no item loses its value,
	// and drops only the unused one.
	req, _ := s.Last("UpdateField")
	if req.Vars["field"] != "PVTSSF_status" {
		t.Errorf("field = %v", req.Vars["field"])
	}
	var got []string
	for _, o := range opts(t, req) {
		got = append(got, o["name"].(string))
		if id, _ := o["id"].(string); id != "" && (o["name"] == "Todo") {
			t.Errorf("the unused option was sent: %v", o)
		}
	}
	if wantNames := []string{"In progress", "Backlog", "Done", "Inbox", "Ready", "In review", "Needs you"}; !reflect.DeepEqual(got, wantNames) {
		t.Errorf("options = %v, want %v", got, wantNames)
	}
	o := opts(t, req)
	if o[0]["id"] != "opt_ip" || o[0]["color"] != "YELLOW" || o[1]["id"] != "opt_backlog" || o[2]["id"] != "opt_done" || o[2]["color"] != "PURPLE" {
		t.Errorf("kept options lost their identity or color: %v", o[:3])
	}
	if _, has := o[3]["id"]; has || o[3]["color"] != "GRAY" {
		t.Errorf("a new option has an id or no color: %v", o[3])
	}
	reqs := s.Requests()
	if v := reqs[3].Vars; v["name"] != "Lane" || v["type"] != "TEXT" || v["options"] != nil || v["project"] != "PVT_kwDOacmeOrg3" {
		t.Errorf("lane vars = %v", v)
	}
	if v := reqs[5].Vars; v["name"] != "Size" || v["type"] != "SINGLE_SELECT" || len(v["options"].([]any)) != 5 {
		t.Errorf("size vars = %v", v)
	}
	if v := reqs[6].Vars; v["name"] != "Tier" || v["type"] != "SINGLE_SELECT" {
		t.Errorf("tier vars = %v", v)
	} else {
		var tierNames []string
		for _, opt := range opts(t, reqs[6]) {
			tierNames = append(tierNames, opt["name"].(string))
		}
		if !reflect.DeepEqual(tierNames, []string{"owner", "auto"}) {
			t.Errorf("tier options = %v, want [owner auto]", tierNames)
		}
	}
}

func TestSetupTwiceChangesNothing(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json")
	rep, err := setup(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Changes) != 0 || len(rep.Notes) != 0 {
		t.Errorf("report = %+v", rep)
	}
	if got := s.Ops(); !reflect.DeepEqual(got, []string{"Project"}) {
		t.Errorf("a set-up board was written to or searched: %v", got)
	}
}

func TestSetupKeepsAnOptionAnItemUsesAndRemovesItOnceEmpty(t *testing.T) {
	s := boardtest.New(t).On("Project", "project-extra-status.json").On("StatusUse", "setup-items.json")
	rep, err := setup(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Changes) != 0 || len(rep.Notes) != 1 || !strings.Contains(rep.Notes[0], `"Backlog"`) {
		t.Errorf("report = %+v", rep)
	}
	if got := s.Ops(); !reflect.DeepEqual(got, []string{"Project", "StatusUse"}) {
		t.Errorf("ops = %v: a kept option needs no write", got)
	}

	s = boardtest.New(t).On("Project", "project-extra-status.json").On("StatusUse", "setup-items-unused.json").
		On("UpdateField", "setup-update-field.json")
	rep, err = setup(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rep.Changes, []string{`Status: removed unused option "Backlog"`}) || len(rep.Notes) != 0 {
		t.Errorf("report = %+v", rep)
	}
	req, _ := s.Last("UpdateField")
	if o := opts(t, req); len(o) != 6 || o[5]["name"] != "Done" {
		t.Errorf("options = %v", o)
	}
}

func TestSetupCreatesAMissingStatusField(t *testing.T) {
	s := boardtest.New(t).On("Project", "project-no-status.json").On("CreateField", "setup-create-field.json")
	rep, err := setup(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Changes[0] != "Status: created with "+strings.Join(board.Statuses, ", ") {
		t.Errorf("changes = %q", rep.Changes)
	}
	req, _ := s.Last("CreateField")
	if req.Vars["name"] == nil || len(s.Requests()) < 2 {
		t.Fatalf("requests = %v", s.Ops())
	}
	first := s.Requests()[1]
	if first.Vars["name"] != "Status" || len(opts(t, first)) != 6 {
		t.Errorf("first create = %v", first.Vars)
	}
}

func TestSetupRefusesAFieldOfTheWrongTypeBeforeWriting(t *testing.T) {
	s := boardtest.New(t).On("Project", "project-lane-date.json")
	_, err := setup(t, s)
	if err == nil || !strings.Contains(err.Error(), "Lane") || !strings.Contains(err.Error(), "DATE") {
		t.Fatalf("error = %v", err)
	}
	if got := s.Ops(); !reflect.DeepEqual(got, []string{"Project"}) {
		t.Errorf("ops = %v", got)
	}
	s = boardtest.New(t).On("Project", "project-size-number.json")
	if _, err := setup(t, s); err == nil || !strings.Contains(err.Error(), "Size") {
		t.Errorf("a number Size field was accepted: %v", err)
	}
	s = boardtest.New(t).OnRaw("Project", 200, projectWithTierField(`{"id":"PVTF_tier","name":"Tier","dataType":"TEXT"}`))
	if _, err := setup(t, s); err == nil || !strings.Contains(err.Error(), "Tier") || !strings.Contains(err.Error(), "TEXT") {
		t.Errorf("a text Tier field was accepted: %v", err)
	}
	if got := s.Ops(); !reflect.DeepEqual(got, []string{"Project"}) {
		t.Errorf("tier wrong type ops = %v", got)
	}
}

func projectWithTierField(fieldJSON string) string {
	return `{"data":{"repositoryOwner":{"projectV2":{"id":"PVT_kwDOacmeOrg3","title":"acme-widgets","fields":{"nodes":[` +
		`{"id":"PVTSSF_status","name":"Status","dataType":"SINGLE_SELECT","options":[` +
		`{"id":"opt_inbox","name":"Inbox"},{"id":"opt_ready","name":"Ready"},{"id":"opt_in_progress","name":"In progress"},` +
		`{"id":"opt_in_review","name":"In review"},{"id":"opt_needs_you","name":"Needs you"},{"id":"opt_done","name":"Done"}]},` +
		`{"id":"PVTF_lane","name":"Lane","dataType":"TEXT"},` +
		`{"id":"PVTSSF_priority","name":"Priority","dataType":"SINGLE_SELECT","options":[{"id":"opt_p0","name":"P0"}]},` +
		`{"id":"PVTSSF_size","name":"Size","dataType":"SINGLE_SELECT","options":[{"id":"opt_s","name":"S"}]},` +
		fieldJSON +
		`]}}}}}`
}

func TestSetupFailureReportsWhatWasDone(t *testing.T) {
	s := boardtest.New(t).On("Project", "project-new.json").On("StatusUse", "setup-items.json").
		On("UpdateField", "setup-update-field.json").
		OnRaw("CreateField", 502, `{"message":"Bad gateway upstream"}`)
	rep, err := setup(t, s)
	if err == nil || !strings.Contains(err.Error(), "create the Lane field") || !strings.Contains(err.Error(), "502") {
		t.Fatalf("error = %v", err)
	}
	if rep == nil || len(rep.Changes) != 3 {
		t.Errorf("report = %+v", rep)
	}
}

func TestSetupNeedsToken(t *testing.T) {
	s := boardtest.New(t)
	if _, err := board.Setup(context.Background(), board.Config{Board: acme, API: s.URL}); err == nil {
		t.Fatal("set up with no token")
	}
	_, err := board.Setup(context.Background(), board.Config{Board: acme, Token: "ghp_wrong_token_value", API: s.URL})
	if err == nil || strings.Contains(err.Error(), "ghp_wrong_token_value") {
		t.Fatalf("error = %v", err)
	}
}
