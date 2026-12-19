package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/changes"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

type rulingTestItem struct {
	ID        string
	Kind      string // "DRAFT_ISSUE" or "ISSUE"
	ContentID string
	Title     string
	Body      string
	Status    string
	Priority  string
	Size      string
	Lane      string
	Repo      string
	Number    int
}

func rulingItemsJSON(t *testing.T, items ...rulingTestItem) string {
	t.Helper()
	nodes := make([]map[string]any, 0, len(items))
	for _, it := range items {
		content := map[string]any{
			"title":     it.Title,
			"body":      it.Body,
			"contentId": it.ContentID,
		}
		if it.Kind == "ISSUE" {
			content["number"] = it.Number
			content["url"] = "https://github.com/" + it.Repo + "/issues/1"
			content["repository"] = map[string]any{"nameWithOwner": it.Repo}
			content["labels"] = map[string]any{"nodes": []any{}}
		}
		node := map[string]any{
			"id":         it.ID,
			"type":       it.Kind,
			"isArchived": false,
			"createdAt":  "2026-12-01T09:00:00Z",
			"content":    content,
			"status":     map[string]any{"name": it.Status},
		}
		if it.Priority != "" {
			node["priority"] = map[string]any{"name": it.Priority}
		}
		if it.Size != "" {
			node["size"] = map[string]any{"name": it.Size}
		}
		if it.Lane != "" {
			node["lane"] = map[string]any{"text": it.Lane}
		}
		nodes = append(nodes, node)
	}
	payload := map[string]any{
		"data": map[string]any{
			"node": map[string]any{
				"items": map[string]any{
					"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
					"nodes":    nodes,
				},
			},
		},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func rulingSetStatusJSON(t *testing.T, it rulingTestItem, newStatus string) string {
	t.Helper()
	content := map[string]any{
		"title":     it.Title,
		"body":      it.Body,
		"contentId": it.ContentID,
	}
	if it.Kind == "ISSUE" {
		content["number"] = it.Number
		content["url"] = "https://github.com/" + it.Repo + "/issues/1"
		content["repository"] = map[string]any{"nameWithOwner": it.Repo}
		content["labels"] = map[string]any{"nodes": []any{}}
	}
	node := map[string]any{
		"id":         it.ID,
		"type":       it.Kind,
		"isArchived": false,
		"createdAt":  "2026-12-01T09:00:00Z",
		"content":    content,
		"status":     map[string]any{"name": newStatus},
	}
	if it.Size != "" {
		node["size"] = map[string]any{"name": it.Size}
	}
	if it.Lane != "" {
		node["lane"] = map[string]any{"text": it.Lane}
	}
	payload := map[string]any{
		"data": map[string]any{
			"updateProjectV2ItemFieldValue": map[string]any{
				"projectV2Item": node,
			},
		},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func rulingEnv(t *testing.T, adapterText string) (s *boardtest.Server, gh *fakeGitHub, sub string, jr *journal.Journal) {
	t.Helper()
	gh = newFakeGitHub(t)
	s = boardtest.New(t).
		On("Project", "project.json").
		On("UpdateDraft", "update-draft.json").
		On("UpdateIssue", "update-issue.json")
	oldAPI := boardAPI
	boardAPI = s.URL
	t.Cleanup(func() { boardAPI = oldAPI })
	oldNow := rulingNow
	rulingNow = func() time.Time { return time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { rulingNow = oldNow })
	_, sub = project(t, adapterText)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, _ = journal.New("")
	return
}

func readyBlockBody(extra string) string {
	return "Some context.\n\n```hyperion\ntype = \"feat\"\nclass = \"routine\"\nacceptance = [\"works\"]\npaths = [\"internal/export\"]\ndone_when = \"go test ./...\"\n" + extra + "```\n"
}

func TestRulingKindNeverWakeable(t *testing.T) {
	if err := foreman.ValidKind(foreman.KindRuling); err != nil {
		t.Fatalf("ValidKind(KindRuling): %v", err)
	}
	if foreman.IsWakeable(foreman.KindRuling) {
		t.Fatal("IsWakeable(KindRuling) = true, want false")
	}
	d, err := foreman.Decide(nil, foreman.KindRuling)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if d.Action != foreman.NeedsYou {
		t.Fatalf("Decide(ruling) = %q, want %q", d.Action, foreman.NeedsYou)
	}

	_, _, sub, jr := rulingEnv(t, goodAdapter)
	if _, err := foreman.RecordWake(jr, "acme-widgets", "PVTI_rul0001", foreman.KindRuling, "nope"); err == nil {
		t.Fatal("RecordWake(ruling) succeeded, want error")
	}
	if es, _ := jr.Read("acme-widgets", "PVTI_rul0001"); len(es) != 0 {
		t.Fatalf("RecordWake wrote journal entries: %+v", es)
	}

	code, out, errb := hyp("wake-decision", "-C", sub, "PVTI_rul0001", foreman.KindRuling)
	if code != 0 || out != "needs-you\n" {
		t.Fatalf("wake-decision ruling: code %d, out %q, err %q", code, out, errb)
	}
	code, _, errb = hyp("wake-decision", "-C", sub, "--record", "PVTI_rul0001", foreman.KindRuling)
	if code != 1 || !strings.Contains(errb, "not a failure a wake can fix") {
		t.Fatalf("wake-decision --record ruling: code %d, err %q", code, errb)
	}
}

func TestRulingSpecBlockClaimAndPromoteRefusals(t *testing.T) {
	// ParseSpec / SetSpec round-trip including multiline ruling.
	want := lane.Spec{
		Type:       "feat",
		Class:      lane.ClassRoutine,
		Acceptance: []string{"works"},
		Paths:      []string{"internal/export"},
		DoneWhen:   "go test ./...",
		Ruling:     "Use SQLite or Postgres?\nPrefer single-host if possible.",
	}
	body, err := lane.SetSpec("Summary.\n", want)
	if err != nil {
		t.Fatalf("SetSpec: %v", err)
	}
	got, found, err := lane.ParseSpec(body)
	if err != nil || !found || got.Ruling != want.Ruling {
		t.Fatalf("ParseSpec round-trip: found=%v err=%v ruling=%q", found, err, got.Ruling)
	}

	// Clearing ruling removes it from the block.
	want.Ruling = ""
	clearedBody, err := lane.SetSpec(body, want)
	if err != nil {
		t.Fatalf("SetSpec clear: %v", err)
	}
	if strings.Contains(clearedBody, "ruling =") {
		t.Fatalf("cleared block still contains ruling key:\n%s", clearedBody)
	}

	// Reject NUL byte and > 1000 bytes.
	if _, _, err := lane.ParseSpec("```hyperion\nruling = \"bad\\u0000question\"\n```\n"); err == nil || !strings.Contains(err.Error(), "NUL") {
		t.Fatalf("NUL ruling: err=%v, want NUL error", err)
	}
	tooLong := strings.Repeat("a", lane.MaxRuling+1)
	if _, _, err := lane.ParseSpec("```hyperion\nruling = \"" + tooLong + "\"\n```\n"); err == nil || !strings.Contains(err.Error(), "at most 1000") {
		t.Fatalf("too long ruling: err=%v, want length error", err)
	}

	// lane.Pick passes over a Ready item with an open ruling, even when attended.
	openItem := board.Item{
		ID:     "PVTI_rul0001",
		Kind:   board.KindIssue,
		Title:  "Needs a ruling",
		Body:   readyBlockBody("ruling = \"SQLite or Postgres?\"\n"),
		Status: board.Ready,
		Size:   "M",
	}
	for _, attended := range []bool{false, true} {
		_, err := lane.Pick(lane.PickInput{
			Items:                []board.Item{openItem},
			MaxLanes:             2,
			Attended:             attended,
			RequireReadyContract: true,
		})
		if err == nil || !strings.Contains(err.Error(), "open ruling: SQLite or Postgres?") {
			t.Fatalf("Pick(attended=%v): err=%v, want open ruling skip reason", attended, err)
		}
	}

	// changes.Build refuses to promote an Inbox item with a non-empty ruling to Ready.
	inboxItem := openItem
	inboxItem.Status = board.Inbox
	_, err = changes.Build(changes.Env{
		Items:       []board.Item{inboxItem},
		HasPriority: true,
		Sizes:       []string{"S", "M", "L"},
	}, changes.Set{
		Changes: []changes.Change{{
			Op:   changes.OpPromote,
			Item: inboxItem.ID,
			Said: "promote it",
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "open ruling: SQLite or Postgres?") {
		t.Fatalf("changes.Build promote with open ruling: err=%v, want open ruling refusal", err)
	}
}

func TestRulingNeedsYouOnIssueAndDraft(t *testing.T) {
	t.Run("issue in progress", func(t *testing.T) {
		s, gh, sub, jr := rulingEnv(t, goodAdapter)
		it := rulingTestItem{
			ID:        "PVTI_rul_iss1",
			Kind:      "ISSUE",
			ContentID: "I_rul_iss1",
			Title:     "feat(export): Add export",
			Body:      readyBlockBody(""),
			Status:    board.InProgress,
			Size:      "M",
			Lane:      "2",
			Repo:      "acme/widgets",
			Number:    31,
		}
		s.OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))
		s.OnRaw("SetStatus", http.StatusOK, rulingSetStatusJSON(t, it, board.NeedsYou))

		code, out, errb := hyp("needs-you", "-C", sub, "--kind", "ruling", "--reason", "Use SQLite or Postgres?", it.ID)
		if code != 0 {
			t.Fatalf("code %d, out %q, err %q", code, out, errb)
		}
		upd, ok := s.Last("UpdateIssue")
		if !ok {
			t.Fatal("expected UpdateIssue to write ruling into hyperion block")
		}
		if upd.Vars["issue"] != it.ContentID {
			t.Errorf("UpdateIssue issue=%v, want %s", upd.Vars["issue"], it.ContentID)
		}
		writtenBody, _ := upd.Vars["body"].(string)
		spec, found, err := lane.ParseSpec(writtenBody)
		if err != nil || !found || spec.Ruling != "Use SQLite or Postgres?" {
			t.Fatalf("written block: found=%v err=%v ruling=%q\nbody:\n%s", found, err, spec.Ruling, writtenBody)
		}
		set, ok := s.Last("SetStatus")
		if !ok || set.Vars["option"] != "opt_needs_you" {
			t.Fatalf("SetStatus: ok=%v vars=%v", ok, set.Vars)
		}
		wantComment := "/repos/acme/widgets/issues/31/comments hyperion: needs you (lane 2): ruling: Use SQLite or Postgres?"
		if len(gh.comments) != 1 || gh.comments[0] != wantComment {
			t.Fatalf("comments = %q, want [%q]", gh.comments, wantComment)
		}
		es, _ := jr.Read("acme-widgets", it.ID)
		if len(es) != 1 || es[0].Kind != lanerec.KindNeedsYou ||
			es[0].Fields["failure_kind"] != foreman.KindRuling ||
			es[0].Fields["reason"] != "Use SQLite or Postgres?" ||
			es[0].Fields["previous_status"] != board.InProgress ||
			es[0].Fields["commented"] != true {
			t.Fatalf("journal = %+v", es)
		}

		// Repeat call when already in Needs you with same ruling is a no-op.
		it.Status = board.NeedsYou
		it.Body = writtenBody
		s.Reset("Items").OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))
		beforeOps := len(s.Ops())
		code, out, errb = hyp("needs-you", "-C", sub, "--kind", "ruling", "--reason", "Use SQLite or Postgres?", it.ID)
		if code != 0 || !strings.Contains(out, "already in Needs you") {
			t.Fatalf("repeat: code %d, out %q, err %q", code, out, errb)
		}
		for _, op := range s.Ops()[beforeOps:] {
			if op == "UpdateIssue" || op == "SetStatus" {
				t.Errorf("repeat call performed unexpected write %s", op)
			}
		}
		if len(gh.comments) != 1 {
			t.Errorf("repeat call posted a second comment: %q", gh.comments)
		}
	})

	t.Run("draft without hyperion block", func(t *testing.T) {
		s, gh, sub, jr := rulingEnv(t, goodAdapter)
		it := rulingTestItem{
			ID:        "PVTI_rul_dr1",
			Kind:      "DRAFT_ISSUE",
			ContentID: "DI_rul_dr1",
			Title:     "Design question on caching",
			Body:      "Plain draft description.",
			Status:    board.Inbox,
		}
		s.OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))
		s.OnRaw("SetStatus", http.StatusOK, rulingSetStatusJSON(t, it, board.NeedsYou))

		code, out, errb := hyp("needs-you", "-C", sub, "--kind", "ruling", "--reason", "Cache in memory or on disk?", it.ID)
		if code != 0 {
			t.Fatalf("code %d, out %q, err %q", code, out, errb)
		}
		upd, ok := s.Last("UpdateDraft")
		if !ok || upd.Vars["draft"] != it.ContentID {
			t.Fatalf("UpdateDraft: ok=%v vars=%v", ok, upd.Vars)
		}
		writtenBody, _ := upd.Vars["body"].(string)
		spec, found, err := lane.ParseSpec(writtenBody)
		if err != nil || !found || spec.Ruling != "Cache in memory or on disk?" {
			t.Fatalf("written block: found=%v err=%v ruling=%q\nbody:\n%s", found, err, spec.Ruling, writtenBody)
		}
		if !strings.Contains(writtenBody, "Plain draft description.") {
			t.Errorf("draft prose lost:\n%s", writtenBody)
		}
		if len(gh.comments) != 0 {
			t.Errorf("unexpected issue comments for draft: %q", gh.comments)
		}
		es, _ := jr.Read("acme-widgets", it.ID)
		if len(es) != 1 || es[0].Fields["previous_status"] != board.Inbox || es[0].Fields["no_issue"] != true || es[0].Fields["commented"] != true {
			t.Fatalf("journal = %+v", es)
		}
	})

	t.Run("issue comment failure retry preserves previous_status", func(t *testing.T) {
		s, gh, sub, jr := rulingEnv(t, goodAdapter)
		gh.failComment = true
		it := rulingTestItem{
			ID:        "PVTI_rul_ret1",
			Kind:      "ISSUE",
			ContentID: "I_rul_ret1",
			Title:     "Retry ruling comment",
			Body:      readyBlockBody(""),
			Status:    board.Ready,
			Size:      "M",
			Repo:      "acme/widgets",
			Number:    42,
		}
		s.OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))
		s.OnRaw("SetStatus", http.StatusOK, rulingSetStatusJSON(t, it, board.NeedsYou))

		code, _, errb := hyp("needs-you", "-C", sub, "--kind", "ruling", "--reason", "Keep flag X?", it.ID)
		if code != 1 || !strings.Contains(errb, "is in Needs you, but its line was not posted") {
			t.Fatalf("first call: code %d, err %q", code, errb)
		}
		upd, _ := s.Last("UpdateIssue")
		it.Body, _ = upd.Vars["body"].(string)
		it.Status = board.NeedsYou

		// Retry after comment endpoint recovers.
		gh.failComment = false
		s.Reset("Items").OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))
		beforeOps := len(s.Ops())
		code, _, errb = hyp("needs-you", "-C", sub, "--kind", "ruling", "--reason", "Keep flag X?", it.ID)
		if code != 0 {
			t.Fatalf("retry: code %d, err %q", code, errb)
		}
		for _, op := range s.Ops()[beforeOps:] {
			if op == "UpdateIssue" || op == "SetStatus" {
				t.Errorf("retry performed unexpected %s", op)
			}
		}
		es, _ := jr.Read("acme-widgets", it.ID)
		if len(es) != 2 || es[1].Fields["previous_status"] != board.Ready || es[1].Fields["commented"] != true {
			t.Fatalf("journal after retry = %+v", es)
		}
	})
}

