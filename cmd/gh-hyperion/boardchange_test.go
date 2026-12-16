package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

// shapeEnv is a board of two Inbox drafts (A and B), a Done issue (#7) and a human-gated draft
// (G), with a human gate on needs-owner. Every item a write adds is the one the fake names
// PVTI_lADOacme0008, which the board lists from the second listing on.
func shapeEnv(t *testing.T) (s *boardtest.Server, sub, root string) {
	t.Helper()
	s, sub = boardEnv(t)
	root = filepath.Join(sub, "..", "..")
	text := goodAdapter + "\n[gates]\nhuman = [\"needs-owner\"]\n"
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	s.Reset("Items").On("Items", "shape-items.json", "shape-items-added.json")
	s.On("SetField", "shape-set-field.json").On("UpdateDraft", "update-draft.json").On("AddDraft", "add-draft.json").
		On("SetStatus", "set-status-inbox.json").On("RetitleDraft", "retitle-draft.json")
	return s, sub, root
}

func writes(s *boardtest.Server) []string {
	var w []string
	for _, op := range s.Ops() {
		switch op {
		case "Project", "Items", "Repo":
		default:
			w = append(w, op)
		}
	}
	return w
}

// The issue's own sentence: split A, make B P0, add Z, Z waits on B.
const conversation = `{"changes": [
  {"op": "split", "item": "PVTI_shapeA", "parts": [{"title": "Write widgets as CSV"}, {"title": "Add the export command"}]},
  {"op": "edit", "item": "PVTI_shapeB", "priority": "P0"},
  {"op": "add", "key": "z", "title": "Warm the cache on start", "priority": "P1"},
  {"op": "block", "item": "z", "by": "PVTI_shapeB"}
]}`

func TestBoardApplyShowsTheDiffAndWritesNothingWithoutYes(t *testing.T) {
	s, sub, _ := shapeEnv(t)
	code, out, errb := hyp("board", "apply", "-C", sub, writeText(t, conversation))
	if code != 0 || errb != "" {
		t.Fatalf("code %d, err %q", code, errb)
	}
	for _, want := range []string{`+ add new:z "Warm the cache on start" in Inbox`, "    waits on: + PVTI_shapeB (Fix the stale widget cache)",
		"~ edit PVTI_shapeB (Fix the stale widget cache)", "    priority: P2 -> P0", "    split into: ", "nothing written; run it again with --yes"} {
		if !strings.Contains(out, want) {
			t.Errorf("the diff lacks %q:\n%s", want, out)
		}
	}
	if w := writes(s); len(w) != 0 {
		t.Errorf("without --yes, wrote %v", w)
	}
}

