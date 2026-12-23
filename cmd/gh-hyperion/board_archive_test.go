package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

// archiveNode is one draft on the fake board; a higher day is a later change.
func archiveNode(id, status, lane, body string, day int) map[string]any {
	n := map[string]any{
		"id": id, "type": "DRAFT_ISSUE", "isArchived": false,
		"createdAt": "2026-01-01T00:00:00Z",
		"updatedAt": fmt.Sprintf("2026-02-%02dT00:00:00Z", day),
		"content":   map[string]any{"title": id, "body": body},
		"status":    map[string]any{"name": status},
	}
	if lane != "" {
		n["lane"] = map[string]any{"text": lane}
	}
	return n
}

// archiveEnv is boardEnv with these items as the whole board.
func archiveEnv(t *testing.T, nodes ...map[string]any) (*boardtest.Server, string) {
	t.Helper()
	s, dir := boardEnv(t)
	body, err := json.Marshal(map[string]any{"data": map[string]any{"node": map[string]any{"items": map[string]any{
		"pageInfo": map[string]any{"hasNextPage": false}, "nodes": nodes,
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	s.Reset("Items").OnRaw("Items", http.StatusOK, string(body))
	return s, dir
}

func archived(s *boardtest.Server) []string {
	var ids []string
	for _, r := range s.Requests() {
		if r.Op == "ArchiveItem" {
			ids = append(ids, fmt.Sprint(r.Vars["item"]))
		}
	}
	return ids
}

const archiveOK = `{"data":{"archiveProjectV2Item":{"item":{"id":"x"}}}}`

func TestBoardArchiveKeepsTheNewestAndDryRunWritesNothing(t *testing.T) {
	s, dir := archiveEnv(t,
		archiveNode("PVTI_new", "Done", "", "", 9),
		archiveNode("PVTI_oldest", "Done", "", "", 1),
		archiveNode("PVTI_mid", "Done", "", "", 5),
		archiveNode("PVTI_old", "Done", "", "", 2),
		archiveNode("PVTI_ready", "Ready", "", "", 1),
	)
	s.OnRaw("ArchiveItem", http.StatusOK, archiveOK)

	code, out, errb := hyp("board", "archive", "-C", dir, "--keep", "2", "--dry-run")
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if got := archived(s); len(got) != 0 {
		t.Fatalf("a dry run archived %v", got)
	}
	var listed []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		id, _, _ := strings.Cut(line, "\t")
		listed = append(listed, id)
	}
	want := []string{"PVTI_oldest", "PVTI_old"}
	if !slices.Equal(listed, want) {
		t.Fatalf("dry run lists %v, want %v", listed, want)
	}

	if code, _, errb := hyp("board", "archive", "-C", dir, "--keep", "2"); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if got := archived(s); !slices.Equal(got, want) {
		t.Fatalf("archived %v, want %v", got, want)
	}
}

func TestBoardArchiveDefaultKeepsThirty(t *testing.T) {
	var nodes []map[string]any
	for i := 1; i <= 28; i++ {
		nodes = append(nodes, archiveNode(fmt.Sprintf("PVTI_%02d", i), "Done", "", "", i))
	}
	nodes = append(nodes,
		archiveNode("PVTI_29", "Done", "", "", 28),
		archiveNode("PVTI_30", "Done", "", "", 28),
		archiveNode("PVTI_first", "Done", "", "", 0+1),
	)
	s, dir := archiveEnv(t, nodes...)
	s.OnRaw("ArchiveItem", http.StatusOK, archiveOK)
	if code, _, errb := hyp("board", "archive", "-C", dir); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if got := archived(s); len(got) != 1 {
		t.Fatalf("31 Done items: archived %v, want one", got)
	}
}

func TestBoardArchiveProtects(t *testing.T) {
	depends := "```hyperion\ndepends_on = [\"PVTI_dep\"]\n```\n"
	s, dir := archiveEnv(t,
		archiveNode("PVTI_waiting", "Ready", "", depends, 9),
		archiveNode("PVTI_dep", "Done", "", "", 1),
		archiveNode("PVTI_parent", "Inbox", "", "Split into: PVTI_part (a part)", 9),
		archiveNode("PVTI_part", "Done", "", "Split into: PVTI_grandpart (deeper)", 1),
		archiveNode("PVTI_grandpart", "Done", "", "", 1),
		archiveNode("PVTI_fromonly", "Done", "", "Split from: PVTI_parent (the parent)", 1),
		archiveNode("PVTI_inlane", "Done", "2", "", 1),
		archiveNode("PVTI_broken", "Needs you", "", "```hyperion\nnope = 1\n```\nsee PVTI_named", 9),
		archiveNode("PVTI_named", "Done", "", "", 1),
		archiveNode("PVTI_closedparent", "Done", "", "Split into: PVTI_loose (a part)", 1),
		archiveNode("PVTI_loose", "Done", "", "", 2),
	)
	s.OnRaw("ArchiveItem", http.StatusOK, archiveOK)
	if code, _, errb := hyp("board", "archive", "-C", dir, "--keep", "0"); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	want := []string{"PVTI_closedparent", "PVTI_loose"}
	got := archived(s)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("archived %v, want %v", got, want)
	}
}

func TestBoardArchiveRefusesNegativeKeep(t *testing.T) {
	_, dir := boardEnv(t)
	if code, _, _ := hyp("board", "archive", "-C", dir, "--keep", "-1"); code != 2 {
		t.Fatalf("code %d, want 2", code)
	}
}

// doneBoard is a claimed lane's board with n more Done items than archive keeps.
func doneBoard(t *testing.T, e *laneEnvT, n int) {
	t.Helper()
	nodes := []map[string]any{archiveNode("PVTI_claim0102", "In review", "1", "", 9)}
	for i := 0; i < archiveKeep+n; i++ {
		nodes = append(nodes, archiveNode(fmt.Sprintf("PVTI_done%03d", i), "Done", "", "", 5))
	}
	body, err := json.Marshal(map[string]any{"data": map[string]any{"node": map[string]any{"items": map[string]any{
		"pageInfo": map[string]any{"hasNextPage": false}, "nodes": nodes,
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	e.s.Reset("Items").OnRaw("Items", http.StatusOK, string(body))
}

func TestLaneDoneArchivesAFewAfterAMerge(t *testing.T) {
	e := statusLaneEnv(t, "pr_merged.json")
	doneBoard(t, e, archivePerClose+3)
	e.s.OnRaw("ArchiveItem", http.StatusOK, archiveOK)

	code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	if got := archived(e.s); len(got) != archivePerClose {
		t.Fatalf("archived %v, want %d items", got, archivePerClose)
	}
	assertLaneClosed(t, e)
}

func TestLaneDoneClosesWhenArchivingFails(t *testing.T) {
	e := statusLaneEnv(t, "pr_merged.json")
	doneBoard(t, e, 1)
	e.s.OnRaw("ArchiveItem", http.StatusOK, `{"errors":[{"message":"no access"}]}`)

	code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	if !strings.Contains(errb, "warning: could not archive old Done items") {
		t.Errorf("stderr lacks the warning: %q", errb)
	}
	assertLaneClosed(t, e)
}
