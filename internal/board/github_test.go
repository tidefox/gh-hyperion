package board_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

func open(t *testing.T, s *boardtest.Server, spec board.Spec) *board.GitHub {
	t.Helper()
	g, err := board.Open(context.Background(), board.Config{Board: spec, Token: boardtest.Token, API: s.URL})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

var acme = board.Spec{Owner: "acme", Number: 3}

func TestOpenFindsUserAndOrganizationProjects(t *testing.T) {
	for file, id := range map[string]string{"project.json": "PVT_kwDOacmeOrg3", "project-user.json": "PVT_kwDOacmeUser7"} {
		s := boardtest.New(t).On("Project", file).On("Items", "items-2.json")
		g := open(t, s, acme)
		if g.Title() != "acme-widgets" || g.String() != "github project acme/3" {
			t.Errorf("%s: title %q, string %q", file, g.Title(), g)
		}
		if _, err := g.List(context.Background(), ""); err != nil {
			t.Fatal(err)
		}
		req, _ := s.Last("Items")
		if req.Vars["project"] != id {
			t.Errorf("%s: items asked of project %v, want %s", file, req.Vars["project"], id)
		}
		req, _ = s.Last("Project")
		if req.Vars["owner"] != "acme" || req.Vars["number"] != float64(3) {
			t.Errorf("%s: project vars %v", file, req.Vars)
		}
		// One query serves both kinds of owner.
		for _, frag := range []string{"... on User", "... on Organization"} {
			if !strings.Contains(req.Query, frag) {
				t.Errorf("project query lacks %q", frag)
			}
		}
	}
}

func TestOpenFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		file string
		want []string
	}{
		"missing options": {"project-missing-status.json", []string{`"Needs you"`, `"Done"`, "it has: Inbox, Ready, In progress, In review"}},
		"no status field": {"project-no-status.json", []string{"no single-select field named Status", "Inbox, Ready"}},
		"not found":       {"project-none.json", []string{"acme/3", "ProjectV2 with the number 9", "`project` scope"}},
		"no project":      {"project-null.json", []string{"acme/3", "no project number 3", "`project` scope"}},
		"no owner":        {"project-no-owner.json", []string{"no user or organization", `"acme"`}},
		"scopes":          {"error-scope.json", []string{"required scopes"}},
	} {
		s := boardtest.New(t).On("Project", tc.file)
		_, err := board.Open(context.Background(), board.Config{Board: acme, Token: boardtest.Token, API: s.URL})
		if err == nil {
			t.Errorf("%s: opened", name)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error %q lacks %q", name, err, w)
			}
		}
	}
}

func TestOpenRefusedToken(t *testing.T) {
	s := boardtest.New(t)
	_, err := board.Open(context.Background(), board.Config{Board: acme, Token: "ghp_wrong_token_value", API: s.URL})
	if err == nil || !strings.Contains(err.Error(), "refused") || !strings.Contains(err.Error(), board.TokenEnv) {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), "ghp_wrong_token_value") {
		t.Fatalf("error shows the token: %v", err)
	}
	if _, err := board.Open(context.Background(), board.Config{Board: acme, API: s.URL}); err == nil {
		t.Fatal("opened with no token")
	}
}

func TestOpenServerErrors(t *testing.T) {
	s := boardtest.New(t).OnRaw("Project", 502, `{"message":"Bad gateway upstream"}`)
	_, err := board.Open(context.Background(), board.Config{Board: acme, Token: boardtest.Token, API: s.URL})
	if err == nil || !strings.Contains(err.Error(), "502") || !strings.Contains(err.Error(), "Bad gateway upstream") {
		t.Fatalf("error = %v", err)
	}
	s = boardtest.New(t).OnRaw("Project", 200, `<html>`)
	_, err = board.Open(context.Background(), board.Config{Board: acme, Token: boardtest.Token, API: s.URL})
	if err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Fatalf("error = %v", err)
	}
	// Nothing listens: the error names the operation, not a URL.
	dead := boardtest.New(t)
	url := dead.URL
	dead.Close()
	_, err = board.Open(context.Background(), board.Config{Board: acme, Token: boardtest.Token, API: url})
	if err == nil || strings.Contains(err.Error(), url) {
		t.Fatalf("error = %v", err)
	}
}

