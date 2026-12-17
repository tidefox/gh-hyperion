package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

type cliMigrateFake struct {
	t   *testing.T
	srv *httptest.Server
	URL string

	mu            sync.Mutex
	srcFields     []map[string]any
	dstFields     []map[string]any
	srcItems      []cliItem
	dstItems      []cliItem
	ops           []string
	nextID        int
	dropFieldName string
}

type cliItem struct {
	ID         string
	Type       string
	IsArchived bool
	ContentID  string
	Title      string
	Body       string
	Repo       string
	Number     int
	Values     map[string]string
}

func migrateEnv(t *testing.T) (*cliMigrateFake, string) {
	t.Helper()
	f := &cliMigrateFake{
		t: t,
		srcFields: []map[string]any{
			{
				"id": "PVTSSF_s_status", "name": "Status", "dataType": "SINGLE_SELECT",
				"options": []map[string]any{
					{"id": "s_inbox", "name": "Inbox", "color": "GRAY"},
					{"id": "s_ready", "name": "Ready", "color": "BLUE"},
					{"id": "s_done", "name": "Done", "color": "GREEN"},
				},
			},
			{
				"id": "PVTSSF_s_prio", "name": "Priority", "dataType": "SINGLE_SELECT",
				"options": []map[string]any{
					{"id": "s_p0", "name": "P0", "color": "RED"},
					{"id": "s_p1", "name": "P1", "color": "ORANGE"},
				},
			},
			{"id": "PVTF_s_lane", "name": "Lane", "dataType": "TEXT"},
		},
		dstFields: []map[string]any{
			{
				"id": "PVTSSF_d_status", "name": "Status", "dataType": "SINGLE_SELECT",
				"options": []map[string]any{
					{"id": "d_done", "name": "Done", "color": "GREEN"},
				},
			},
		},
		srcItems: []cliItem{
			{
				ID: "PVTI_s1", Type: "ISSUE", ContentID: "I_12",
				Title: "Fix gizmo crash", Body: "Crash.", Repo: "acme/widgets", Number: 12,
				Values: map[string]string{"Status": "Ready", "Priority": "P0", "Lane": "1"},
			},
			{
				ID: "PVTI_s2", Type: "DRAFT_ISSUE", ContentID: "DI_1",
				Title: "Add widget export", Body: "Export JSON.",
				Values: map[string]string{"Status": "Inbox", "Priority": "P1"},
			},
			{
				ID: "PVTI_s3", Type: "PULL_REQUEST", ContentID: "PR_15", IsArchived: true,
				Title: "Bump deps", Body: "Deps.", Repo: "acme/widgets", Number: 15,
				Values: map[string]string{"Status": "Done"},
			},
		},
	}
	f.srv = httptest.NewServer(f)
	f.URL = f.srv.URL + "/graphql"
	t.Cleanup(f.srv.Close)

	oldAPI, oldGh, oldWait := boardAPI, ghToken, migrateVerifyWait
	boardAPI = f.URL
	ghToken = func(context.Context) (string, error) { return "", errors.New("gh must not run") }
	migrateVerifyWait = -1
	t.Cleanup(func() { boardAPI, ghToken, migrateVerifyWait = oldAPI, oldGh, oldWait })
	t.Setenv(board.TokenEnv, boardtest.Token)
	_, sub := project(t, goodAdapter)
	return f, sub
}

func (f *cliMigrateFake) resetOps() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = nil
}

func (f *cliMigrateFake) Ops() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ops...)
}

func (f *cliMigrateFake) id(prefix string) string {
	f.nextID++
	return fmt.Sprintf("%s_%d", prefix, f.nextID)
}