func TestRulingNeedsYouScanAndValidationRefusals(t *testing.T) {
	scanAdapter := goodAdapter + "scan = \"! grep -q SECRET\"\n"
	s, gh, sub, jr := rulingEnv(t, scanAdapter)
	it := rulingTestItem{
		ID:        "PVTI_rul_sc1",
		Kind:      "DRAFT_ISSUE",
		ContentID: "DI_rul_sc1",
		Title:     "Scan check",
		Body:      "Body",
		Status:    board.Inbox,
	}
	s.OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))

	// Blocked by commands.scan before touching the board.
	code, _, errb := hyp("needs-you", "-C", sub, "--kind", "ruling", "--reason", "Contains SECRET word?", it.ID)
	if code != 1 || !strings.Contains(errb, "commands.scan stopped") {
		t.Fatalf("scan refusal: code %d, err %q", code, errb)
	}
	if len(s.Ops()) != 0 {
		t.Fatalf("scan refusal still called board ops: %v", s.Ops())
	}

	// Too long question refused before touching the board.
	code, _, errb = hyp("needs-you", "-C", sub, "--kind", "ruling", "--reason", strings.Repeat("q", lane.MaxRuling+1), it.ID)
	if code != 1 || !strings.Contains(errb, "at most 1000") {
		t.Fatalf("long question: code %d, err %q", code, errb)
	}
	// NUL byte refused before touching the board.
	code, _, errb = hyp("needs-you", "-C", sub, "--kind", "ruling", "--reason", "bad\x00q", it.ID)
	if code != 1 || !strings.Contains(errb, "NUL") {
		t.Fatalf("NUL question: code %d, err %q", code, errb)
	}
	if len(s.Ops()) != 0 || len(gh.comments) != 0 {
		t.Fatalf("unexpected side effects: ops=%v comments=%v", s.Ops(), gh.comments)
	}
	if es, _ := jr.Read("acme-widgets", it.ID); len(es) != 0 {
		t.Fatalf("unexpected journal entries: %+v", es)
	}
}