func TestList(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").OnItems()
	g := open(t, s, acme)
	items, err := g.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	// Two pages, and the archived item is not shown.
	var ids []string
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	want := []string{"PVTI_lADOacme0001", "PVTI_lADOacme0002", "PVTI_lADOacme0003", "PVTI_lADOacme0004", "PVTI_lADOacme0006", "PVTI_lADOacme0007"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	reqs := s.Requests()
	if got := reqs[1].Vars["after"]; got != nil {
		t.Errorf("first page cursor = %v", got)
	}
	if got := reqs[2].Vars["after"]; got != "cursor-1" {
		t.Errorf("second page cursor = %v", got)
	}

	draft := items[0]
	wantDraft := board.Item{
		ID: "PVTI_lADOacme0001", Kind: board.KindDraft, Title: "Add widget export",
		Body: "Export widgets as CSV.\n\nDone when `acme export` works.", Status: "Ready", Priority: "P1", Size: "M",
		Created: "2026-12-01T09:00:00Z",
	}
	if !reflect.DeepEqual(draft, wantDraft) {
		t.Errorf("draft = %+v\nwant   %+v", draft, wantDraft)
	}
	issue := items[1]
	if issue.Kind != board.KindIssue || issue.Ref() != "acme/widgets#12" || issue.Lane != "1" ||
		issue.URL != "https://github.com/acme/widgets/issues/12" || issue.Status != board.InProgress ||
		!reflect.DeepEqual(issue.Labels, []string{"bug", "risk:high"}) || issue.Created != "2026-11-20T08:30:00Z" {
		t.Errorf("issue = %+v", issue)
	}
	if pr := items[2]; pr.Kind != board.KindPullRequest || pr.Ref() != "acme/widgets#15" || pr.Status != board.InReview || pr.Priority != "" {
		t.Errorf("pr = %+v", pr)
	}
	if red := items[3]; red.Kind != board.KindRedacted || red.Title != "" {
		t.Errorf("redacted = %+v", red)
	}
	if nostatus := items[4]; nostatus.Status != "" || nostatus.Lane != "2" {
		t.Errorf("no status = %+v", nostatus) // a number field reads as its number
	}
}

func TestListByStatus(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").OnItems()
	g := open(t, s, acme)
	items, err := g.List(context.Background(), "in-progress")
	if err != nil || len(items) != 1 || items[0].Ref() != "acme/widgets#12" {
		t.Fatalf("items = %+v, %v", items, err)
	}
	items, err = g.List(context.Background(), "needs you")
	if err != nil || len(items) != 0 {
		t.Fatalf("items = %+v, %v", items, err)
	}
	if _, err = g.List(context.Background(), "blocked"); err == nil || !strings.Contains(err.Error(), "unknown status") {
		t.Fatalf("error = %v", err)
	}
}

func TestAdd(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").On("AddDraft", "add-draft.json").On("SetStatus", "set-status-inbox.json")
	g := open(t, s, acme)
	it, err := g.Add(context.Background(), "  Write the docs ", "Cover the adapter.")
	if err != nil {
		t.Fatal(err)
	}
	if it.ID != "PVTI_lADOacme0008" || it.Kind != board.KindDraft || it.Status != board.Inbox || it.Title != "Write the docs" {
		t.Errorf("item = %+v", it)
	}
	add, _ := s.Last("AddDraft")
	if add.Vars["project"] != "PVT_kwDOacmeOrg3" || add.Vars["title"] != "Write the docs" || add.Vars["body"] != "Cover the adapter." {
		t.Errorf("AddDraft vars = %v", add.Vars)
	}
	set, _ := s.Last("SetStatus")
	want := map[string]any{"project": "PVT_kwDOacmeOrg3", "item": "PVTI_lADOacme0008", "field": "PVTSSF_status", "option": "opt_inbox"}
	if !reflect.DeepEqual(set.Vars, want) {
		t.Errorf("SetStatus vars = %v, want %v", set.Vars, want)
	}
	if _, err := g.Add(context.Background(), "  ", ""); err == nil {
		t.Error("an untitled draft was added")
	}
}

func TestAddStatusFailureNamesTheDraft(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").On("AddDraft", "add-draft.json").On("SetStatus", "error-scope.json")
	g := open(t, s, acme)
	_, err := g.Add(context.Background(), "x", "")
	if err == nil || !strings.Contains(err.Error(), "PVTI_lADOacme0008") || !strings.Contains(err.Error(), "not in Inbox") {
		t.Fatalf("error = %v", err)
	}
}

func TestMove(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").OnItems().On("SetStatus", "set-status-in-progress.json")
	g := open(t, s, acme)
	it, err := g.Move(context.Background(), "PVTI_lADOacme0001", "In-Progress")
	if err != nil {
		t.Fatal(err)
	}
	if it.Status != board.InProgress || it.ID != "PVTI_lADOacme0001" {
		t.Errorf("item = %+v", it)
	}
	set, _ := s.Last("SetStatus")
	want := map[string]any{"project": "PVT_kwDOacmeOrg3", "item": "PVTI_lADOacme0001", "field": "PVTSSF_status", "option": "opt_in_progress"}
	if !reflect.DeepEqual(set.Vars, want) {
		t.Errorf("SetStatus vars = %v, want %v", set.Vars, want)
	}
	// An issue is named by its number.
	if _, err := g.Move(context.Background(), "acme/widgets#12", "done"); err != nil {
		t.Fatal(err)
	}
	if set, _ = s.Last("SetStatus"); set.Vars["item"] != "PVTI_lADOacme0002" || set.Vars["option"] != "opt_done" {
		t.Errorf("SetStatus vars = %v", set.Vars)
	}
}

func TestMoveRefusals(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").OnItems()
	g := open(t, s, acme)
	if _, err := g.Move(context.Background(), "PVTI_lADOacme9999", "ready"); err == nil || !strings.Contains(err.Error(), "no item") {
		t.Errorf("unknown item: %v", err)
	}
	if _, err := g.Move(context.Background(), "PVTI_lADOacme0001", "blocked"); err == nil || !strings.Contains(err.Error(), "unknown status") {
		t.Errorf("unknown status: %v", err)
	}
	if _, err := g.Move(context.Background(), "PVTI_lADOacme", "ready"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("ambiguous: %v", err)
	}
	for _, r := range s.Requests() {
		if r.Op == "SetStatus" {
			t.Error("a refused move still wrote to the board")
		}
	}
}

func TestConvert(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").OnItems().
		On("Repo", "repo.json").On("Convert", "convert.json")
	g := open(t, s, acme)
	it, err := g.Convert(context.Background(), "PVTI_lADOacme0001", "acme/widgets")
	if err != nil {
		t.Fatal(err)
	}
	if it.Kind != board.KindIssue || it.Ref() != "acme/widgets#21" || it.Status != board.Ready || it.Priority != "P1" {
		t.Errorf("item = %+v", it)
	}
	repo, _ := s.Last("Repo")
	if repo.Vars["owner"] != "acme" || repo.Vars["name"] != "widgets" {
		t.Errorf("Repo vars = %v", repo.Vars)
	}
	conv, _ := s.Last("Convert")
	if !reflect.DeepEqual(conv.Vars, map[string]any{"item": "PVTI_lADOacme0001", "repo": "R_kgDOacmeWidgets"}) {
		t.Errorf("Convert vars = %v", conv.Vars)
	}
}

func TestConvertRefusals(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").OnItems().On("Repo", "repo-missing.json")
	g := open(t, s, acme)
	ctx := context.Background()
	for name, tc := range map[string]struct{ item, repo, want string }{
		"already an issue": {"acme/widgets#12", "acme/widgets", "already acme/widgets#12"},
		"a pull request":   {"acme/widgets#15", "acme/widgets", "not a draft"},
		"bad repository":   {"PVTI_lADOacme0001", "widgets", "owner/name"},
		"no such item":     {"PVTI_lADOacme9999", "acme/widgets", "no item"},
		"no such repo":     {"PVTI_lADOacme0001", "acme/nope", "Could not resolve to a Repository"},
	} {
		if _, err := g.Convert(ctx, tc.item, tc.repo); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", name, err, tc.want)
		}
	}
	for _, r := range s.Requests() {
		if r.Op == "Convert" {
			t.Error("a refused conversion still wrote to the board")
		}
	}
}