func (f *cliMigrateFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+boardtest.Token {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"message":"Bad credentials"}`)
		return
	}
	var req struct {
		Op   string         `json:"operationName"`
		Vars map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.ops = append(f.ops, req.Op)
	var resp any
	switch req.Op {
	case "Project":
		num := int(req.Vars["number"].(float64))
		switch num {
		case 3:
			resp = map[string]any{"data": map[string]any{"repositoryOwner": map[string]any{
				"projectV2": map[string]any{"id": "PVT_src", "title": "old", "fields": map[string]any{"nodes": f.srcFields}},
			}}}
		case 4:
			resp = map[string]any{"data": map[string]any{"repositoryOwner": map[string]any{
				"projectV2": map[string]any{"id": "PVT_dst", "title": "new", "fields": map[string]any{"nodes": f.dstFields}},
			}}}
		default:
			resp = map[string]any{"data": map[string]any{"repositoryOwner": map[string]any{"projectV2": nil}}}
		}

	case "MigrateItems":
		pid := req.Vars["project"].(string)
		items, fields := f.srcItems, f.srcFields
		if pid == "PVT_dst" {
			items, fields = f.dstItems, f.dstFields
		}
		nodes := make([]map[string]any, 0, len(items))
		for _, it := range items {
			c := map[string]any{"contentId": it.ContentID, "title": it.Title, "body": it.Body}
			if it.Type == "ISSUE" || it.Type == "PULL_REQUEST" {
				c["number"] = it.Number
				c["repository"] = map[string]any{"nameWithOwner": it.Repo}
			}
			var fvs []map[string]any
			for _, fld := range fields {
				fn := fld["name"].(string)
				v, ok := it.Values[fn]
				if !ok {
					continue
				}
				ref := map[string]any{"id": fld["id"], "name": fn, "dataType": fld["dataType"]}
				if fld["dataType"] == "SINGLE_SELECT" {
					fvs = append(fvs, map[string]any{"name": v, "field": ref})
				} else {
					fvs = append(fvs, map[string]any{"text": v, "field": ref})
				}
			}
			nodes = append(nodes, map[string]any{
				"id": it.ID, "type": it.Type, "isArchived": it.IsArchived, "content": c,
				"fieldValues": map[string]any{"nodes": fvs},
			})
		}
		resp = map[string]any{"data": map[string]any{"node": map[string]any{"items": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
			"nodes":    nodes,
		}}}}

	case "CreateField":
		nf := map[string]any{"id": f.id("PVTF_d"), "name": req.Vars["name"].(string), "dataType": req.Vars["type"].(string)}
		if rawOpts, ok := req.Vars["options"].([]any); ok {
			var opts []map[string]any
			for _, ro := range rawOpts {
				m := ro.(map[string]any)
				opts = append(opts, map[string]any{"id": f.id("opt"), "name": m["name"], "color": m["color"]})
			}
			nf["options"] = opts
		}
		f.dstFields = append(f.dstFields, nf)
		resp = map[string]any{"data": map[string]any{"createProjectV2Field": map[string]any{"projectV2Field": nf}}}

	case "UpdateField":
		fid := req.Vars["field"].(string)
		var updated map[string]any
		for i, fld := range f.dstFields {
			if fld["id"] == fid {
				var opts []map[string]any
				for _, ro := range req.Vars["options"].([]any) {
					m := ro.(map[string]any)
					id, _ := m["id"].(string)
					if id == "" {
						id = f.id("opt")
					}
					opts = append(opts, map[string]any{"id": id, "name": m["name"], "color": m["color"]})
				}
				f.dstFields[i]["options"] = opts
				updated = f.dstFields[i]
			}
		}
		resp = map[string]any{"data": map[string]any{"updateProjectV2Field": map[string]any{"projectV2Field": updated}}}

	case "AddItem":
		cid := req.Vars["content"].(string)
		var meta cliItem
		for _, it := range f.srcItems {
			if it.ContentID == cid {
				meta = it
				break
			}
		}
		id := f.id("PVTI_d")
		f.dstItems = append(f.dstItems, cliItem{
			ID: id, Type: meta.Type, ContentID: cid, Title: meta.Title, Body: meta.Body,
			Repo: meta.Repo, Number: meta.Number, Values: map[string]string{},
		})
		resp = map[string]any{"data": map[string]any{"addProjectV2ItemById": map[string]any{"item": map[string]any{"id": id}}}}

	case "AddDraft":
		id := f.id("PVTI_dd")
		f.dstItems = append(f.dstItems, cliItem{
			ID: id, Type: "DRAFT_ISSUE", ContentID: f.id("DI_d"),
			Title: req.Vars["title"].(string), Body: req.Vars["body"].(string), Values: map[string]string{},
		})
		resp = map[string]any{"data": map[string]any{"addProjectV2DraftIssue": map[string]any{"projectItem": map[string]any{"id": id}}}}

	case "SetItemField":
		iid := req.Vars["item"].(string)
		fid := req.Vars["field"].(string)
		val := req.Vars["value"].(map[string]any)
		var fld map[string]any
		for _, cand := range f.dstFields {
			if cand["id"] == fid {
				fld = cand
				break
			}
		}
		fn := fld["name"].(string)
		if f.dropFieldName == "" || fn != f.dropFieldName {
			for i := range f.dstItems {
				if f.dstItems[i].ID != iid {
					continue
				}
				if fld["dataType"] == "SINGLE_SELECT" {
					optID := val["singleSelectOptionId"].(string)
					for _, o := range fld["options"].([]map[string]any) {
						if o["id"] == optID {
							f.dstItems[i].Values[fn] = o["name"].(string)
						}
					}
				} else {
					f.dstItems[i].Values[fn] = val["text"].(string)
				}
			}
		}
		resp = map[string]any{"data": map[string]any{"updateProjectV2ItemFieldValue": map[string]any{"projectV2Item": map[string]any{"id": iid}}}}

	case "ArchiveItem":
		iid := req.Vars["item"].(string)
		for i := range f.dstItems {
			if f.dstItems[i].ID == iid {
				f.dstItems[i].IsArchived = true
			}
		}
		resp = map[string]any{"data": map[string]any{"archiveProjectV2Item": map[string]any{"item": map[string]any{"id": iid}}}}

	case "DeleteItem":
		iid := req.Vars["item"].(string)
		kept := f.srcItems[:0]
		for _, it := range f.srcItems {
			if it.ID != iid {
				kept = append(kept, it)
			}
		}
		f.srcItems = kept
		resp = map[string]any{"data": map[string]any{"deleteProjectV2Item": map[string]any{"deletedItemId": iid}}}

	default:
		f.t.Errorf("unexpected op %s", req.Op)
		http.Error(w, "unexpected op "+req.Op, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func TestBoardMigrateUsage(t *testing.T) {
	_, sub := migrateEnv(t)
	_, _, errb := hyp()
	if !strings.Contains(errb, "board migrate") {
		t.Errorf("usage lacks board migrate")
	}
	for name, args := range map[string][]string{
		"missing --to": {"board", "migrate", "-C", sub},
		"bad --to":     {"board", "migrate", "--to", "not-a-board", "-C", sub},
		"extra arg":    {"board", "migrate", "--to", "acme/4", "extra", "-C", sub},
	} {
		if code, _, _ := hyp(args...); code != 2 {
			t.Errorf("%s: code %d, want 2", name, code)
		}
	}
}

func TestBoardMigrateDryRunRunRerunAndRemove(t *testing.T) {
	f, sub := migrateEnv(t)

	// Dry run writes nothing.
	code, out, errb := hyp("board", "migrate", "--to", "acme/4", "--dry-run", "--remove", "-C", sub)
	if code != 0 || errb != "" {
		t.Fatalf("dry-run: code %d, err %q", code, errb)
	}
	for _, want := range []string{"(dry run)", "would recreate as new drafts", "Add widget export", "would remove 3 cards", "views", "workflows"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run output lacks %q:\n%s", want, out)
		}
	}
	if len(f.dstItems) != 0 || len(f.srcItems) != 3 {
		t.Fatalf("dry-run modified items: dst=%d src=%d", len(f.dstItems), len(f.srcItems))
	}

	// Real run without --remove: copies everything, verifies, leaves source intact.
	f.resetOps()
	code, out, errb = hyp("board", "migrate", "--to", "acme/4", "-C", sub)
	if code != 0 || errb != "" {
		t.Fatalf("migrate: code %d, err %q", code, errb)
	}
	for _, want := range []string{
		"migrate acme/3 -> acme/4",
		"2 added, 1 drafts recreated, 0 updated, 0 unchanged",
		"recreated as new drafts",
		"Add widget export",
		"verify: ok",
		"not copied by API: views",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if len(f.srcItems) != 3 || len(f.dstItems) != 3 {
		t.Fatalf("items after migrate: src=%d dst=%d", len(f.srcItems), len(f.dstItems))
	}

	// Re-run as JSON: no writes, all unchanged.
	f.resetOps()
	code, out, errb = hyp("board", "migrate", "--to", "acme/4", "--json", "-C", sub)
	if code != 0 || errb != "" {
		t.Fatalf("re-run: code %d, err %q", code, errb)
	}
	var rep board.MigrateReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("bad JSON %v:\n%s", err, out)
	}
	if rep.Added != 0 || len(rep.Drafts) != 0 || rep.Updated != 0 || rep.Unchanged != 3 || !rep.Verified || rep.Removed != 0 {
		t.Errorf("re-run report = %+v", rep)
	}
	for _, op := range f.Ops() {
		if op != "Project" && op != "MigrateItems" {
			t.Errorf("re-run wrote with op %s", op)
		}
	}

	// Run with --remove: verifies and removes the 3 source cards.
	code, out, errb = hyp("board", "migrate", "--to", "acme/4", "--remove", "-C", sub)
	if code != 0 || errb != "" {
		t.Fatalf("--remove: code %d, err %q", code, errb)
	}
	if !strings.Contains(out, "removed: 3 card(s) from acme/3") {
		t.Errorf("output lacks removal line:\n%s", out)
	}
	if len(f.srcItems) != 0 {
		t.Errorf("source still has %d cards", len(f.srcItems))
	}
}

func TestBoardMigrateVerifyFailureBlocksRemove(t *testing.T) {
	f, sub := migrateEnv(t)
	f.dropFieldName = "Priority"

	code, out, errb := hyp("board", "migrate", "--to", "acme/4", "--remove", "-C", sub)
	if code != 1 {
		t.Fatalf("code = %d, want 1 (out=%q err=%q)", code, out, errb)
	}
	if !strings.Contains(out, "verify: failed") || !strings.Contains(out, "field Priority: missing") {
		t.Errorf("stdout lacks verify failure details:\n%s", out)
	}
	if !strings.Contains(errb, "nothing was removed") {
		t.Errorf("stderr = %q", errb)
	}
	if len(f.srcItems) != 3 {
		t.Errorf("source cards were removed on verify failure: %s left", strconv.Itoa(len(f.srcItems)))
	}
}

func TestBoardMigrateTokenNeverPrinted(t *testing.T) {
	_, sub := migrateEnv(t)
	t.Setenv(board.TokenEnv, "ghp_migrate_secret_token")
	code, out, errb := hyp("board", "migrate", "--to", "acme/4", "-C", sub)
	if code != 1 || strings.Contains(out+errb, "ghp_migrate_secret_token") {
		t.Fatalf("code %d, leaked token in out=%q err=%q", code, out, errb)
	}
}