func TestRulingAnswerRecordsBodyMovesBackAndJournals(t *testing.T) {
	t.Run("draft returns to Ready and second ruling appends under existing section", func(t *testing.T) {
		s, _, sub, jr := rulingEnv(t, goodAdapter)
		it := rulingTestItem{
			ID:        "PVTI_rul_ans1",
			Kind:      "DRAFT_ISSUE",
			ContentID: "DI_rul_ans1",
			Title:     "Storage choice",
			Body:      readyBlockBody("ruling = \"Use SQLite or Postgres?\"\n"),
			Status:    board.NeedsYou,
			Size:      "M",
		}
		s.OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))
		s.OnRaw("SetStatus", http.StatusOK, rulingSetStatusJSON(t, it, board.Ready))
		if _, err := jr.Append("acme-widgets", it.ID, lanerec.KindNeedsYou, map[string]any{
			"failure_kind":    foreman.KindRuling,
			"reason":          "Use SQLite or Postgres?",
			"previous_status": board.Ready,
			"commented":       true,
		}); err != nil {
			t.Fatal(err)
		}

		code, out, errb := hyp("ruling", "-C", sub, it.ID, "--answer", "Use SQLite for single-host simplicity.")
		if code != 0 {
			t.Fatalf("code %d, out %q, err %q", code, out, errb)
		}
		if !strings.Contains(out, "moved to Ready") {
			t.Errorf("stdout = %q, want mention of Ready", out)
		}
		// Verify body write happens BEFORE status move.
		ops := s.Ops()
		updIdx, moveIdx := -1, -1
		for i, op := range ops {
			if op == "UpdateDraft" && updIdx < 0 {
				updIdx = i
			}
			if op == "SetStatus" && moveIdx < 0 {
				moveIdx = i
			}
		}
		if updIdx < 0 || moveIdx < 0 || updIdx >= moveIdx {
			t.Fatalf("expected UpdateDraft before SetStatus, got ops %v", ops)
		}
		upd, _ := s.Last("UpdateDraft")
		body1, _ := upd.Vars["body"].(string)
		spec, found, err := lane.ParseSpec(body1)
		if err != nil || !found || spec.Ruling != "" || spec.DoneWhen != "go test ./..." {
			t.Fatalf("cleared spec: found=%v err=%v spec=%+v", found, err, spec)
		}
		wantSection := "## Rulings\n\n### 2026-12-19\n\n**Question:** Use SQLite or Postgres?\n\n**Answer:** Use SQLite for single-host simplicity.\n"
		if !strings.Contains(body1, wantSection) {
			t.Fatalf("body1 missing ruling section:\n%s", body1)
		}
		set, _ := s.Last("SetStatus")
		if set.Vars["option"] != "opt_ready" {
			t.Fatalf("SetStatus option = %v, want opt_ready", set.Vars["option"])
		}
		es, _ := jr.Read("acme-widgets", it.ID)
		if len(es) != 2 || es[1].Kind != lanerec.KindRuling ||
			es[1].Fields["question"] != "Use SQLite or Postgres?" ||
			es[1].Fields["answer"] != "Use SQLite for single-host simplicity." ||
			es[1].Fields["from_status"] != board.NeedsYou ||
			es[1].Fields["to_status"] != board.Ready {
			t.Fatalf("journal = %+v", es)
		}

		// Second ruling on the same item appends under the existing "## Rulings" heading.
		spec.Ruling = "Enable WAL mode?"
		bodyWithQ2, err := lane.SetSpec(body1, spec)
		if err != nil {
			t.Fatal(err)
		}
		it.Body = bodyWithQ2
		s.Reset("Items").OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))
		if _, err := jr.Append("acme-widgets", it.ID, lanerec.KindNeedsYou, map[string]any{
			"failure_kind":    foreman.KindRuling,
			"reason":          "Enable WAL mode?",
			"previous_status": board.Ready,
			"commented":       true,
		}); err != nil {
			t.Fatal(err)
		}
		rulingNow = func() time.Time { return time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC) }
		code, out, errb = hyp("ruling", "-C", sub, "--json", it.ID, "--answer", "Yes, enable WAL.")
		if code != 0 {
			t.Fatalf("second ruling: code %d, out %q, err %q", code, out, errb)
		}
		var res rulingResult
		if err := json.Unmarshal([]byte(out), &res); err != nil || res.ToStatus != board.Ready || res.Question != "Enable WAL mode?" || res.Answer != "Yes, enable WAL." {
			t.Fatalf("json result: err=%v res=%+v out=%q", err, res, out)
		}
		upd2, _ := s.Last("UpdateDraft")
		body2, _ := upd2.Vars["body"].(string)
		if strings.Count(body2, "## Rulings") != 1 {
			t.Fatalf("expected single ## Rulings heading, got:\n%s", body2)
		}
		if !strings.Contains(body2, "### 2026-12-19") || !strings.Contains(body2, "### 2026-12-20") || !strings.Contains(body2, "Yes, enable WAL.") {
			t.Fatalf("body2 missing both dated entries:\n%s", body2)
		}
	})

	t.Run("issue with --answer-file and In review return", func(t *testing.T) {
		s, _, sub, jr := rulingEnv(t, goodAdapter)
		it := rulingTestItem{
			ID:        "PVTI_rul_iss2",
			Kind:      "ISSUE",
			ContentID: "I_rul_iss2",
			Title:     "Review ruling",
			Body:      readyBlockBody("ruling = \"Keep legacy alias?\"\n"),
			Status:    board.NeedsYou,
			Size:      "S",
			Lane:      "1",
			Repo:      "acme/widgets",
			Number:    99,
		}
		s.OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))
		s.OnRaw("SetStatus", http.StatusOK, rulingSetStatusJSON(t, it, board.InReview))
		_, _ = jr.Append("acme-widgets", it.ID, lanerec.KindNeedsYou, map[string]any{
			"failure_kind":    foreman.KindRuling,
			"reason":          "Keep legacy alias?",
			"previous_status": board.InReview,
			"commented":       true,
		})

		ansPath := filepath.Join(t.TempDir(), "answer.txt")
		if err := os.WriteFile(ansPath, []byte("Drop the legacy alias.\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, errb := hyp("ruling", "-C", sub, "--answer-file", ansPath, it.ID)
		if code != 0 {
			t.Fatalf("code %d, out %q, err %q", code, out, errb)
		}
		if _, ok := s.Last("UpdateIssue"); !ok {
			t.Fatal("expected UpdateIssue")
		}
		set, _ := s.Last("SetStatus")
		if set.Vars["option"] != "opt_in_review" {
			t.Fatalf("SetStatus option = %v, want opt_in_review", set.Vars["option"])
		}
	})

	t.Run("stdin --answer-file -", func(t *testing.T) {
		s, _, sub, jr := rulingEnv(t, goodAdapter)
		it := rulingTestItem{
			ID:        "PVTI_rul_stdin",
			Kind:      "DRAFT_ISSUE",
			ContentID: "DI_rul_stdin",
			Title:     "Stdin ruling",
			Body:      readyBlockBody("ruling = \"Use flag?\"\n"),
			Status:    board.NeedsYou,
			Size:      "S",
		}
		s.OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))
		s.OnRaw("SetStatus", http.StatusOK, rulingSetStatusJSON(t, it, board.Inbox))
		_, _ = jr.Append("acme-widgets", it.ID, lanerec.KindNeedsYou, map[string]any{
			"failure_kind":    foreman.KindRuling,
			"reason":          "Use flag?",
			"previous_status": board.Inbox,
			"commented":       true,
		})
		var out, errb bytes.Buffer
		code := runWith([]string{"ruling", "-C", sub, "--answer-file", "-", it.ID}, strings.NewReader("Yes, add --flag.\n"), &out, &errb)
		if code != 0 {
			t.Fatalf("code %d, out %q, err %q", code, &out, &errb)
		}
		upd, _ := s.Last("UpdateDraft")
		if b, _ := upd.Vars["body"].(string); !strings.Contains(b, "Yes, add --flag.") {
			t.Fatalf("body = %q", b)
		}
	})
}