func TestTokenIsNotLeaked(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json")
	g := open(t, s, acme)
	for _, v := range []any{g, *g} {
		if got := strings.Join([]string{formatV(v), formatPlus(v)}, " "); strings.Contains(got, boardtest.Token) {
			t.Errorf("formatting a board shows the token: %s", got)
		}
	}
}

func TestStatusIsCanonical(t *testing.T) {
	// GitHub's own Status field spells the option "In Progress"; the board reports "In progress".
	s := boardtest.New(t).On("Project", "project-caps.json").On("Items", "items-caps.json").On("SetStatus", "set-status-in-progress.json")
	g := open(t, s, acme)
	items, err := g.List(context.Background(), "")
	if err != nil || len(items) != 1 || items[0].Status != board.InProgress {
		t.Fatalf("items = %+v, %v", items, err)
	}
	if items, err = g.List(context.Background(), "in progress"); err != nil || len(items) != 1 {
		t.Fatalf("filtered items = %+v, %v", items, err)
	}
	// The option written is the project's own.
	if _, err := g.Move(context.Background(), "acme/widgets#12", "In progress"); err != nil {
		t.Fatal(err)
	}
	if set, _ := s.Last("SetStatus"); set.Vars["option"] != "opt_in_progress" {
		t.Errorf("SetStatus vars = %v", set.Vars)
	}
}

