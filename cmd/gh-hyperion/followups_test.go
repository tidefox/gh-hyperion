package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/opbrief"
)

func followUpEnv(t *testing.T, adapter string) (*claimEnv, []opbrief.FollowUp) {
	t.Helper()
	e := newClaimEnv(t, adapter, "claim-items.json", func(s *boardtest.Server) {
		s.On("AddDraft", "add-draft.json").On("SetStatus", "set-status-inbox.json")
	})
	for _, en := range []struct {
		kind   string
		fields map[string]any
	}{
		{lanerec.KindClaim, nil},
		{lanerec.KindPush, map[string]any{"pr": 12, "url": "https://github.com/acme/widgets/pull/12",
			"summary": "## Follow-ups\n- **Retries:** `Export` gives up at once. It could wait.\n- FORBIDDEN word\n"}},
		{lanerec.KindClose, nil},
	} {
		if _, err := e.jr.Append("acme-widgets", "PVTI_done", en.kind, en.fields); err != nil {
			t.Fatal(err)
		}
	}
	code, out, errb := hyp("follow-ups", "-C", e.root, "--json")
	var fs []opbrief.FollowUp
	if err := json.Unmarshal([]byte(out), &fs); code != 0 || err != nil || len(fs) != 2 {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	return e, fs
}

func TestFollowUpsAddAndDrop(t *testing.T) {
	e, fs := followUpEnv(t, claimAdapter)
	if code, _, errb := hyp("follow-ups", "drop", "-C", e.root, fs[0].ID, "nope"); code != 1 || !strings.Contains(errb, "nothing was changed") {
		t.Fatalf("an unknown id: code %d, err %q", code, errb)
	}
	code, out, errb := hyp("follow-ups", "add", "-C", e.root, fs[0].ID)
	if code != 0 || !strings.Contains(out, fs[0].ID+" added to Inbox as ") {
		t.Fatalf("add: code %d, out %q, err %q", code, out, errb)
	}
	found := false
	for _, r := range e.s.Requests() {
		if r.Op == "AddDraft" {
			found = true
			title, _ := r.Vars["title"].(string)
			body, _ := r.Vars["body"].(string)
			if title != "Retries: Export gives up at once" || !strings.Contains(body, "It could wait.") || !strings.Contains(body, "/pull/12") {
				t.Errorf("draft %q\n%s", title, body)
			}
		}
	}
	if !found {
		t.Error("no draft was added")
	}
	if code, _, errb := hyp("follow-ups", "drop", "-C", e.root, fs[1].ID); code != 0 {
		t.Fatalf("drop: code %d, err %q", code, errb)
	}
	if _, out, _ := hyp("follow-ups", "-C", e.root); !strings.Contains(out, "No follow-ups wait") {
		t.Errorf("answered ones are still listed: %q", out)
	}
	for _, args := range [][]string{{"add"}, {"drop"}, {"what"}} {
		if code, _, _ := hyp(append([]string{"follow-ups"}, args...)...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
}

func TestFollowUpsAddIsScannedAndNotForLanes(t *testing.T) {
	e, fs := followUpEnv(t, strings.Replace(claimAdapter, "[commands]\n", "[commands]\nscan = \"grep -q FORBIDDEN && exit 1; exit 0\"\n", 1))
	if code, _, errb := hyp("follow-ups", "add", "-C", e.root, fs[0].ID, fs[1].ID); code != 1 || !strings.Contains(errb, "commands.scan") {
		t.Fatalf("code %d, err %q", code, errb)
	}
	for _, r := range e.s.Requests() {
		if r.Op == "AddDraft" {
			t.Fatal("a draft was added before the scan passed")
		}
	}
	wt := filepath.Join(t.TempDir(), "lane")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(e.root, ".hyperion.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".hyperion.toml"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := lanerec.Save(e.jr, lane.Info{Project: "acme-widgets", Item: "PVTI_x", Worktree: wt, Root: e.root}); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := hyp("follow-ups", "drop", "-C", wt, fs[0].ID); code != 1 || !strings.Contains(errb, "lane's worktree") {
		t.Fatalf("from a lane: code %d, err %q", code, errb)
	}
}

func TestPushKeepsTheSummaryForFollowUpsAndTheBriefListsThem(t *testing.T) {
	laneDir, jr, _ := reviewLane(t, "")
	writeSummaryFile(t, laneDir, "Did it.\n\n## Follow-ups\n- Retry the export\n")
	pushOK(t, "-C", laneDir)
	if _, err := jr.Append("acme-widgets", "PVTI_x", lanerec.KindClose, nil); err != nil {
		t.Fatal(err)
	}
	fs, err := opbrief.FollowUps(jr, "acme-widgets")
	if err != nil || len(fs) != 1 || fs[0].Text != "Retry the export" || fs[0].PR != 5 {
		t.Fatalf("follow-ups %+v, %v", fs, err)
	}

	e := newNextEnv(t)
	e.setItems()
	if out, _ := e.brief(); strings.Contains(out, "Follow-ups") {
		t.Errorf("a brief with none has the section:\n%s", out)
	}
	for _, en := range []string{lanerec.KindClaim, lanerec.KindPush, lanerec.KindClose} {
		if _, err := e.jr.Append("acme-widgets", "PVTI_y", en, map[string]any{"pr": 9, "summary": "## Follow-ups\n- Retry the import\n"}); err != nil {
			t.Fatal(err)
		}
	}
	out, _ := e.brief()
	if !strings.Contains(out, "PR #9  Retry the import") || !strings.Contains(out, "hyp follow-ups add <id>") {
		t.Errorf("the brief lacks the follow-up:\n%s", out)
	}
	if _, b := e.brief("--json"); b.FollowUpsTotal != 1 || len(b.FollowUps) != 1 {
		t.Errorf("json: %+v of %d", b.FollowUps, b.FollowUpsTotal)
	}
}