func TestRulingReturnStatusFallbacks(t *testing.T) {
	cases := []struct {
		name           string
		item           rulingTestItem
		journalEntries []journal.Entry
		wantStatus     string
		wantOption     string
	}{
		{
			name: "Ready without Ready contract falls back to Inbox",
			item: rulingTestItem{
				ID:        "PVTI_fb_1",
				Kind:      "DRAFT_ISSUE",
				ContentID: "DI_fb_1",
				Title:     "Missing size",
				Body:      readyBlockBody("ruling = \"Q1?\"\n"),
				Status:    board.NeedsYou,
				Size:      "", // Ready contract requires Size
			},
			journalEntries: []journal.Entry{{
				Kind: lanerec.KindNeedsYou,
				Fields: map[string]any{
					"failure_kind":    foreman.KindRuling,
					"reason":          "Q1?",
					"previous_status": board.Ready,
				},
			}},
			wantStatus: board.Inbox,
			wantOption: "opt_inbox",
		},
		{
			name: "cross-host without journal and no Lane fails closed to Inbox even when Ready contract met",
			item: rulingTestItem{
				ID:        "PVTI_fb_2",
				Kind:      "DRAFT_ISSUE",
				ContentID: "DI_fb_2",
				Title:     "Cross host no lane",
				Body:      readyBlockBody("ruling = \"Q2?\"\n"),
				Status:    board.NeedsYou,
				Size:      "M",
			},
			wantStatus: board.Inbox,
			wantOption: "opt_inbox",
		},
		{
			name: "cross-host without journal with Lane moves to In progress",
			item: rulingTestItem{
				ID:        "PVTI_fb_3",
				Kind:      "ISSUE",
				ContentID: "I_fb_3",
				Title:     "Cross host with lane",
				Body:      readyBlockBody("ruling = \"Q3?\"\n"),
				Status:    board.NeedsYou,
				Size:      "M",
				Lane:      "2",
				Repo:      "acme/widgets",
				Number:    77,
			},
			wantStatus: board.InProgress,
			wantOption: "opt_in_progress",
		},
		{
			name: "journal-only ruling without block field answers using journal reason",
			item: rulingTestItem{
				ID:        "PVTI_fb_4",
				Kind:      "DRAFT_ISSUE",
				ContentID: "DI_fb_4",
				Title:     "Journal only",
				Body:      "Plain draft with no hyperion block.",
				Status:    board.NeedsYou,
			},
			journalEntries: []journal.Entry{{
				Kind: lanerec.KindNeedsYou,
				Fields: map[string]any{
					"failure_kind":    foreman.KindRuling,
					"reason":          "Question from journal only?",
					"previous_status": board.Inbox,
				},
			}},
			wantStatus: board.Inbox,
			wantOption: "opt_inbox",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, sub, jr := rulingEnv(t, goodAdapter)
			s.OnRaw("Items", http.StatusOK, rulingItemsJSON(t, tc.item))
			s.OnRaw("SetStatus", http.StatusOK, rulingSetStatusJSON(t, tc.item, tc.wantStatus))
			for _, e := range tc.journalEntries {
				if _, err := jr.Append("acme-widgets", tc.item.ID, e.Kind, e.Fields); err != nil {
					t.Fatal(err)
				}
			}
			code, out, errb := hyp("ruling", "-C", sub, tc.item.ID, "--answer", "Decided.")
			if code != 0 {
				t.Fatalf("code %d, out %q, err %q", code, out, errb)
			}
			set, ok := s.Last("SetStatus")
			if !ok || set.Vars["option"] != tc.wantOption {
				t.Fatalf("SetStatus: ok=%v vars=%v, want option %s", ok, set.Vars, tc.wantOption)
			}
			es, _ := jr.Read("acme-widgets", tc.item.ID)
			last := es[len(es)-1]
			if last.Kind != lanerec.KindRuling || last.Fields["to_status"] != tc.wantStatus || last.Fields["from_status"] != board.NeedsYou {
				t.Fatalf("last journal entry = %+v", last)
			}
		})
	}
}