func TestStatusFieldMustBeNamedStatus(t *testing.T) {
	// The items are read by the exact name "Status", so another spelling must not pass.
	s := boardtest.New(t).On("Project", "project-lower-status.json")
	_, err := board.Open(context.Background(), board.Config{Board: acme, Token: boardtest.Token, API: s.URL})
	if err == nil || !strings.Contains(err.Error(), "named Status") {
		t.Fatalf("error = %v", err)
	}
}

func TestSetLane(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		project string
		lane    string
		want    map[string]any // the value written
	}{
		"text":   {"project.json", "2", map[string]any{"text": "2"}},
		"number": {"project-lane-number.json", "2", map[string]any{"number": float64(2)}},
		"select": {"project-lane-select.json", "2", map[string]any{"singleSelectOptionId": "opt_lane2"}},
	} {
		s := boardtest.New(t).On("Project", tc.project).OnItems().On("SetField", "set-lane.json")
		g := open(t, s, acme)
		it, err := g.SetLane(ctx, "PVTI_lADOacme0001", tc.lane)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if it.Lane != "2" || it.ID != "PVTI_lADOacme0001" {
			t.Errorf("%s: item = %+v", name, it)
		}
		req, _ := s.Last("SetField")
		want := map[string]any{"project": "PVT_kwDOacmeOrg3", "item": "PVTI_lADOacme0001", "field": req.Vars["field"], "value": tc.want}
		if !reflect.DeepEqual(req.Vars, want) {
			t.Errorf("%s: SetField vars = %v, want %v", name, req.Vars, want)
		}
	}
}

func TestClearLane(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").OnItems().On("ClearField", "clear-lane.json")
	g := open(t, s, acme)
	it, err := g.SetLane(context.Background(), "acme/widgets#12", " ")
	if err != nil || it.Lane != "" {
		t.Fatalf("item = %+v, %v", it, err)
	}
	req, _ := s.Last("ClearField")
	want := map[string]any{"project": "PVT_kwDOacmeOrg3", "item": "PVTI_lADOacme0002", "field": "PVTF_lane"}
	if !reflect.DeepEqual(req.Vars, want) {
		t.Errorf("ClearField vars = %v, want %v", req.Vars, want)
	}
	if _, ok := s.Last("SetField"); ok {
		t.Error("clearing a lane wrote a value")
	}
}

func TestSetLaneRefusals(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		project, item, lane, want string
	}{
		"no lane field":  {"project-no-lane.json", "PVTI_lADOacme0001", "1", "no Lane field"},
		"no such option": {"project-lane-select.json", "PVTI_lADOacme0001", "9", `no option "9"`},
		"not a number":   {"project-lane-number.json", "PVTI_lADOacme0001", "one", "holds numbers"},
		"no such item":   {"project.json", "PVTI_lADOacme9999", "1", "no item"},
	} {
		s := boardtest.New(t).On("Project", tc.project).OnItems()
		g := open(t, s, acme)
		if _, err := g.SetLane(ctx, tc.item, tc.lane); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", name, err, tc.want)
		}
		for _, r := range s.Requests() {
			if r.Op == "SetField" || r.Op == "ClearField" {
				t.Errorf("%s: a refused SetLane still wrote to the board", name)
			}
		}
	}
}

