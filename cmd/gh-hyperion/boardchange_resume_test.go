package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

func init() { board.RetryBase = time.Millisecond }

// resumeSet adds Z, makes A wait on it, and raises B to P0: the second act needs the ID the
// board gives Z, so an apply that stops in the middle leaves work that depends on what it made.
const resumeSet = `{"changes": [
  {"op": "add", "key": "z", "title": "Warm the cache on start", "priority": "P1"},
  {"op": "block", "item": "PVTI_shapeA", "by": "z"},
  {"op": "edit", "item": "PVTI_shapeB", "priority": "P0"}
]}`

const newID = "PVTI_lADOacme0008"

// listing is the board of shapeEnv after change has edited its nodes, as one reply for the
// listing of items.
func listing(t *testing.T, change func(nodes []any) []any) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(boardtest.Dir(), "shape-items.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	items := doc["data"].(map[string]any)["node"].(map[string]any)["items"].(map[string]any)
	items["nodes"] = change(items["nodes"].([]any))
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// listedItem finds the item of a listing by its ID.
func listedItem(t *testing.T, nodes []any, id string) map[string]any {
	t.Helper()
	for _, n := range nodes {
		if m := n.(map[string]any); m["id"] == id {
			return m
		}
	}
	t.Fatalf("no item %s", id)
	return nil
}

// resumedDraft is a draft the board lists, as GitHub would after it was written.
func resumedDraft(id, title, body, status, priority string) map[string]any {
	n := map[string]any{"id": id, "type": "DRAFT_ISSUE", "isArchived": false, "createdAt": "2026-12-14T09:00:00Z",
		"content": map[string]any{"title": title, "body": body, "contentId": "DI_" + id},
		"status":  nil, "priority": nil, "size": nil, "lane": nil}
	if status != "" {
		n["status"] = map[string]any{"name": status}
	}
	if priority != "" {
		n["priority"] = map[string]any{"name": priority}
	}
	return n
}

// opsAfter lists the writes made after the first n requests.
func opsAfter(s *boardtest.Server, n int) []string {
	var w []string
	for _, r := range s.Requests()[n:] {
		switch r.Op {
		case "Project", "Items", "Repo":
		default:
			w = append(w, r.Op)
		}
	}
	return w
}

func resumeFiles(t *testing.T, dir string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(dir, "changes.json.resume-*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// A write that fails for good stops the apply and leaves a resume file; --resume then writes
// the rest, and only the rest: the draft the first run made is not made again.
func TestBoardApplyStopsWithAResumeFileAndResumesWhereItStopped(t *testing.T) {
	s, sub, _ := shapeEnv(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "changes.json")
	if err := os.WriteFile(file, []byte(resumeSet), 0o644); err != nil {
		t.Fatal(err)
	}
	// Z's priority lands; B's is refused for good.
	s.Reset("SetField").On("SetField", "shape-set-field.json").OnRaw("SetField", 400, `{"message":"no"}`)
	code, out, errb := hyp("board", "apply", "--yes", "-C", sub, file)
	if code != 1 || strings.Contains(out, "applied: ") {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	files := resumeFiles(t, dir)
	if len(files) != 1 {
		t.Fatalf("resume files = %v; err %q", files, errb)
	}
	for _, want := range []string{"stopped after 2 writes", "written: add new:z", "written: priority new:z P1", "--resume " + files[0]} {
		if !strings.Contains(errb, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errb)
		}
	}
	if got := writes(s); !reflect.DeepEqual(got, []string{"AddDraft", "SetStatus", "SetField", "SetField"}) {
		t.Fatalf("first run wrote %v", got)
	}

	// The board now lists Z, as the first run left it. The second run reads the board again.
	s.Reset("Items").OnRaw("Items", 200, listing(t, func(nodes []any) []any {
		return append(nodes, resumedDraft(newID, "Warm the cache on start", "", "Inbox", "P1"))
	}))
	s.Reset("SetField").On("SetField", "shape-set-field.json")
	seen := len(s.Requests())
	code, out, errb = hyp("board", "apply", "--yes", "--resume", files[0], "-C", sub)
	if code != 0 || !strings.Contains(out, "applied: 2 writes") {
		t.Fatalf("resume: code %d, out %q, err %q", code, out, errb)
	}
	// B's priority and A's body, which now names Z by its ID: nothing is made twice.
	if got := opsAfter(s, seen); !reflect.DeepEqual(got, []string{"SetField", "UpdateDraft"}) {
		t.Errorf("resume wrote %v", got)
	}
	if req, ok := s.Last("UpdateDraft"); !ok || !strings.Contains(req.Vars["body"].(string), `depends_on = ["`+newID+`"]`) {
		t.Errorf("A's body = %v", req.Vars["body"])
	}
}

// A draft the board made but could not put in Inbox is not lost: its ID reaches the resume
// file, and the resume moves that draft instead of adding another.
func TestBoardApplyResumeKeepsADraftThatWasMadeButNotMoved(t *testing.T) {
	s, sub, _ := shapeEnv(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "changes.json")
	if err := os.WriteFile(file, []byte(`{"changes": [{"op": "add", "key": "z", "title": "Warm the cache on start"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s.Reset("SetStatus").OnRaw("SetStatus", 400, `{"message":"no"}`)
	if code, _, errb := hyp("board", "apply", "--yes", "-C", sub, file); code != 1 || !strings.Contains(errb, newID+" was added but is not in Inbox") {
		t.Fatalf("code %d, err %q", code, errb)
	}
	files := resumeFiles(t, dir)
	if len(files) != 1 || !strings.Contains(readFile(t, files[0]), `"z": "`+newID+`"`) {
		t.Fatalf("resume files %v", files)
	}
	s.Reset("Items").OnRaw("Items", 200, listing(t, func(nodes []any) []any {
		return append(nodes, resumedDraft(newID, "Warm the cache on start", "", "", ""))
	}))
	s.Reset("SetStatus").On("SetStatus", "set-status-inbox.json")
	seen := len(s.Requests())
	if code, out, errb := hyp("board", "apply", "--yes", "--resume", files[0], "-C", sub); code != 0 || !strings.Contains(out, "applied: 1 writes") {
		t.Fatalf("resume: code %d, out %q, err %q", code, out, errb)
	}
	if got := opsAfter(s, seen); !reflect.DeepEqual(got, []string{"SetStatus"}) {
		t.Errorf("resume wrote %v; the draft must not be added again", got)
	}
}

// An act that is in effect counts as done on a resume: the block exists, the item is Ready.
// The same set, applied afresh, is refused for the very same reasons.
func TestBoardApplyResumeCountsWhatIsInEffectAsDone(t *testing.T) {
	s, sub, _ := shapeEnv(t)
	set := `{"changes": [
  {"op": "block", "item": "PVTI_shapeA", "by": "PVTI_shapeB"},
  {"op": "promote", "item": "PVTI_shapeB", "said": "go on, B is next"}
]}`
	s.Reset("Items").OnRaw("Items", 200, listing(t, func(nodes []any) []any {
		a := listedItem(t, nodes, "PVTI_shapeA")["content"].(map[string]any)
		a["body"] = "Export widgets as CSV.\n\n```hyperion\ndepends_on = [\"PVTI_shapeB\"]\n```\n"
		listedItem(t, nodes, "PVTI_shapeB")["status"] = map[string]any{"name": "Ready"}
		return nodes
	}))
	file := filepath.Join(t.TempDir(), "resume.json")
	raw, _ := json.Marshal(map[string]any{"version": 1, "set": json.RawMessage(set)})
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errb := hyp("board", "apply", "--yes", "--resume", file, "-C", sub)
	if code != 0 || errb != "" || !strings.Contains(out, "applied: 0 writes") {
		t.Fatalf("resume: code %d, out %q, err %q", code, out, errb)
	}
	if w := writes(s); len(w) != 0 {
		t.Errorf("resume wrote %v", w)
	}
	code, _, errb = hyp("board", "apply", "--yes", "-C", sub, writeText(t, set))
	if code != 1 || !strings.Contains(errb, "already waits on") || !strings.Contains(errb, "only an Inbox item is promoted") {
		t.Errorf("a fresh apply: code %d, err %q", code, errb)
	}
}

// A timeout or a 5xx on the listing or on a write is tried again before the apply stops.
func TestBoardApplyRetriesATransientGitHubError(t *testing.T) {
	s, sub, _ := shapeEnv(t)
	// The opening listing fails twice, as in the report; so does the first write.
	s.Reset("Items").OnRaw("Items", 504, `{"message":"timeout"}`).OnRaw("Items", 502, "").On("Items", "shape-items.json")
	s.Reset("SetField").OnRaw("SetField", 500, "").On("SetField", "shape-set-field.json")
	set := writeText(t, `{"changes": [{"op": "edit", "item": "PVTI_shapeB", "priority": "P0"}]}`)
	code, out, errb := hyp("board", "apply", "--yes", "-C", sub, set)
	if code != 0 || !strings.Contains(out, "applied: 1 writes") {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	if n := countOps(s, "SetField"); n != 2 {
		t.Errorf("SetField was sent %d times, want 2", n)
	}
}

// A draft is made by a request that cannot be repeated safely: after an error that does not
// say whether it ran, it is not sent again, or the board gets the draft twice.
func TestBoardApplyDoesNotRepeatAnAddWhoseAnswerWasLost(t *testing.T) {
	s, sub, _ := shapeEnv(t)
	s.Reset("AddDraft").OnRaw("AddDraft", 502, "").On("AddDraft", "add-draft.json")
	set := writeText(t, `{"changes": [{"op": "add", "title": "Warm the cache on start"}]}`)
	code, _, errb := hyp("board", "apply", "--yes", "-C", sub, set)
	if code != 1 || !strings.Contains(errb, "add of new:") {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if n := countOps(s, "AddDraft"); n != 1 {
		t.Errorf("AddDraft was sent %d times, want 1", n)
	}
}

func countOps(s *boardtest.Server, op string) int {
	n := 0
	for _, o := range s.Ops() {
		if o == op {
			n++
		}
	}
	return n
}

func TestBoardApplyResumeUsage(t *testing.T) {
	_, sub, _ := shapeEnv(t)
	for _, args := range [][]string{{"--resume", "x.json", "changes.json"}} {
		if code, _, _ := hyp(append([]string{"board", "apply"}, append(args, "-C", sub)...)...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
	if code, _, errb := hyp("board", "apply", "--resume", filepath.Join(t.TempDir(), "none.json"), "-C", sub); code != 1 || errb == "" {
		t.Errorf("a missing resume file: code %d, err %q", code, errb)
	}
	bad := writeText(t, `{"version": 7, "set": {}}`)
	if code, _, errb := hyp("board", "apply", "--resume", bad, "-C", sub); code != 1 || !strings.Contains(errb, "not a resume file") {
		t.Errorf("a resume file of another version: code %d, err %q", code, errb)
	}
}
