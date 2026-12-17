package board_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

// fakeProject is an in-memory GitHub Project v2 for testing Migrate end to end.
type fakeProject struct {
	ID     string
	Owner  string
	Number int
	Title  string
	Fields []fakeField
	Items  []fakeItem
}

type fakeField struct {
	ID       string
	Name     string
	DataType string
	Options  []fakeOption
}

type fakeOption struct {
	ID          string
	Name        string
	Color       string
	Description string
}

type fakeItem struct {
	ID         string
	Type       string // DRAFT_ISSUE, ISSUE, PULL_REQUEST, REDACTED
	IsArchived bool
	ContentID  string
	Title      string
	Body       string
	Repo       string
	Number     int
	URL        string
	Values     map[string]any // field name -> string (SINGLE_SELECT/TEXT/DATE/ITERATION) or float64 (NUMBER)
}

type fakeMigrateServer struct {
	t   *testing.T
	srv *httptest.Server
	URL string

	mu       sync.Mutex
	projects map[string]*fakeProject // project ID -> project
	bySpec   map[string]*fakeProject // "owner/number" -> project
	content  map[string]fakeItem     // content ID -> issue/PR metadata
	ops      []string
	reqs     []boardtest.Request
	nextID   int
	pageSize int

	// Fault injection hooks for testing verify and read lag.
	dropFieldName    string // if set, SetItemField for this field name succeeds without persisting
	lagTargetReads   int    // number of target MigrateItems reads (after first write) to return a stale snapshot
	targetWriteSeen  bool
	staleTargetItems []fakeItem
}

func newFakeMigrateServer(t *testing.T, projs ...*fakeProject) *fakeMigrateServer {
	t.Helper()
	f := &fakeMigrateServer{
		t:        t,
		projects: map[string]*fakeProject{},
		bySpec:   map[string]*fakeProject{},
		content:  map[string]fakeItem{},
	}
	for _, p := range projs {
		f.projects[p.ID] = p
		f.bySpec[strings.ToLower(p.Owner)+"/"+strconv.Itoa(p.Number)] = p
		for _, it := range p.Items {
			if it.ContentID != "" && it.Type != "DRAFT_ISSUE" {
				f.content[it.ContentID] = it
			}
		}
	}
	f.srv = httptest.NewServer(f)
	f.URL = f.srv.URL + "/graphql"
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMigrateServer) resetOps() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = nil
	f.reqs = nil
}

func (f *fakeMigrateServer) Ops() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ops...)
}

func (f *fakeMigrateServer) Reqs() []boardtest.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]boardtest.Request(nil), f.reqs...)
}

func (f *fakeMigrateServer) newID(prefix string) string {
	f.nextID++
	return fmt.Sprintf("%s_%d", prefix, f.nextID)
}