func TestBoardWithoutLaneFieldStillOpens(t *testing.T) {
	s := boardtest.New(t).On("Project", "project-no-lane.json").OnItems()
	g := open(t, s, acme)
	if _, err := g.List(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
}

func TestHasLane(t *testing.T) {
	for file, want := range map[string]bool{"project.json": true, "project-lane-select.json": true, "project-no-lane.json": false} {
		g := open(t, boardtest.New(t).On("Project", file), acme)
		if g.HasLane() != want {
			t.Errorf("%s: HasLane = %v", file, g.HasLane())
		}
	}
}

func TestSetSize(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").On("Items", "plan-items.json").On("SetField", "set-size-m.json")
	g := open(t, s, acme)
	it, err := g.SetSize(context.Background(), "PVTI_plan0001", " m ")
	if err != nil || it.Size != "M" {
		t.Fatalf("item = %+v, %v", it, err)
	}
	req, _ := s.Last("SetField")
	if req.Vars["field"] != "PVTSSF_size" || !reflect.DeepEqual(req.Vars["value"], map[string]any{"singleSelectOptionId": "opt_m"}) {
		t.Errorf("SetField vars = %v", req.Vars)
	}
}

func TestSetSizeRefusals(t *testing.T) {
	for name, tc := range map[string]struct{ project, size, want string }{
		"unknown option": {"project.json", "XL", `no option "XL"`},
		"no field":       {"project-no-size.json", "M", "no Size field"},
		"number field":   {"project-size-number.json", "M", "no Size field"},
	} {
		s := boardtest.New(t).On("Project", tc.project).On("Items", "plan-items.json")
		g := open(t, s, acme)
		_, err := g.SetSize(context.Background(), "PVTI_plan0001", tc.size)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", name, err, tc.want)
		}
		for _, op := range s.Ops() {
			if op == "SetField" || op == "ClearField" {
				t.Errorf("%s: a refused SetSize still wrote", name)
			}
		}
	}
}

func TestSizes(t *testing.T) {
	for file, want := range map[string][]string{
		"project.json":             {"S", "M", "L"},
		"project-size-text.json":   board.DefaultSizes,
		"project-no-size.json":     nil,
		"project-size-number.json": nil,
	} {
		g := open(t, boardtest.New(t).On("Project", file), acme)
		if got := g.Sizes(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Sizes = %v, want %v", file, got, want)
		}
	}
}

func TestHasTier(t *testing.T) {
	g := open(t, boardtest.New(t).On("Project", "project.json"), acme)
	if !g.HasTier() {
		t.Errorf("project.json: HasTier = false, want true")
	}
	g = open(t, boardtest.New(t).On("Project", "project-no-lane.json"), acme)
	if g.HasTier() {
		t.Errorf("project-no-lane.json: HasTier = true, want false")
	}
	g = open(t, boardtest.New(t).OnRaw("Project", 200, projectWithTierField(`{"id":"PVTF_tier","name":"Tier","dataType":"TEXT"}`)), acme)
	if g.HasTier() {
		t.Errorf("text Tier: HasTier = true, want false")
	}
}

func TestSetTier(t *testing.T) {
	setTierResp := func(tier string) string {
		return `{"data":{"updateProjectV2ItemFieldValue":{"projectV2Item":{` +
			`"id":"PVTI_plan0001","type":"DRAFT_ISSUE","isArchived":false,"createdAt":"2026-12-01T09:00:00Z",` +
			`"content":{"title":"Add widget export","body":"Export widgets.","contentId":"DI_plan0001"},` +
			`"status":{"name":"In progress"},"tier":{"name":"` + tier + `"}}}}}`
	}
	s := boardtest.New(t).On("Project", "project.json").On("Items", "plan-items.json").
		OnRaw("SetField", 200, setTierResp(board.TierOwner))
	g := open(t, s, acme)
	it, err := g.SetTier(context.Background(), "PVTI_plan0001", " OWNER ")
	if err != nil || it.Tier != board.TierOwner {
		t.Fatalf("item = %+v, %v", it, err)
	}
	req, _ := s.Last("SetField")
	if req.Vars["field"] != "PVTSSF_tier" || !reflect.DeepEqual(req.Vars["value"], map[string]any{"singleSelectOptionId": "opt_owner"}) {
		t.Errorf("SetField vars = %v", req.Vars)
	}

	s = boardtest.New(t).On("Project", "project.json").On("Items", "plan-items.json").
		OnRaw("ClearField", 200, `{"data":{"clearProjectV2ItemFieldValue":{"projectV2Item":{"id":"PVTI_plan0001","type":"DRAFT_ISSUE","isArchived":false,"content":{"title":"Add widget export"},"status":{"name":"In progress"},"tier":null}}}}`)
	g = open(t, s, acme)
	it, err = g.SetTier(context.Background(), "PVTI_plan0001", " ")
	if err != nil || it.Tier != "" {
		t.Fatalf("clear: item = %+v, %v", it, err)
	}
	req, _ = s.Last("ClearField")
	if req.Vars["field"] != "PVTSSF_tier" || req.Vars["item"] != "PVTI_plan0001" {
		t.Errorf("ClearField vars = %v", req.Vars)
	}
}

func TestSetTierRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		raw  bool
		src  string
		tier string
		want string
	}{
		"unknown option": {false, "project.json", "manual", `no option "manual"`},
		"no field":       {false, "project-no-lane.json", board.TierOwner, "no single-select Tier field"},
		"text field":     {true, projectWithTierField(`{"id":"PVTF_tier","name":"Tier","dataType":"TEXT"}`), board.TierOwner, "no single-select Tier field"},
	} {
		s := boardtest.New(t).On("Items", "plan-items.json")
		if tc.raw {
			s.OnRaw("Project", 200, tc.src)
		} else {
			s.On("Project", tc.src)
		}
		g := open(t, s, acme)
		_, err := g.SetTier(context.Background(), "PVTI_plan0001", tc.tier)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", name, err, tc.want)
		}
		for _, op := range s.Ops() {
			if op == "SetField" || op == "ClearField" {
				t.Errorf("%s: a refused SetTier still wrote", name)
			}
		}
	}
}

func TestSetBody(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").On("Items", "plan-items.json").
		On("UpdateDraft", "update-draft.json").On("UpdateIssue", "update-issue.json")
	g := open(t, s, acme)
	ctx := context.Background()
	it, err := g.SetBody(ctx, "PVTI_plan0001", "new draft body")
	if err != nil || it.Body != "new draft body" || it.ContentID != "DI_plan0001" {
		t.Fatalf("draft = %+v, %v", it, err)
	}
	req, _ := s.Last("UpdateDraft")
	if !reflect.DeepEqual(req.Vars, map[string]any{"draft": "DI_plan0001", "body": "new draft body"}) {
		t.Errorf("UpdateDraft vars = %v", req.Vars)
	}
	if _, err := g.SetBody(ctx, "acme/widgets#21", "new issue body"); err != nil {
		t.Fatal(err)
	}
	req, _ = s.Last("UpdateIssue")
	if !reflect.DeepEqual(req.Vars, map[string]any{"issue": "I_plan0002", "body": "new issue body"}) {
		t.Errorf("UpdateIssue vars = %v", req.Vars)
	}
	before := len(s.Requests())
	if _, err := g.SetBody(ctx, "PVTI_plan0003", "x"); err == nil || !strings.Contains(err.Error(), "content ID") {
		t.Errorf("a pull request body was written: %v", err)
	}
	if _, err := g.SetBody(ctx, "PVTI_plan0001", strings.Repeat("x", board.MaxBody+1)); err == nil {
		t.Error("an oversized body was written")
	}
	for _, r := range s.Requests()[before:] {
		if r.Op != "Items" {
			t.Errorf("a refused SetBody sent %s", r.Op)
		}
	}
}

