package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func init() {
	// A test has no board: the paths of a lane's item are unknown unless it says otherwise.
	predictedPaths = func(context.Context, lanerec.Info) ([]string, error) { return nil, nil }
}

// strayLane is a lane whose branch changed the files named, with predicted paths want.
func strayLane(t *testing.T, want []string, files ...string) (dir string, jr *journal.Journal, api *fakeAPI) {
	t.Helper()
	dir, _, api = setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, _ = journal.New("")
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x", Worktree: dir, Root: prePRProject(t, ""), Base: "main"}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "feat: change files")
	passHead(t, jr, rec.Project, rec.Item, dir)
	old := predictedPaths
	predictedPaths = func(context.Context, lanerec.Info) ([]string, error) { return want, nil }
	t.Cleanup(func() { predictedPaths = old })
	return dir, jr, api
}

func pushedStrays(t *testing.T, jr *journal.Journal) []any {
	t.Helper()
	es, err := jr.Read("acme-widgets", "PVTI_x")
	es = nonVerifyEntries(es)
	if err != nil || len(es) != 1 || es[0].Kind != lanerec.KindPush {
		t.Fatalf("journal %+v, %v", es, err)
	}
	s, _ := es[0].Fields["stray_files"].([]any)
	return s
}

// A diff inside the predicted paths, a file or a directory, adds no stray lines.
func TestPushWithNoStraysAddsNothing(t *testing.T) {
	dir, jr, api := strayLane(t, []string{"cmd/app/main.go", "docs"}, "cmd/app/main.go", "docs/a/b.md")
	code, out, errb := pushRun("-C", dir)
	if code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, out, errb)
	}
	if body, _ := api.created["body"].(string); strings.Contains(body, "predicted paths") || strings.Contains(body, "stray") {
		t.Errorf("body %q", body)
	}
	if s := pushedStrays(t, jr); len(s) != 0 {
		t.Errorf("journal strays %v", s)
	}
}

// Two files outside the predicted paths are listed in the body and the journal, and the push
// still goes through.
func TestPushNamesTwoStrays(t *testing.T) {
	dir, jr, api := strayLane(t, []string{"cmd/app"}, "cmd/app/main.go", "cmd/appx/odd.go", "README.md")
	code, out, errb := pushRun("-C", dir)
	if code != 0 || !strings.Contains(out, "opened #5") {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, out, errb)
	}
	body, _ := api.created["body"].(string)
	for _, line := range []string{"Files outside the predicted paths (2):", "- stray: `\"README.md\"`", "- stray: `\"cmd/appx/odd.go\"`"} {
		if !strings.Contains(body, line) {
			t.Errorf("body lacks %q:\n%s", line, body)
		}
	}
	if strings.Contains(body, "main.go") {
		t.Errorf("body names a predicted file:\n%s", body)
	}
	if s := pushedStrays(t, jr); len(s) != 2 || s[0] != "README.md" || s[1] != "cmd/appx/odd.go" {
		t.Errorf("journal strays %v", s)
	}
}

// An item that predicts no paths, or paths that cannot be read, never stops the push.
func TestPushStrayCheckNeverStopsAPush(t *testing.T) {
	dir, jr, api := strayLane(t, nil, "anything.go")
	if code, out, errb := pushRun("-C", dir); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, out, errb)
	}
	if s := pushedStrays(t, jr); len(s) != 0 || strings.Contains(api.created["body"].(string), "predicted") {
		t.Errorf("strays %v for an unpredicted item", s)
	}
}

func TestPushStrayReadFailureIsAWarning(t *testing.T) {
	dir, _, _ := strayLane(t, nil, "anything.go")
	predictedPaths = func(context.Context, lanerec.Info) ([]string, error) { return nil, os.ErrPermission }
	code, out, errb := pushRun("-C", dir)
	if code != 0 || !strings.Contains(errb, "files outside the predicted paths were not checked") {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, out, errb)
	}
}

// A file name is shown quoted and cannot break out of its code span.
func TestWithStraysQuotesNamesAndCapsTheList(t *testing.T) {
	got := withStrays("body\n", []string{"a`b\nc.go"})
	if want := "body\n\nFiles outside the predicted paths (1):\n- stray: `\"a'b\\nc.go\"`\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	var many []string
	for i := 0; i < maxStrayLines+3; i++ {
		many = append(many, "f"+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	got = withStrays("", many)
	if n := strings.Count(got, "- stray:"); n != maxStrayLines || !strings.Contains(got, "- and 3 more") {
		t.Errorf("%d listed:\n%s", n, got)
	}
	if withStrays("keep", nil) != "keep" {
		t.Error("a push with no strays changed the body")
	}
}

// hyp brief --me shows how many files strayed for a lane that has any, from its latest push.
func TestBriefMeShowsStrayCount(t *testing.T) {
	e := newNextEnv(t)
	e.setItems(boardIssue("PVTI_lane0002", board.InProgress, "feat(export): Add widget export", "```hyperion\npaths = [\"internal/export\"]\n```\n", "P1", "2", 31))
	wt := filepath.Join(t.TempDir(), "wt")
	if _, err := lane.Git(context.Background(), e.root, "worktree", "add", "-q", "-b", "feat/add-widget-export", wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.jr.Append("acme-widgets", "PVTI_lane0002", lanerec.KindClaim, map[string]any{"worktree": wt, "branch": "feat/add-widget-export", "lane": "2"}); err != nil {
		t.Fatal(err)
	}
	if err := hook.WriteBeat(e.jr, lanerec.Info{Project: "acme-widgets", Item: "PVTI_lane0002"}, hook.Beat{Time: e.now, Event: "Stop"}); err != nil {
		t.Fatal(err)
	}
	if out, b := e.brief("--json", "--peek"); len(b.Lanes) != 1 || b.Lanes[0].StrayFiles != 0 || strings.Contains(out, "outside predicted") {
		t.Fatalf("a lane with no push: %+v\n%s", b.Lanes, out)
	}
	push := func(strays ...string) {
		t.Helper()
		f := map[string]any{"sha": "abc", "branch": "feat/add-widget-export", "pr": 7}
		if len(strays) > 0 {
			f["stray_files"] = strays
		}
		if _, err := e.jr.Append("acme-widgets", "PVTI_lane0002", lanerec.KindPush, f); err != nil {
			t.Fatal(err)
		}
	}
	push("a.go", "b.go")
	out, b := e.brief("--json", "--peek")
	if len(b.Lanes) != 1 || b.Lanes[0].StrayFiles != 2 {
		t.Fatalf("lanes %+v", b.Lanes)
	}
	if text, _ := e.brief("--peek"); !strings.Contains(text, "2 outside predicted paths") {
		t.Errorf("text brief lacks the count:\n%s", text)
	}
	_ = out
	// A later push inside the paths clears it.
	push()
	if _, b = e.brief("--json", "--peek"); b.Lanes[0].StrayFiles != 0 {
		t.Errorf("lanes %+v", b.Lanes)
	}
}