func (f *fakeMigrateServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+boardtest.Token {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"message":"Bad credentials"}`)
		return
	}
	var req struct {
		Op    string         `json:"operationName"`
		Query string         `json:"query"`
		Vars  map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.ops = append(f.ops, req.Op)
	f.reqs = append(f.reqs, boardtest.Request{Op: req.Op, Query: req.Query, Vars: req.Vars})

	var resp any
	switch req.Op {
	case "Project":
		owner, _ := req.Vars["owner"].(string)
		num := int(req.Vars["number"].(float64))
		p := f.bySpec[strings.ToLower(owner)+"/"+strconv.Itoa(num)]
		if p == nil {
			resp = map[string]any{"data": map[string]any{"repositoryOwner": map[string]any{"projectV2": nil}}}
			break
		}
		resp = map[string]any{"data": map[string]any{
			"repositoryOwner": map[string]any{"projectV2": encodeProject(p)},
		}}

	case "MigrateItems":
		pid, _ := req.Vars["project"].(string)
		p := f.projects[pid]
		if p == nil {
			resp = map[string]any{"data": map[string]any{"node": nil}}
			break
		}
		items := p.Items
		if f.targetWriteSeen && f.lagTargetReads > 0 && pid == "PVT_dst" {
			f.lagTargetReads--
			items = f.staleTargetItems
		}
		start := 0
		if after, ok := req.Vars["after"].(string); ok && after != "" {
			start, _ = strconv.Atoi(after)
		}
		end := len(items)
		hasNext := false
		nextCursor := ""
		if f.pageSize > 0 && start+f.pageSize < end {
			end = start + f.pageSize
			hasNext = true
			nextCursor = strconv.Itoa(end)
		}
		nodes := make([]map[string]any, 0, end-start)
		for _, it := range items[start:end] {
			nodes = append(nodes, encodeMigrateItem(p, it))
		}
		resp = map[string]any{"data": map[string]any{
			"node": map[string]any{
				"items": map[string]any{
					"pageInfo": map[string]any{"hasNextPage": hasNext, "endCursor": nextCursor},
					"nodes":    nodes,
				},
			},
		}}

	case "CreateField":
		f.targetWriteSeen = true
		pid, _ := req.Vars["project"].(string)
		p := f.projects[pid]
		name, _ := req.Vars["name"].(string)
		dt, _ := req.Vars["type"].(string)
		nf := fakeField{ID: f.newID("PVTF"), Name: name, DataType: dt}
		if rawOpts, ok := req.Vars["options"].([]any); ok {
			for _, ro := range rawOpts {
				m := ro.(map[string]any)
				opt := fakeOption{
					ID:    f.newID("opt"),
					Name:  m["name"].(string),
					Color: m["color"].(string),
				}
				if d, ok := m["description"].(string); ok {
					opt.Description = d
				}
				nf.Options = append(nf.Options, opt)
			}
		}
		p.Fields = append(p.Fields, nf)
		resp = map[string]any{"data": map[string]any{
			"createProjectV2Field": map[string]any{"projectV2Field": encodeField(nf)},
		}}

	case "UpdateField":
		f.targetWriteSeen = true
		fid, _ := req.Vars["field"].(string)
		var updated *fakeField
		for _, p := range f.projects {
			for i := range p.Fields {
				if p.Fields[i].ID == fid {
					var newOpts []fakeOption
					for _, ro := range req.Vars["options"].([]any) {
						m := ro.(map[string]any)
						id, _ := m["id"].(string)
						if id == "" {
							id = f.newID("opt")
						}
						opt := fakeOption{ID: id, Name: m["name"].(string), Color: m["color"].(string)}
						if d, ok := m["description"].(string); ok {
							opt.Description = d
						}
						newOpts = append(newOpts, opt)
					}
					p.Fields[i].Options = newOpts
					updated = &p.Fields[i]
				}
			}
		}
		resp = map[string]any{"data": map[string]any{
			"updateProjectV2Field": map[string]any{"projectV2Field": encodeField(*updated)},
		}}

	case "AddItem":
		f.targetWriteSeen = true
		pid, _ := req.Vars["project"].(string)
		cid, _ := req.Vars["content"].(string)
		p := f.projects[pid]
		meta := f.content[cid]
		id := f.newID("PVTI_dst")
		p.Items = append(p.Items, fakeItem{
			ID:        id,
			Type:      meta.Type,
			ContentID: cid,
			Title:     meta.Title,
			Body:      meta.Body,
			Repo:      meta.Repo,
			Number:    meta.Number,
			URL:       meta.URL,
			Values:    map[string]any{},
		})
		resp = map[string]any{"data": map[string]any{
			"addProjectV2ItemById": map[string]any{"item": map[string]any{"id": id}},
		}}

	case "AddDraft":
		f.targetWriteSeen = true
		pid, _ := req.Vars["project"].(string)
		title, _ := req.Vars["title"].(string)
		body, _ := req.Vars["body"].(string)
		p := f.projects[pid]
		id := f.newID("PVTI_dst_draft")
		p.Items = append(p.Items, fakeItem{
			ID:        id,
			Type:      "DRAFT_ISSUE",
			ContentID: f.newID("DI_dst"),
			Title:     title,
			Body:      body,
			Values:    map[string]any{},
		})
		resp = map[string]any{"data": map[string]any{
			"addProjectV2DraftIssue": map[string]any{"projectItem": map[string]any{"id": id}},
		}}

	case "SetItemField":
		f.targetWriteSeen = true
		pid, _ := req.Vars["project"].(string)
		iid, _ := req.Vars["item"].(string)
		fid, _ := req.Vars["field"].(string)
		val := req.Vars["value"].(map[string]any)
		p := f.projects[pid]
		var fld *fakeField
		for i := range p.Fields {
			if p.Fields[i].ID == fid {
				fld = &p.Fields[i]
				break
			}
		}
		if fld == nil {
			resp = map[string]any{"errors": []map[string]any{{"message": "field not found"}}}
			break
		}
		for i := range p.Items {
			if p.Items[i].ID != iid {
				continue
			}
			if p.Items[i].IsArchived {
				resp = map[string]any{"errors": []map[string]any{{"message": "cannot update archived item"}}}
				break
			}
			if f.dropFieldName != "" && fld.Name == f.dropFieldName {
				// Simulate silent write loss for verify testing.
				break
			}
			if p.Items[i].Values == nil {
				p.Items[i].Values = map[string]any{}
			}
			switch fld.DataType {
			case "SINGLE_SELECT":
				optID := val["singleSelectOptionId"].(string)
				for _, o := range fld.Options {
					if o.ID == optID {
						p.Items[i].Values[fld.Name] = o.Name
					}
				}
			case "TEXT":
				p.Items[i].Values[fld.Name] = val["text"].(string)
			case "NUMBER":
				p.Items[i].Values[fld.Name] = val["number"].(float64)
			case "DATE":
				p.Items[i].Values[fld.Name] = val["date"].(string)
			}
		}
		if resp == nil {
			resp = map[string]any{"data": map[string]any{
				"updateProjectV2ItemFieldValue": map[string]any{"projectV2Item": map[string]any{"id": iid}},
			}}
		}

	case "ArchiveItem":
		f.targetWriteSeen = true
		pid, _ := req.Vars["project"].(string)
		iid, _ := req.Vars["item"].(string)
		p := f.projects[pid]
		for i := range p.Items {
			if p.Items[i].ID == iid {
				p.Items[i].IsArchived = true
			}
		}
		resp = map[string]any{"data": map[string]any{
			"archiveProjectV2Item": map[string]any{"item": map[string]any{"id": iid}},
		}}

	case "UnarchiveItem":
		f.targetWriteSeen = true
		pid, _ := req.Vars["project"].(string)
		iid, _ := req.Vars["item"].(string)
		p := f.projects[pid]
		for i := range p.Items {
			if p.Items[i].ID == iid {
				p.Items[i].IsArchived = false
			}
		}
		resp = map[string]any{"data": map[string]any{
			"unarchiveProjectV2Item": map[string]any{"item": map[string]any{"id": iid}},
		}}

	case "DeleteItem":
		pid, _ := req.Vars["project"].(string)
		iid, _ := req.Vars["item"].(string)
		p := f.projects[pid]
		kept := p.Items[:0]
		for _, it := range p.Items {
			if it.ID != iid {
				kept = append(kept, it)
			}
		}
		p.Items = kept
		resp = map[string]any{"data": map[string]any{
			"deleteProjectV2Item": map[string]any{"deletedItemId": iid},
		}}

	default:
		f.t.Errorf("unexpected op %q", req.Op)
		http.Error(w, "unexpected op "+req.Op, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func encodeProject(p *fakeProject) map[string]any {
	fields := make([]map[string]any, 0, len(p.Fields))
	for _, fld := range p.Fields {
		fields = append(fields, encodeField(fld))
	}
	return map[string]any{
		"id":     p.ID,
		"title":  p.Title,
		"fields": map[string]any{"nodes": fields},
	}
}

func encodeField(fld fakeField) map[string]any {
	m := map[string]any{"id": fld.ID, "name": fld.Name, "dataType": fld.DataType}
	if fld.DataType == "SINGLE_SELECT" {
		opts := make([]map[string]any, 0, len(fld.Options))
		for _, o := range fld.Options {
			opts = append(opts, map[string]any{
				"id": o.ID, "name": o.Name, "color": o.Color, "description": o.Description,
			})
		}
		m["options"] = opts
	}
	return m
}

func encodeMigrateItem(p *fakeProject, it fakeItem) map[string]any {
	fieldByName := map[string]fakeField{}
	for _, fld := range p.Fields {
		fieldByName[fld.Name] = fld
	}
	var content any
	if it.Type != "REDACTED" {
		c := map[string]any{
			"contentId": it.ContentID,
			"title":     it.Title,
			"body":      it.Body,
		}
		if it.Type == "ISSUE" || it.Type == "PULL_REQUEST" {
			c["number"] = it.Number
			c["url"] = it.URL
			c["repository"] = map[string]any{"nameWithOwner": it.Repo}
		}
		content = c
	}
	var fvs []map[string]any
	// Include built-in Title value to ensure migration ignores TITLE fields.
	if it.Title != "" {
		fvs = append(fvs, map[string]any{
			"text":  it.Title,
			"field": map[string]any{"id": "PVTF_title", "name": "Title", "dataType": "TITLE"},
		})
	}
	for _, fld := range p.Fields {
		v, ok := it.Values[fld.Name]
		if !ok {
			continue
		}
		ref := map[string]any{"id": fld.ID, "name": fld.Name, "dataType": fld.DataType}
		switch fld.DataType {
		case "SINGLE_SELECT":
			fvs = append(fvs, map[string]any{"name": v.(string), "field": ref})
		case "TEXT":
			fvs = append(fvs, map[string]any{"text": v.(string), "field": ref})
		case "NUMBER":
			fvs = append(fvs, map[string]any{"number": v.(float64), "field": ref})
		case "DATE":
			fvs = append(fvs, map[string]any{"date": v.(string), "field": ref})
		case "ITERATION":
			fvs = append(fvs, map[string]any{"title": v.(string), "field": ref})
		}
	}
	return map[string]any{
		"id":          it.ID,
		"type":        it.Type,
		"isArchived":  it.IsArchived,
		"content":     content,
		"fieldValues": map[string]any{"nodes": fvs},
	}
}

func sampleBoards() (*fakeProject, *fakeProject) {
	src := &fakeProject{
		ID: "PVT_src", Owner: "acme", Number: 3, Title: "acme-widgets old",
		Fields: []fakeField{
			{
				ID: "PVTSSF_src_status", Name: "Status", DataType: "SINGLE_SELECT",
				Options: []fakeOption{
					{ID: "s_inbox", Name: "Inbox", Color: "GRAY"},
					{ID: "s_ready", Name: "Ready", Color: "BLUE"},
					{ID: "s_ip", Name: "In progress", Color: "YELLOW"},
					{ID: "s_done", Name: "Done", Color: "GREEN"},
				},
			},
			{
				ID: "PVTSSF_src_prio", Name: "Priority", DataType: "SINGLE_SELECT",
				Options: []fakeOption{
					{ID: "p0", Name: "P0", Color: "RED", Description: "Urgent"},
					{ID: "p1", Name: "P1", Color: "ORANGE"},
					{ID: "p2", Name: "P2", Color: "YELLOW"},
				},
			},
			{ID: "PVTF_src_lane", Name: "Lane", DataType: "TEXT"},
			{ID: "PVTF_src_est", Name: "Estimate", DataType: "NUMBER"},
			{ID: "PVTF_src_due", Name: "Due", DataType: "DATE"},
			{ID: "PVTF_src_unused", Name: "Unused", DataType: "TEXT"},
		},
		Items: []fakeItem{
			{
				ID: "PVTI_src_1", Type: "ISSUE", ContentID: "I_12",
				Title: "Fix gizmo crash", Body: "It crashes.", Repo: "acme/widgets", Number: 12,
				Values: map[string]any{"Status": "In progress", "Priority": "P0", "Lane": "1", "Estimate": float64(3), "Due": "2026-12-20"},
			},
			{
				ID: "PVTI_src_2", Type: "PULL_REQUEST", ContentID: "PR_15",
				Title: "Bump deps", Body: "Weekly bump.", Repo: "acme/widgets", Number: 15,
				Values: map[string]any{"Status": "Ready", "Priority": "P1"},
			},
			{
				ID: "PVTI_src_3", Type: "DRAFT_ISSUE", ContentID: "DI_1",
				Title: "Add widget export", Body: "Export as JSON.",
				Values: map[string]any{"Status": "Inbox", "Priority": "P1"},
			},
			{
				ID: "PVTI_src_4", Type: "ISSUE", ContentID: "I_9", IsArchived: true,
				Title: "Ship v1", Body: "Done.", Repo: "acme/widgets", Number: 9,
				Values: map[string]any{"Status": "Done", "Lane": "2"},
			},
			{
				ID: "PVTI_src_5", Type: "DRAFT_ISSUE", ContentID: "DI_2", IsArchived: true,
				Title: "Old idea", Body: "Superseded.",
				Values: map[string]any{"Status": "Done"},
			},
		},
	}
	dst := &fakeProject{
		ID: "PVT_dst", Owner: "acme", Number: 4, Title: "acme-widgets new",
		Fields: []fakeField{
			{
				ID: "PVTSSF_dst_status", Name: "Status", DataType: "SINGLE_SELECT",
				Options: []fakeOption{
					{ID: "d_todo", Name: "Todo", Color: "GREEN"},
					{ID: "d_ip", Name: "In Progress", Color: "YELLOW"},
					{ID: "d_done", Name: "Done", Color: "PURPLE"},
				},
			},
		},
	}
	return src, dst
}

func TestMigrateCopiesFieldsItemsDraftsArchivedAndRerunIsNoOp(t *testing.T) {
	src, dst := sampleBoards()
	srv := newFakeMigrateServer(t, src, dst)

	opts := board.MigrateOptions{
		From:       board.Spec{Owner: "acme", Number: 3},
		To:         board.Spec{Owner: "acme", Number: 4},
		Token:      boardtest.Token,
		API:        srv.URL,
		VerifyWait: -1,
	}
	rep, err := board.Migrate(context.Background(), opts)
	if err != nil {
		t.Fatalf("Migrate failed: %v (report=%+v)", err, rep)
	}
	if rep.Added != 3 || len(rep.Drafts) != 2 || rep.Updated != 0 || rep.Unchanged != 0 {
		t.Errorf("counts: added=%d drafts=%d updated=%d unchanged=%d", rep.Added, len(rep.Drafts), rep.Updated, rep.Unchanged)
	}
	if !rep.Verified || len(rep.Mismatches) != 0 || rep.Removed != 0 {
		t.Errorf("verify/remove: verified=%v mismatches=%v removed=%d", rep.Verified, rep.Mismatches, rep.Removed)
	}
	// Drafts must be reported with source ID, new target ID, and title.
	if rep.Drafts[0].SourceID != "PVTI_src_3" || rep.Drafts[0].TargetID == "" || rep.Drafts[0].Title != "Add widget export" {
		t.Errorf("draft[0] = %+v", rep.Drafts[0])
	}
	if rep.Drafts[1].SourceID != "PVTI_src_5" || rep.Drafts[1].TargetID == "" || rep.Drafts[1].Title != "Old idea" {
		t.Errorf("draft[1] = %+v", rep.Drafts[1])
	}
	// Unused field must not have been created; Priority has only used options P0, P1.
	wantFields := []string{
		"Status: added options Inbox, Ready",
		"Priority: created (single select with P0, P1)",
		"Lane: created (text)",
		"Estimate: created (number)",
		"Due: created (date)",
	}
	if !reflect.DeepEqual(rep.Fields, wantFields) {
		t.Errorf("fields = %q, want %q", rep.Fields, wantFields)
	}
	for _, f := range dst.Fields {
		if f.Name == "Unused" {
			t.Errorf("unused field was created in target")
		}
	}
	// Existing target Status options must be kept by ID so existing target items stay intact.
	if dst.Fields[0].Options[0].ID != "d_todo" || dst.Fields[0].Options[1].ID != "d_ip" || dst.Fields[0].Options[2].ID != "d_done" {
		t.Errorf("existing target Status options changed IDs: %+v", dst.Fields[0].Options)
	}
	// Target must hold all 5 items with exact content, fields, and archived state.
	if len(dst.Items) != 5 {
		t.Fatalf("dst items = %d, want 5", len(dst.Items))
	}
	if !dst.Items[3].IsArchived || dst.Items[3].ContentID != "I_9" || dst.Items[3].Values["Lane"] != "2" {
		t.Errorf("archived issue in dst = %+v", dst.Items[3])
	}
	if !dst.Items[4].IsArchived || dst.Items[4].Type != "DRAFT_ISSUE" || dst.Items[4].Title != "Old idea" || dst.Items[4].Body != "Superseded." {
		t.Errorf("archived draft in dst = %+v", dst.Items[4])
	}
	// Source cards must not be removed without --remove.
	if len(src.Items) != 5 {
		t.Errorf("src items = %d, want 5 (removed without --remove)", len(src.Items))
	}
	for _, op := range srv.Ops() {
		if op == "DeleteItem" {
			t.Errorf("DeleteItem ran without --remove")
		}
	}
	// API limitations must be stated plainly.
	notCopied := strings.Join(rep.NotCopied, " | ")
	if !strings.Contains(notCopied, "views") || !strings.Contains(notCopied, "workflows") {
		t.Errorf("NotCopied = %q", rep.NotCopied)
	}

	// Re-run must be a complete no-op: zero writes.
	srv.resetOps()
	rep2, err := board.Migrate(context.Background(), opts)
	if err != nil {
		t.Fatalf("re-run failed: %v", err)
	}
	if rep2.Added != 0 || len(rep2.Drafts) != 0 || rep2.Updated != 0 || rep2.Unchanged != 5 || len(rep2.Fields) != 0 || !rep2.Verified {
		t.Errorf("re-run report = %+v", rep2)
	}
	wantRerunOps := []string{"Project", "Project", "MigrateItems", "MigrateItems"}
	if got := srv.Ops(); !reflect.DeepEqual(got, wantRerunOps) {
		t.Errorf("re-run ops = %v, want %v (no writes)", got, wantRerunOps)
	}
}

func TestMigrateDryRunWritesNothing(t *testing.T) {
	src, dst := sampleBoards()
	srv := newFakeMigrateServer(t, src, dst)

	rep, err := board.Migrate(context.Background(), board.MigrateOptions{
		From:   board.Spec{Owner: "acme", Number: 3},
		To:     board.Spec{Owner: "acme", Number: 4},
		Token:  boardtest.Token,
		API:    srv.URL,
		DryRun: true,
		Remove: true,
	})
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if !rep.DryRun || rep.Added != 3 || len(rep.Drafts) != 2 || rep.Removed != 0 || rep.Verified {
		t.Errorf("dry-run report = %+v", rep)
	}
	wantOps := []string{"Project", "Project", "MigrateItems", "MigrateItems"}
	if got := srv.Ops(); !reflect.DeepEqual(got, wantOps) {
		t.Errorf("dry-run wrote to API: ops = %v", got)
	}
	if len(dst.Items) != 0 || len(src.Items) != 5 {
		t.Errorf("dry-run mutated boards: dst=%d src=%d", len(dst.Items), len(src.Items))
	}
	if len(rep.Notes) == 0 || !strings.Contains(rep.Notes[0], "would remove 5 cards") {
		t.Errorf("notes = %q", rep.Notes)
	}
}

func TestMigrateVerifyCatchesMissingFieldAndBlocksRemoval(t *testing.T) {
	src, dst := sampleBoards()
	srv := newFakeMigrateServer(t, src, dst)
	srv.dropFieldName = "Priority"

	rep, err := board.Migrate(context.Background(), board.MigrateOptions{
		From:          board.Spec{Owner: "acme", Number: 3},
		To:            board.Spec{Owner: "acme", Number: 4},
		Token:         boardtest.Token,
		API:           srv.URL,
		Remove:        true,
		VerifyWait:    -1,
		VerifyRetries: 1,
	})
	if err == nil {
		t.Fatalf("expected verify error, got nil (report=%+v)", rep)
	}
	if rep == nil || rep.Verified || rep.Removed != 0 {
		t.Fatalf("report = %+v", rep)
	}
	if len(rep.Mismatches) != 3 {
		t.Fatalf("mismatches = %q, want 3 items missing Priority", rep.Mismatches)
	}
	for _, m := range rep.Mismatches {
		if !strings.Contains(m, "field Priority: missing") {
			t.Errorf("unexpected mismatch %q", m)
		}
	}
	if len(src.Items) != 5 {
		t.Errorf("source cards were removed despite verify failure: %d left", len(src.Items))
	}
	for _, op := range srv.Ops() {
		if op == "DeleteItem" {
			t.Errorf("DeleteItem was called after verify failed")
		}
	}
}

func TestMigrateVerifyRetriesReadLagThenRemoves(t *testing.T) {
	src, dst := sampleBoards()
	srv := newFakeMigrateServer(t, src, dst)
	// First verify read sees an empty target (simulating GitHub Projects read lag);
	// second verify read sees the persisted target items.
	srv.lagTargetReads = 1
	srv.staleTargetItems = nil

	rep, err := board.Migrate(context.Background(), board.MigrateOptions{
		From:          board.Spec{Owner: "acme", Number: 3},
		To:            board.Spec{Owner: "acme", Number: 4},
		Token:         boardtest.Token,
		API:           srv.URL,
		Remove:        true,
		VerifyWait:    time.Millisecond,
		VerifyRetries: 2,
	})
	if err != nil {
		t.Fatalf("expected retry to recover from read lag: %v (report=%+v)", err, rep)
	}
	if !rep.Verified || rep.Removed != 5 {
		t.Errorf("report = %+v", rep)
	}
	if len(src.Items) != 0 {
		t.Errorf("source still has %d cards after --remove", len(src.Items))
	}
	// Verify that DeleteItem targeted only the source project.
	deleteCount := 0
	for _, r := range srv.Reqs() {
		if r.Op == "DeleteItem" {
			deleteCount++
			if r.Vars["project"] != "PVT_src" {
				t.Errorf("DeleteItem targeted %v, want PVT_src", r.Vars["project"])
			}
		}
	}
	if deleteCount != 5 {
		t.Errorf("DeleteItem count = %d, want 5", deleteCount)
	}
}

func TestMigrateUpdatesArchivedItemInTarget(t *testing.T) {
	src, dst := sampleBoards()
	// Put only the archived issue in source, and pre-populate it archived in target with a stale Lane.
	src.Items = []fakeItem{src.Items[3]}
	dst.Fields = append(dst.Fields, fakeField{ID: "PVTF_dst_lane", Name: "Lane", DataType: "TEXT"})
	dst.Items = []fakeItem{{
		ID: "PVTI_dst_existing", Type: "ISSUE", ContentID: "I_9", IsArchived: true,
		Title: "Ship v1", Body: "Done.", Repo: "acme/widgets", Number: 9,
		Values: map[string]any{"Status": "Done", "Lane": "1"},
	}}
	srv := newFakeMigrateServer(t, src, dst)

	rep, err := board.Migrate(context.Background(), board.MigrateOptions{
		From:       board.Spec{Owner: "acme", Number: 3},
		To:         board.Spec{Owner: "acme", Number: 4},
		Token:      boardtest.Token,
		API:        srv.URL,
		VerifyWait: -1,
	})
	if err != nil {
		t.Fatalf("Migrate failed: %v", err)
	}
	if rep.Updated != 1 || rep.Added != 0 || !rep.Verified {
		t.Errorf("report = %+v", rep)
	}
	if !dst.Items[0].IsArchived || dst.Items[0].Values["Lane"] != "2" {
		t.Errorf("dst item = %+v", dst.Items[0])
	}
	// Sequence must unarchive before SetItemField, then re-archive.
	var seq []string
	for _, op := range srv.Ops() {
		if op == "UnarchiveItem" || op == "SetItemField" || op == "ArchiveItem" {
			seq = append(seq, op)
		}
	}
	if !reflect.DeepEqual(seq, []string{"UnarchiveItem", "SetItemField", "ArchiveItem"}) {
		t.Errorf("archive update sequence = %v", seq)
	}
}

func TestMigrateRefusesIncompatibleFieldTypeBeforeWriting(t *testing.T) {
	src, dst := sampleBoards()
	dst.Fields = append(dst.Fields, fakeField{ID: "PVTF_dst_prio", Name: "Priority", DataType: "NUMBER"})
	srv := newFakeMigrateServer(t, src, dst)

	_, err := board.Migrate(context.Background(), board.MigrateOptions{
		From:  board.Spec{Owner: "acme", Number: 3},
		To:    board.Spec{Owner: "acme", Number: 4},
		Token: boardtest.Token,
		API:   srv.URL,
	})
	if err == nil || !strings.Contains(err.Error(), "Priority") || !strings.Contains(err.Error(), "NUMBER") {
		t.Fatalf("error = %v", err)
	}
	wantOps := []string{"Project", "Project", "MigrateItems", "MigrateItems"}
	if got := srv.Ops(); !reflect.DeepEqual(got, wantOps) {
		t.Errorf("wrote despite incompatible field type: ops = %v", got)
	}
}

func TestMigrateRedactedItemBlocksRemoval(t *testing.T) {
	src, dst := sampleBoards()
	src.Items = []fakeItem{
		src.Items[0],
		{ID: "PVTI_src_redacted", Type: "REDACTED"},
	}
	srv := newFakeMigrateServer(t, src, dst)

	rep, err := board.Migrate(context.Background(), board.MigrateOptions{
		From:          board.Spec{Owner: "acme", Number: 3},
		To:            board.Spec{Owner: "acme", Number: 4},
		Token:         boardtest.Token,
		API:           srv.URL,
		Remove:        true,
		VerifyWait:    -1,
		VerifyRetries: -1,
	})
	if err == nil {
		t.Fatalf("expected error for redacted item, got nil")
	}
	if rep.Verified || rep.Removed != 0 || len(rep.Mismatches) != 1 || !strings.Contains(rep.Mismatches[0], "redacted") {
		t.Errorf("report = %+v", rep)
	}
	if len(src.Items) != 2 {
		t.Errorf("source cards removed despite redacted mismatch: %d left", len(src.Items))
	}
}

func TestMigratePaginationDuplicateDraftsAndIterationNote(t *testing.T) {
	src := &fakeProject{
		ID: "PVT_src", Owner: "acme", Number: 3, Title: "src",
		Fields: []fakeField{
			{ID: "f_status", Name: "Status", DataType: "SINGLE_SELECT", Options: []fakeOption{{ID: "s_in", Name: "Inbox", Color: "GRAY"}}},
			{ID: "f_sprint", Name: "Sprint", DataType: "ITERATION"},
		},
		Items: []fakeItem{
			{ID: "PVTI_d1", Type: "DRAFT_ISSUE", ContentID: "DI_1", Title: "Same draft", Body: "Same body", Values: map[string]any{"Status": "Inbox", "Sprint": "Sprint 1"}},
			{ID: "PVTI_d2", Type: "DRAFT_ISSUE", ContentID: "DI_2", Title: "Same draft", Body: "Same body", Values: map[string]any{"Status": "Inbox"}},
			{ID: "PVTI_i1", Type: "ISSUE", ContentID: "I_1", Title: "Real issue", Repo: "acme/widgets", Number: 1, Values: map[string]any{"Status": "Inbox"}},
		},
	}
	dst := &fakeProject{
		ID: "PVT_dst", Owner: "acme", Number: 4, Title: "dst",
	}
	srv := newFakeMigrateServer(t, src, dst)
	srv.pageSize = 2

	opts := board.MigrateOptions{
		From:       board.Spec{Owner: "acme", Number: 3},
		To:         board.Spec{Owner: "acme", Number: 4},
		Token:      boardtest.Token,
		API:        srv.URL,
		VerifyWait: -1,
	}
	rep, err := board.Migrate(context.Background(), opts)
	if err != nil {
		t.Fatalf("Migrate failed: %v", err)
	}
	if len(rep.Drafts) != 2 || rep.Added != 1 || !rep.Verified || len(dst.Items) != 3 {
		t.Errorf("report = %+v, dst items = %d", rep, len(dst.Items))
	}
	if len(rep.Notes) != 1 || !strings.Contains(rep.Notes[0], "Sprint") || !strings.Contains(rep.Notes[0], "ITERATION") {
		t.Errorf("notes = %q", rep.Notes)
	}

	// Re-run with two identical drafts must match 1-to-1 and make zero writes.
	srv.resetOps()
	rep2, err := board.Migrate(context.Background(), opts)
	if err != nil {
		t.Fatalf("re-run failed: %v", err)
	}
	if rep2.Unchanged != 3 || len(rep2.Drafts) != 0 || rep2.Added != 0 || rep2.Updated != 0 {
		t.Errorf("re-run report = %+v", rep2)
	}
	for _, op := range srv.Ops() {
		if op != "Project" && op != "MigrateItems" {
			t.Errorf("re-run performed write op %s", op)
		}
	}
}

func TestMigrateValidationErrors(t *testing.T) {
	srv := newFakeMigrateServer(t)
	if _, err := board.Migrate(context.Background(), board.MigrateOptions{
		From:  board.Spec{Owner: "acme", Number: 3},
		To:    board.Spec{Owner: "ACME", Number: 3},
		Token: boardtest.Token,
		API:   srv.URL,
	}); err == nil || !strings.Contains(err.Error(), "both acme/3") {
		t.Errorf("same board: err = %v", err)
	}
	if _, err := board.Migrate(context.Background(), board.MigrateOptions{
		From: board.Spec{Owner: "acme", Number: 3},
		To:   board.Spec{Owner: "acme", Number: 4},
		API:  srv.URL,
	}); err == nil || !strings.Contains(err.Error(), "no board token") {
		t.Errorf("no token: err = %v", err)
	}
	_, err := board.Migrate(context.Background(), board.MigrateOptions{
		From:  board.Spec{Owner: "acme", Number: 3},
		To:    board.Spec{Owner: "acme", Number: 4},
		Token: "ghp_secret_must_not_leak",
		API:   srv.URL,
	})
	if err == nil || strings.Contains(err.Error(), "ghp_secret_must_not_leak") {
		t.Errorf("wrong token error = %v", err)
	}
}