func TestReorderChainsEachItemAfterTheLast(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").On("Position", "position.json")
	g := open(t, s, acme)
	if err := g.Reorder(context.Background(), []string{"PVTI_b", "PVTI_a", "PVTI_c"}); err != nil {
		t.Fatal(err)
	}
	var got [][2]any
	for _, r := range s.Requests() {
		if r.Op == "Position" {
			got = append(got, [2]any{r.Vars["item"], r.Vars["after"]})
		}
	}
	want := [][2]any{{"PVTI_b", nil}, {"PVTI_a", "PVTI_b"}, {"PVTI_c", "PVTI_a"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("moves = %v, want %v", got, want)
	}
}

func TestListReadsAuthor(t *testing.T) {
	itemsJSON := `{
	  "data": {
	    "node": {
	      "items": {
	        "pageInfo": {"hasNextPage": false, "endCursor": null},
	        "nodes": [
	          {
	            "id": "PVTI_a1",
	            "type": "DRAFT_ISSUE",
	            "isArchived": false,
	            "createdAt": "2026-12-01T09:00:00Z",
	            "content": {
	              "contentId": "DI_a1",
	              "title": "Owner draft",
	              "body": "Body",
	              "author": {"login": "acme", "__typename": "User"}
	            },
	            "status": {"name": "Ready"}
	          },
	          {
	            "id": "PVTI_a2",
	            "type": "ISSUE",
	            "isArchived": false,
	            "createdAt": "2026-12-02T09:00:00Z",
	            "content": {
	              "contentId": "I_a2",
	              "title": "App issue",
	              "body": "Body",
	              "number": 9,
	              "url": "https://github.com/acme/widgets/issues/9",
	              "repository": {"nameWithOwner": "acme/widgets"},
	              "author": {"login": "acme-hyperion", "__typename": "Bot"}
	            },
	            "status": {"name": "Ready"}
	          },
	          {
	            "id": "PVTI_a3",
	            "type": "PULL_REQUEST",
	            "isArchived": false,
	            "createdAt": "2026-12-03T09:00:00Z",
	            "content": {
	              "title": "PR",
	              "number": 10,
	              "url": "https://github.com/acme/widgets/pull/10",
	              "repository": {"nameWithOwner": "acme/widgets"},
	              "author": {"login": "dana", "__typename": "User"}
	            },
	            "status": {"name": "In review"}
	          },
	          {
	            "id": "PVTI_a4",
	            "type": "ISSUE",
	            "isArchived": false,
	            "createdAt": "2026-12-04T09:00:00Z",
	            "content": {
	              "contentId": "I_a4",
	              "title": "Ghost issue",
	              "body": "Body",
	              "number": 11,
	              "url": "https://github.com/acme/widgets/issues/11",
	              "repository": {"nameWithOwner": "acme/widgets"},
	              "author": null
	            },
	            "status": {"name": "Ready"}
	          }
	        ]
	      }
	    }
	  }
	}`
	s := boardtest.New(t).On("Project", "project.json").OnRaw("Items", 200, itemsJSON)
	g := open(t, s, acme)
	items, err := g.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := s.Last("Items")
	for _, want := range []string{"author: creator { login __typename }", "author { login __typename }"} {
		if !strings.Contains(req.Query, want) {
			t.Errorf("Items query lacks %q:\n%s", want, req.Query)
		}
	}
	want := []struct {
		id     string
		author string
		bot    bool
	}{
		{"PVTI_a1", "acme", false},
		{"PVTI_a2", "acme-hyperion", true},
		{"PVTI_a3", "dana", false},
		{"PVTI_a4", "", false},
	}
	if len(items) != len(want) {
		t.Fatalf("got %d items, want %d", len(items), len(want))
	}
	for i, w := range want {
		if items[i].ID != w.id || items[i].Author != w.author || items[i].AuthorIsBot != w.bot {
			t.Errorf("item[%d] = (%s, %q, bot=%v), want (%s, %q, bot=%v)",
				i, items[i].ID, items[i].Author, items[i].AuthorIsBot, w.id, w.author, w.bot)
		}
	}
}

func TestSetPriority(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").On("Items", "plan-items.json").On("SetField", "set-priority-p0.json")
	g := open(t, s, acme)
	if !g.HasPriority() || !reflect.DeepEqual(g.Priorities(), []string{"P0", "P1", "P2"}) {
		t.Fatalf("HasPriority = %v, Priorities = %v", g.HasPriority(), g.Priorities())
	}
	it, err := g.SetPriority(context.Background(), "PVTI_plan0001", " p0 ")
	if err != nil || it.Priority != "P0" {
		t.Fatalf("item = %+v, %v", it, err)
	}
	req, _ := s.Last("SetField")
	if req.Vars["field"] != "PVTSSF_priority" || !reflect.DeepEqual(req.Vars["value"], map[string]any{"singleSelectOptionId": "opt_p0"}) {
		t.Errorf("SetField vars = %v", req.Vars)
	}
}

// A listing just after Add may lag the write and not show the draft yet. The writes that
// follow go to the item Add returned until the board lists it; any other missing item is
// still refused.
func TestWritesToADraftJustAddedSurviveALaggingListing(t *testing.T) {
	// The first two listings lack the draft (items-1 and items-2 are its two pages); the
	// third has it.
	s := boardtest.New(t).On("Project", "project.json").OnItems().
		On("AddDraft", "add-draft.json").On("SetStatus", "set-status-inbox.json").On("SetField", "set-priority-p0.json")
	g := open(t, s, acme)
	ctx := context.Background()
	it, err := g.Add(ctx, "Write the docs", "Cover the adapter.")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.SetPriority(ctx, it.ID, "P0"); err != nil {
		t.Fatalf("a field write on the draft just added: %v", err)
	}
	if _, err := g.SetSize(ctx, it.ID, "M"); err != nil {
		t.Fatalf("a second write on the draft: %v", err)
	}
	for _, r := range s.Requests() {
		if r.Op == "SetField" && r.Vars["item"] != it.ID {
			t.Errorf("SetField vars = %v, want item %s", r.Vars, it.ID)
		}
	}
	if _, err := g.SetPriority(ctx, "PVTI_lADOacme9999", "P0"); err == nil || !strings.Contains(err.Error(), "no item") {
		t.Errorf("an item the board never listed: %v", err)
	}
}

// A draft just added and then converted before the listing catches up must remember its new
// issue kind and content ID so a follow-up SetBody updates the issue, not the deleted draft.
func TestConvertUpdatesTrackedDraftBeforeListingCatchesUp(t *testing.T) {
	converted := `{"data":{"convertProjectV2DraftIssueItemToIssue":{"item":{"id":"PVTI_lADOacme0008","type":"ISSUE","isArchived":false,"createdAt":"2026-04-01T12:00:00Z","content":{"contentId":"I_new99","title":"Write the docs","body":"Cover the adapter.","number":99,"url":"https://github.com/acme/widgets/issues/99","repository":{"nameWithOwner":"acme/widgets"},"labels":{"nodes":[]}},"status":{"name":"Inbox"},"priority":null,"size":null,"lane":null}}}}`
	s := boardtest.New(t).On("Project", "project.json").OnItems().
		On("AddDraft", "add-draft.json").On("SetStatus", "set-status-inbox.json").
		On("Repo", "repo.json").OnRaw("Convert", 200, converted).
		OnRaw("UpdateIssue", 200, `{"data":{"updateIssue":{"issue":{"id":"I_new99"}}}}`)
	g := open(t, s, acme)
	ctx := context.Background()
	it, err := g.Add(ctx, "Write the docs", "Cover the adapter.")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Convert(ctx, it.ID, "acme/widgets"); err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if _, err := g.SetBody(ctx, it.ID, "Updated body."); err != nil {
		t.Fatalf("SetBody after Convert: %v", err)
	}
	req, ok := s.Last("UpdateIssue")
	if !ok || req.Vars["issue"] != "I_new99" {
		t.Fatalf("UpdateIssue = %+v (ok=%v), want issue I_new99", req.Vars, ok)
	}
}

func TestSetPriorityRefusals(t *testing.T) {
	for name, tc := range map[string]struct{ project, priority, want string }{
		"unknown option": {"project.json", "P9", `no option "P9"`},
		"no field":       {"project-no-priority.json", "P0", "no Priority field"},
	} {
		s := boardtest.New(t).On("Project", tc.project).On("Items", "plan-items.json")
		g := open(t, s, acme)
		_, err := g.SetPriority(context.Background(), "PVTI_plan0001", tc.priority)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", name, err, tc.want)
		}
		for _, r := range s.Requests() {
			if r.Op == "SetField" {
				t.Errorf("%s: a refused SetPriority still wrote", name)
			}
		}
	}
}