func TestRulingRefusals(t *testing.T) {
	scanAdapter := goodAdapter + "scan = \"! grep -q FORBIDDEN\"\n"

	t.Run("not in Needs you", func(t *testing.T) {
		s, _, sub, _ := rulingEnv(t, goodAdapter)
		it := rulingTestItem{
			ID:        "PVTI_ref_1",
			Kind:      "DRAFT_ISSUE",
			ContentID: "DI_ref_1",
			Title:     "Still Ready",
			Body:      readyBlockBody("ruling = \"Open?\"\n"),
			Status:    board.Ready,
			Size:      "M",
		}
		s.OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))
		code, _, errb := hyp("ruling", "-C", sub, it.ID, "--answer", "Yes.")
		if code != 1 || !strings.Contains(errb, "not Needs you") {
			t.Fatalf("code %d, err %q", code, errb)
		}
		for _, op := range s.Ops() {
			if op == "UpdateDraft" || op == "SetStatus" {
				t.Errorf("refusal performed write %s", op)
			}
		}
	})

	t.Run("in Needs you for non-ruling kind", func(t *testing.T) {
		s, _, sub, jr := rulingEnv(t, goodAdapter)
		it := rulingTestItem{
			ID:        "PVTI_ref_2",
			Kind:      "ISSUE",
			ContentID: "I_ref_2",
			Title:     "CI failed",
			Body:      readyBlockBody(""),
			Status:    board.NeedsYou,
			Repo:      "acme/widgets",
			Number:    55,
		}
		s.OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))
		_, _ = jr.Append("acme-widgets", it.ID, lanerec.KindNeedsYou, map[string]any{
			"failure_kind": "ci_failed",
			"reason":       "tests red",
		})
		code, _, errb := hyp("ruling", "-C", sub, it.ID, "--answer", "Yes.")
		if code != 1 || !strings.Contains(errb, `kind "ci_failed", not ruling`) {
			t.Fatalf("code %d, err %q", code, errb)
		}
		for _, op := range s.Ops() {
			if op == "UpdateIssue" || op == "SetStatus" {
				t.Errorf("refusal performed write %s", op)
			}
		}
	})

	t.Run("in Needs you after previous ruling already answered", func(t *testing.T) {
		s, _, sub, jr := rulingEnv(t, goodAdapter)
		it := rulingTestItem{
			ID:        "PVTI_ref_3",
			Kind:      "DRAFT_ISSUE",
			ContentID: "DI_ref_3",
			Title:     "Already answered",
			Body:      readyBlockBody(""),
			Status:    board.NeedsYou,
		}
		s.OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))
		_, _ = jr.Append("acme-widgets", it.ID, lanerec.KindNeedsYou, map[string]any{
			"failure_kind": foreman.KindRuling,
			"reason":       "Old question?",
		})
		_, _ = jr.Append("acme-widgets", it.ID, lanerec.KindRuling, map[string]any{
			"question":    "Old question?",
			"answer":      "Old answer.",
			"from_status": board.NeedsYou,
			"to_status":   board.Inbox,
		})
		code, _, errb := hyp("ruling", "-C", sub, it.ID, "--answer", "Again?")
		if code != 1 || !strings.Contains(errb, "not awaiting a ruling") {
			t.Fatalf("code %d, err %q", code, errb)
		}
	})

	t.Run("answer validation, scan, and hyperion block injection", func(t *testing.T) {
		s, _, sub, _ := rulingEnv(t, scanAdapter)
		it := rulingTestItem{
			ID:        "PVTI_ref_4",
			Kind:      "DRAFT_ISSUE",
			ContentID: "DI_ref_4",
			Title:     "Answer checks",
			Body:      readyBlockBody("ruling = \"Which way?\"\n"),
			Status:    board.NeedsYou,
			Size:      "M",
		}
		s.OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))

		// Empty answer.
		if code, _, errb := hyp("ruling", "-C", sub, it.ID, "--answer", "   "); code != 1 || !strings.Contains(errb, "empty") {
			t.Fatalf("empty answer: code %d, err %q", code, errb)
		}
		// NUL byte.
		if code, _, errb := hyp("ruling", "-C", sub, it.ID, "--answer", "ok\x00no"); code != 1 || !strings.Contains(errb, "NUL") {
			t.Fatalf("NUL answer: code %d, err %q", code, errb)
		}
		// > 4000 bytes.
		if code, _, errb := hyp("ruling", "-C", sub, it.ID, "--answer", strings.Repeat("x", maxRulingAnswer+1)); code != 1 || !strings.Contains(errb, "at most 4000") {
			t.Fatalf("too long answer: code %d, err %q", code, errb)
		}
		// Stopped by commands.scan.
		if code, _, errb := hyp("ruling", "-C", sub, it.ID, "--answer", "Has FORBIDDEN text"); code != 1 || !strings.Contains(errb, "commands.scan stopped") {
			t.Fatalf("scan answer: code %d, err %q", code, errb)
		}
		// Attempting to inject a hyperion block via answer.
		if code, _, errb := hyp("ruling", "-C", sub, it.ID, "--answer", "Sure:\n```hyperion\nclass = \"routine\"\n```"); code != 1 || !strings.Contains(errb, "alter the item's hyperion block") {
			t.Fatalf("block injection: code %d, err %q", code, errb)
		}
		for _, op := range s.Ops() {
			if op == "UpdateDraft" || op == "SetStatus" {
				t.Errorf("refusal performed write %s", op)
			}
		}
	})

	t.Run("bad usage exits 2", func(t *testing.T) {
		_, _, sub, _ := rulingEnv(t, goodAdapter)
		for _, args := range [][]string{
			{},
			{"PVTI_ref_1"},
			{"--answer", "yes"},
			{"--answer", "yes", "--answer-file", "-", "PVTI_ref_1"},
			{"--answer", "yes", "PVTI_a", "PVTI_b"},
		} {
			if code, _, _ := hyp(append([]string{"ruling", "-C", sub}, args...)...); code != 2 {
				t.Errorf("args %v: code %d, want 2", args, code)
			}
		}
	})
}