func TestBoardApplyYesLeavesTheBoardAsAsked(t *testing.T) {
	s, sub, _ := shapeEnv(t)
	code, out, errb := hyp("board", "apply", "--yes", "-C", sub, writeText(t, conversation))
	if code != 0 || errb != "" || !strings.Contains(out, "applied: ") {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	// Three drafts, each moved to Inbox once added; the priorities of Z and of the two new
	// parts' parent B; the parent A's body, which now waits on its parts and names them.
	got := writes(s)
	count := map[string]int{}
	for _, op := range got {
		count[op]++
	}
	if count["AddDraft"] != 3 || count["SetStatus"] != 3 || count["UpdateDraft"] != 1 {
		t.Errorf("writes = %v", got)
	}
	prios := map[any][]any{}
	for _, r := range s.Requests() {
		if r.Op == "SetField" {
			prios[r.Vars["item"]] = append(prios[r.Vars["item"]], r.Vars["value"])
		}
	}
	p0, p1 := map[string]any{"singleSelectOptionId": "opt_p0"}, map[string]any{"singleSelectOptionId": "opt_p1"}
	if !reflect.DeepEqual(prios["PVTI_shapeB"], []any{p0}) || len(prios["PVTI_lADOacme0008"]) != 3 || !reflect.DeepEqual(prios["PVTI_lADOacme0008"][0], p1) {
		t.Errorf("priority writes = %v", prios)
	}
	var zBody string
	for _, r := range s.Requests() {
		if b, _ := r.Vars["body"].(string); r.Op == "AddDraft" && strings.Contains(b, "depends_on") {
			zBody = b
		}
	}
	if !strings.Contains(zBody, `depends_on = ["PVTI_shapeB"]`) {
		t.Errorf("Z was added with body %q", zBody)
	}
	if req, _ := s.Last("UpdateDraft"); !strings.Contains(req.Vars["body"].(string), "Split into: PVTI_lADOacme0008") ||
		!strings.Contains(req.Vars["body"].(string), "Export widgets as CSV.") {
		t.Errorf("the parent's body = %v", req.Vars["body"])
	}
}

// GitHub Projects reads lag a write by a few seconds: the first listing after a draft is
// added does not show it yet. Every write to the new draft must still land, by the ID the
// add returned, and so must the writes after it.
func TestBoardApplyWritesToANewDraftThatTheBoardDoesNotListYet(t *testing.T) {
	s, sub, _ := shapeEnv(t)
	// The listing that opens the command, then two that lack the new draft, then one that has it.
	s.Reset("Items").On("Items", "shape-items.json", "shape-items.json", "shape-items.json", "shape-items-added.json")
	set := `{"changes": [
  {"op": "add", "key": "z", "title": "Warm the cache on start", "priority": "P1", "size": "S"},
  {"op": "block", "item": "PVTI_shapeA", "by": "z"},
  {"op": "edit", "item": "PVTI_shapeB", "priority": "P0"}
]}`
	code, out, errb := hyp("board", "apply", "--yes", "-C", sub, writeText(t, set))
	if code != 0 || errb != "" || !strings.Contains(out, "applied: ") {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	fields := map[any][]any{} // item -> field IDs written
	for _, r := range s.Requests() {
		if r.Op == "SetField" {
			fields[r.Vars["item"]] = append(fields[r.Vars["item"]], r.Vars["field"])
		}
	}
	if want := []any{"PVTSSF_priority", "PVTSSF_size"}; !reflect.DeepEqual(fields["PVTI_lADOacme0008"], want) {
		t.Errorf("the new draft's fields = %v, want %v", fields["PVTI_lADOacme0008"], want)
	}
	if !reflect.DeepEqual(fields["PVTI_shapeB"], []any{"PVTSSF_priority"}) {
		t.Errorf("the edit of B did not land after the new draft's writes: %v", fields)
	}
	if req, ok := s.Last("UpdateDraft"); !ok || !strings.Contains(req.Vars["body"].(string), "PVTI_lADOacme0008") {
		t.Errorf("the block on A did not land: %v", req)
	}
}

func TestBoardApplyRefusesAndWritesNothing(t *testing.T) {
	for name, tc := range map[string]struct{ set, want string }{
		"a cycle": {`{"op": "block", "item": "PVTI_shapeA", "by": "PVTI_shapeB"}, {"op": "block", "item": "PVTI_shapeB", "by": "PVTI_shapeA"}`,
			"the blocks form a cycle"},
		"a Done blocker":    {`{"op": "edit", "item": "PVTI_shapeA", "priority": "P0"}, {"op": "block", "item": "PVTI_shapeA", "by": "#7"}`, "is already Done"},
		"a missing blocker": {`{"op": "block", "item": "PVTI_shapeA", "by": "#99"}`, `no item "#99"`},
		"a gated promotion": {`{"op": "promote", "item": "PVTI_shapeG", "said": "go"}`, `human gate "needs-owner"`},
		"no word":           {`{"op": "promote", "item": "PVTI_shapeA", "said": ""}`, "needs `said`"},
		"a bad priority":    {`{"op": "add", "title": "Thing", "priority": "P9"}`, "not one of P0, P1, P2"},
	} {
		t.Run(name, func(t *testing.T) {
			s, sub, _ := shapeEnv(t)
			code, _, errb := hyp("board", "apply", "--yes", "-C", sub, writeText(t, `{"changes": [`+tc.set+`]}`))
			if code != 1 || !strings.Contains(errb, tc.want) || !strings.Contains(errb, "nothing was written") {
				t.Errorf("code %d, err %q; want %q", code, errb, tc.want)
			}
			if w := writes(s); len(w) != 0 {
				t.Errorf("a refused set wrote %v", w)
			}
		})
	}
	// A set the schema rejects is a refusal too, not a usage error.
	s, sub, _ := shapeEnv(t)
	code, _, errb := hyp("board", "apply", "--yes", "-C", sub, writeText(t, `{"changes": [{"op": "edit", "item": "#1", "status": "Done"}]}`))
	if code != 1 || !strings.Contains(errb, "unknown field") || len(writes(s)) != 0 {
		t.Errorf("code %d, err %q", code, errb)
	}
}

func TestBoardApplyReadsStandardInput(t *testing.T) {
	s, sub, _ := shapeEnv(t)
	old := os.Stdin
	t.Cleanup(func() { os.Stdin = old })
	r, w, _ := os.Pipe()
	if _, err := w.WriteString(`{"changes": [{"op": "edit", "item": "PVTI_shapeB", "priority": "P0"}]}`); err != nil {
		t.Fatal(err)
	}
	w.Close()
	os.Stdin = r
	if code, out, errb := hyp("board", "apply", "-C", sub, "-"); code != 0 || !strings.Contains(out, "priority: P2 -> P0") {
		t.Errorf("code %d, out %q, err %q", code, out, errb)
	}
	if len(writes(s)) != 0 {
		t.Errorf("wrote %v", writes(s))
	}
}

// The filter reads every title and every body that would be written, before any is, and a
// dry run is stopped by it too, so the operator is not asked to accept a set that cannot land.
func TestBoardApplyScansEveryTextBeforeWriting(t *testing.T) {
	_, sub, root := shapeEnv(t)
	setScan(t, root, logScan)
	if code, _, errb := hyp("board", "apply", "--yes", "-C", sub, writeText(t, conversation)); code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	log := readFile(t, filepath.Join(root, "scan.log"))
	for _, want := range []string{"[issue_title] Warm the cache on start", "[issue_title] Write widgets as CSV", `depends_on = ["PVTI_shapeB"]`, "Split from: PVTI_shapeA (Add widget export)", "[issue_body] Export widgets as CSV."} {
		if !strings.Contains(log, want) {
			t.Errorf("the scan did not see %q:\n%s", want, log)
		}
	}

	s2, sub2, root2 := shapeEnv(t)
	setScan(t, root2, blockScan)
	for _, args := range [][]string{{"board", "apply", "--yes"}, {"board", "apply"}} {
		code, _, errb := hyp(append(args, "-C", sub2, writeText(t, conversation))...)
		if code != 1 || !strings.Contains(errb, "commands.scan stopped") {
			t.Errorf("%v: code %d, err %q", args, code, errb)
		}
	}
	if w := writes(s2); len(w) != 0 {
		t.Errorf("a stopped text reached the board: %v", w)
	}
}

// setScan gives the project of shapeEnv a commands.scan.
func setScan(t *testing.T, root, scan string) {
	t.Helper()
	text := goodAdapter + "scan = " + strconv.Quote(scan) + "\n\n[gates]\nhuman = [\"needs-owner\"]\n"
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBoardByHandCommands(t *testing.T) {
	s, sub, _ := shapeEnv(t)
	// block, with --dry-run first.
	code, out, errb := hyp("board", "block", "PVTI_shapeA", "--by", "PVTI_shapeB", "--dry-run", "-C", sub)
	if code != 0 || !strings.Contains(out, "waits on: + PVTI_shapeB") || !strings.Contains(out, "nothing written (--dry-run)") || len(writes(s)) != 0 {
		t.Fatalf("dry run: code %d, out %q, err %q, writes %v", code, out, errb, writes(s))
	}
	code, out, errb = hyp("board", "block", "PVTI_shapeA", "--by", "PVTI_shapeB", "-C", sub)
	if code != 0 || !strings.Contains(out, "applied: 1 writes") {
		t.Fatalf("block: code %d, out %q, err %q", code, out, errb)
	}
	if req, _ := s.Last("UpdateDraft"); !strings.Contains(req.Vars["body"].(string), `depends_on = ["PVTI_shapeB"]`) || !strings.HasPrefix(req.Vars["body"].(string), "Export widgets as CSV.") {
		t.Errorf("body = %v", req.Vars["body"])
	}
	// edit: title, priority and body in one set.
	body := writeText(t, "Export them as CSV and JSON.")
	code, out, errb = hyp("board", "edit", "PVTI_shapeA", "--title", "Export widgets", "--priority", "p0", "--body-file", body, "-C", sub)
	if code != 0 {
		t.Fatalf("edit: code %d, out %q, err %q", code, out, errb)
	}
	if got := writes(s); !reflect.DeepEqual(got[1:], []string{"RetitleDraft", "SetField", "UpdateDraft"}) {
		t.Errorf("edit wrote %v", got)
	}
	// split from a list of titles.
	list := writeText(t, "# the parts\nWrite widgets as CSV\n\nAdd the export command\n")
	code, out, errb = hyp("board", "split", "PVTI_shapeA", "--into", list, "--close", "-C", sub)
	if code != 0 || !strings.Contains(out, "status: Inbox -> Done (closed by its split)") {
		t.Fatalf("split: code %d, out %q, err %q", code, out, errb)
	}
	// Usage.
	for _, args := range [][]string{{"board", "block", "PVTI_shapeA"}, {"board", "split", "PVTI_shapeA"}, {"board", "edit"}, {"board", "apply"}, {"board", "unblock", "a", "b", "--by", "c"}} {
		if code, _, _ := hyp(append(args, "-C", sub)...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
	// Both a yes and a dry run is a contradiction, not a guess.
	if code, _, errb := hyp("board", "apply", "--yes", "--dry-run", "-C", sub, "x.json"); code != 2 || !strings.Contains(errb, "contradict") {
		t.Errorf("--yes --dry-run: code %d, err %q", code, errb)
	}
	// An empty edit and a split of one part are refused, not run.
	if code, _, errb := hyp("board", "edit", "PVTI_shapeA", "-C", sub); code != 1 || !strings.Contains(errb, "at least one of") {
		t.Errorf("empty edit: code %d, err %q", code, errb)
	}
}

func TestBoardAddTakesPriorityAndSize(t *testing.T) {
	s, sub, _ := shapeEnv(t)
	code, out, errb := hyp("board", "add", "--title", "Print widgets as a table", "--priority", "p1", "--size", "m", "-C", sub)
	if code != 0 || errb != "" || out == "" {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	var fields []any
	for _, r := range s.Requests() {
		if r.Op == "SetField" {
			fields = append(fields, r.Vars["field"])
		}
	}
	if !reflect.DeepEqual(fields, []any{"PVTSSF_priority", "PVTSSF_size"}) {
		t.Errorf("fields written = %v", fields)
	}
	// A value the board does not offer is refused before the draft is added, and a title like
	// an open item's is only a warning.
	s2, sub2, _ := shapeEnv(t)
	code, _, errb = hyp("board", "add", "--title", "New thing", "--priority", "P9", "-C", sub2)
	if code != 1 || !strings.Contains(errb, "not one of P0") || len(writes(s2)) != 0 {
		t.Errorf("code %d, err %q, writes %v", code, errb, writes(s2))
	}
	code, _, errb = hyp("board", "add", "--title", "Add the widget export", "--size", "S", "-C", sub2)
	if code != 0 || !strings.Contains(errb, "possible duplicate") {
		t.Errorf("code %d, err %q", code, errb)
	}
}