func TestSetTitle(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").On("Items", "plan-items.json").
		On("RetitleDraft", "retitle-draft.json").On("RetitleIssue", "retitle-issue.json")
	g := open(t, s, acme)
	ctx := context.Background()
	it, err := g.SetTitle(ctx, "PVTI_plan0001", "  A new title ")
	if err != nil || it.Title != "A new title" {
		t.Fatalf("draft = %+v, %v", it, err)
	}
	req, _ := s.Last("RetitleDraft")
	if !reflect.DeepEqual(req.Vars, map[string]any{"draft": "DI_plan0001", "title": "A new title"}) {
		t.Errorf("RetitleDraft vars = %v", req.Vars)
	}
	if _, err := g.SetTitle(ctx, "acme/widgets#21", "Another"); err != nil {
		t.Fatal(err)
	}
	req, _ = s.Last("RetitleIssue")
	if !reflect.DeepEqual(req.Vars, map[string]any{"issue": "I_plan0002", "title": "Another"}) {
		t.Errorf("RetitleIssue vars = %v", req.Vars)
	}
}

func TestSetTitleRefusals(t *testing.T) {
	s := boardtest.New(t).On("Project", "project.json").On("Items", "plan-items.json")
	g := open(t, s, acme)
	for name, tc := range map[string]struct{ item, title, want string }{
		"empty":        {"PVTI_plan0001", "  ", "one line and not empty"},
		"two lines":    {"PVTI_plan0001", "a\nb", "one line and not empty"},
		"too long":     {"PVTI_plan0001", strings.Repeat("x", board.MaxTitle+1), "at most"},
		"pull request": {"PVTI_plan0003", "x", "content ID"},
	} {
		if _, err := g.SetTitle(context.Background(), tc.item, tc.title); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", name, err, tc.want)
		}
	}
	for _, r := range s.Requests() {
		if strings.HasPrefix(r.Op, "Retitle") {
			t.Errorf("a refused SetTitle sent %s", r.Op)
		}
	}
}