func TestRulingAppendSectionAndPreviousStatus(t *testing.T) {
	// Inserts before a following ## section when ## Rulings is not last.
	body := "Intro.\n\n## Rulings\n\n### 2026-12-18\n\n**Question:** Q1\n\n**Answer:** A1\n\n## Notes\n\nKeep me.\n"
	got := appendRulingSection(body, "2026-12-19", "Q2", "A2")
	want := "Intro.\n\n## Rulings\n\n### 2026-12-18\n\n**Question:** Q1\n\n**Answer:** A1\n\n### 2026-12-19\n\n**Question:** Q2\n\n**Answer:** A2\n\n## Notes\n\nKeep me.\n"
	if got != want {
		t.Fatalf("appendRulingSection before next heading:\ngot:\n%s\nwant:\n%s", got, want)
	}

	// Ignores ## Rulings inside a fenced code block.
	fenced := "Example:\n\n```markdown\n## Rulings\n```\n"
	gotFenced := appendRulingSection(fenced, "2026-12-19", "Q", "A")
	if strings.Count(gotFenced, "## Rulings") != 2 || !strings.HasSuffix(gotFenced, "## Rulings\n\n### 2026-12-19\n\n**Question:** Q\n\n**Answer:** A\n") {
		t.Fatalf("appendRulingSection with fenced heading:\n%s", gotFenced)
	}

	// Non-ruling needs-you also records previous_status.
	s, _, sub, jr := rulingEnv(t, goodAdapter)
	it := rulingTestItem{
		ID:        "PVTI_prev_1",
		Kind:      "ISSUE",
		ContentID: "I_prev_1",
		Title:     "Non-ruling needs-you",
		Body:      readyBlockBody(""),
		Status:    board.InProgress,
		Lane:      "1",
		Repo:      "acme/widgets",
		Number:    88,
	}
	s.OnRaw("Items", http.StatusOK, rulingItemsJSON(t, it))
	s.OnRaw("SetStatus", http.StatusOK, rulingSetStatusJSON(t, it, board.NeedsYou))
	if code, _, errb := hyp("needs-you", "-C", sub, "--kind", "ci_failed", "--reason", "red tests", it.ID); code != 0 {
		t.Fatalf("needs-you ci_failed: code %d, err %q", code, errb)
	}
	es, _ := jr.Read("acme-widgets", it.ID)
	if len(es) != 1 || es[0].Fields["previous_status"] != board.InProgress {
		t.Fatalf("journal = %+v, want previous_status %q", es, board.InProgress)
	}
}
