package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/planner"
)

// checkAdapter runs hyp adapter check on an adapter that is goodAdapter plus extra.
func checkAdapter(t *testing.T, extra string) (code int, out string, root string) {
	t.Helper()
	noBoardToken(t)
	overlayHost(t)
	root, sub := project(t, goodAdapter+extra)
	var o, e bytes.Buffer
	code = run([]string{"adapter", "check", "-C", sub}, &o, &e)
	return code, o.String() + e.String(), root
}

func TestAdapterCheckReviewerDefaultsToNoneAndSaysSo(t *testing.T) {
	code, out, _ := checkAdapter(t, "")
	if code != 0 || !strings.Contains(out, "reviewer: none (default)\n") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestAdapterCheckReviewerNoneSetInTheFileNamesTheFile(t *testing.T) {
	code, out, root := checkAdapter(t, "\n[review]\nreviewer = \"none\"\n")
	want := "reviewer: none (" + filepath.Join(root, ".hyperion.toml") + ")\n"
	if code != 0 || !strings.Contains(out, want) {
		t.Fatalf("code %d, want %q in\n%s", code, want, out)
	}
}

func TestAdapterCheckReviewerHarnessAndModel(t *testing.T) {
	code, out, root := checkAdapter(t, "\n[review]\nreviewer = \"claude:acme-reviewer-model\"\n")
	want := "reviewer: claude:acme-reviewer-model (" + filepath.Join(root, ".hyperion.toml") + ")\n"
	if code != 0 || !strings.Contains(out, want) {
		t.Fatalf("code %d, want %q in\n%s", code, want, out)
	}
}

func TestAdapterCheckRefusesAnythingElseForTheReviewer(t *testing.T) {
	for _, v := range []string{"", "off", "None", "claude", "claude:", ":model", "gpt:model", "claude:a:b", "claude: model", "none:model"} {
		code, out, _ := checkAdapter(t, "\n[review]\nreviewer = \""+v+"\"\n")
		if code != 1 || !strings.Contains(out, "review.reviewer") {
			t.Errorf("reviewer = %q: code %d, want 1 naming review.reviewer\n%s", v, code, out)
		}
	}
	code, out, _ := checkAdapter(t, "\n[review]\nreviewer = 3\n")
	if code == 0 {
		t.Errorf("reviewer = 3 was accepted:\n%s", out)
	}
}

func TestAdapterCheckRefusesTheRetiredReviewerModel(t *testing.T) {
	code, out, _ := checkAdapter(t, "\n[reviewer]\nmodel = \"acme-reviewer-model\"\n")
	if code != 1 || !strings.Contains(out, "reviewer.model") || !strings.Contains(out, "review") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestDoctorPrintsTheReviewerSettingAndWhereItCameFrom(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	code, out := doctor(t, lane)
	if code != 0 || !strings.Contains(out, "info  tier M reviewer: none (default)\n") {
		t.Fatalf("code %d\n%s", code, out)
	}

	path, err := adapter.Find(lane)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, "\n[review]\nreviewer = \"claude:acme-reviewer-model\"\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out = doctor(t, lane)
	want := "info  tier M reviewer: claude:acme-reviewer-model (" + path + ")\n"
	if code != 0 || !strings.Contains(out, want) {
		t.Fatalf("code %d, want %q in\n%s", code, want, out)
	}
}

func TestOffReviewerJournalsASkipAndTheLaneIsPushed(t *testing.T) {
	e, head := reviewedLane(t, claimAdapter) // the adapter says nothing: the default, "none"
	rv := &scriptedReviewer{out: blockingAnswer()}
	useReviewer(t, rv)

	s := e.tick(t, "alive", "done\n")
	if s.Action != foreman.ActReviewer || !strings.Contains(s.Reason, "reviewer is off") {
		t.Fatalf("tick = %s (%s), want the step that journals the skip, saying it is off", s.Action, s.Reason)
	}
	res, _, code := e.reviewer(t)
	if code != 0 || res.Outcome != "skipped" || res.Why != "off" || len(rv.calls) != 0 {
		t.Fatalf("review = %+v, code %d, calls %d", res, code, len(rv.calls))
	}
	got := journaled(e, lanerec.KindReviewerSkipped)
	if len(got) != 1 || got[0]["sha"] != head || got[0]["why"] != "off" || got[0]["called"] != false {
		t.Fatalf("journal = %+v", got)
	}
	if _, has := got[0]["model"]; has {
		t.Errorf("a skipped-off review names a model: %+v", got[0])
	}
	if s := e.tick(t, "alive", "done\n"); s.Action != foreman.ActPush {
		t.Errorf("tick after the skip = %s, want push", s.Action)
	}
	// A head is skipped once.
	if res, _, _ := e.reviewer(t); res.Outcome != "already" {
		t.Errorf("second run = %+v, want already", res)
	}
}

func TestOnReviewerIsNotSkippedAsOff(t *testing.T) {
	e, _ := reviewedLane(t, reviewerAdapter)
	rv := &scriptedReviewer{out: blockingAnswer()}
	useReviewer(t, rv)
	if res, _, code := e.reviewer(t); code != 0 || res.Why == planner.SkipOff || len(rv.calls) != 1 {
		t.Fatalf("review = %+v, code %d, calls %d", res, code, len(rv.calls))
	}
}

// tickPast ticks a lane and, when the plan is the reviewer step, runs it and ticks again:
// with the reviewer off (the default) that step only journals a skip.
func tickPast(t *testing.T, e *laneEnvT, pane, screen string) foreman.Step {
	t.Helper()
	s := e.tick(t, pane, screen)
	if s.Action == foreman.ActReviewer {
		if _, errb, code := e.reviewer(t); code != 0 {
			t.Fatalf("reviewer: code %d, stderr %q", code, errb)
		}
		s = e.tick(t, pane, screen)
	}
	return s
}
