package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
)

func mustJournal(t *testing.T) *journal.Journal {
	t.Helper()
	jr, err := journal.New("")
	if err != nil {
		t.Fatal(err)
	}
	return jr
}

var acme = push.Remote{Owner: "acme", Repo: "widgets"}

func TestComposeBody(t *testing.T) {
	lane := lanerec.Info{Project: "acme-widgets", Lane: "2", Ref: "acme/widgets#38", Title: "Fix #9 and closes #10"}
	cases := []struct {
		name  string
		rec   lanerec.Info
		given string
		want  string // the whole body; "contains" checks are in the cases below
	}{
		{"no body", lane, "",
			"Closes acme/widgets#38\n\nLane 2 of acme-widgets, for acme/widgets#38.\n"},
		{"blank body counts as none", lane, " \n\n",
			"Closes acme/widgets#38\n\nLane 2 of acme-widgets, for acme/widgets#38.\n"},
		{"the repository is matched without regard to case", lanerec.Info{Project: "p", Lane: "1", Ref: "Acme/Widgets#7"}, "",
			"Closes Acme/Widgets#7\n\nLane 1 of p, for Acme/Widgets#7.\n"},
		{"an issue in another repository gets no keyword", lanerec.Info{Project: "p", Lane: "1", Ref: "acme/other#7"}, "",
			"Lane 1 of p, for acme/other#7.\n"},
		{"a draft has no ref and gets no keyword", lanerec.Info{Project: "p", Lane: "1"}, "",
			"Lane 1 of p.\n"},
		{"a ref that is not a number gets no keyword", lanerec.Info{Project: "p", Lane: "1", Ref: "acme/widgets#x"}, "",
			"Lane 1 of p, for acme/widgets#x.\n"},
		{"a given body gets the keyword added", lane, "Adds a widget.\n",
			"Adds a widget.\n\nCloses acme/widgets#38\n"},
		{"a given body with the keyword is kept", lane, "Adds a widget.\n\nFixes #38\n", "Adds a widget.\n\nFixes #38\n"},
		{"the keyword may be spelled any way GitHub reads", lane, "resolved: acme/widgets#38", "resolved: acme/widgets#38"},
		{"the keyword may name the issue by URL", lane, "Closes https://github.com/acme/widgets/issues/38", "Closes https://github.com/acme/widgets/issues/38"},
		{"a keyword for another issue is not this one's", lane, "Closes #380\nCloses acme/other#38\n",
			"Closes #380\nCloses acme/other#38\n\nCloses acme/widgets#38\n"},
		{"a mention without a keyword is not one", lane, "Part of #38\n", "Part of #38\n\nCloses acme/widgets#38\n"},
		{"a given body for a lane with no issue is kept", lanerec.Info{Project: "p", Lane: "1"}, "Adds a widget.", "Adds a widget."},
	}
	for _, c := range cases {
		if got := composeBody(c.rec, acme, c.given); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	// The item's title is the issue's text, which anyone may have written: it never reaches
	// the body, where it could close another issue.
	if got := composeBody(lane, acme, ""); strings.Contains(got, "#9") || strings.Contains(got, "#10") {
		t.Errorf("the title reached the body: %q", got)
	}
}

// A lane's pull request names its issue with a closing keyword, so merging it closes the
// issue; a pull request that is already open is not touched by a later push.
func TestPushWritesTheIssueIntoTheBody(t *testing.T) {
	laneDir, _, api := setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr := mustJournal(t)
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x", Lane: "1", Ref: "acme/widgets#38", Worktree: laneDir, Root: prePRProject(t, "")}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	passHead(t, jr, rec.Project, rec.Item, laneDir)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	body, _ := api.created["body"].(string)
	if !strings.Contains(body, "Closes acme/widgets#38") || !strings.Contains(body, "Lane 1") {
		t.Fatalf("body %q", body)
	}

	// A second push finds the pull request open and makes no write to it.
	api.created = nil
	out.Reset()
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 || !strings.Contains(out.String(), "updated #5") {
		t.Fatalf("second push: code %d, out %q, err %q", code, &out, &errb)
	}
	if api.created != nil {
		t.Fatalf("an open pull request was written: %v", api.created)
	}
}

func TestPushKeepsABodyFileAndAddsTheKeyword(t *testing.T) {
	for _, c := range []struct{ name, file, want string }{
		{"without the keyword", "Adds a widget.\n", "Adds a widget.\n\nCloses acme/widgets#38\n"},
		{"with the keyword", "Adds a widget.\n\nCloses #38\n", "Adds a widget.\n\nCloses #38\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			laneDir, _, api := setup(t)
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x", Lane: "1", Ref: "acme/widgets#38", Worktree: laneDir, Root: prePRProject(t, "")}
			if err := lanerec.Save(mustJournal(t), rec); err != nil {
				t.Fatal(err)
			}
			passLaneHead(t, laneDir)
			f := filepath.Join(t.TempDir(), "body.md")
			os.WriteFile(f, []byte(c.file), 0o644)
			var out, errb bytes.Buffer
			if code := run([]string{"push", "-C", laneDir, "--body-file", f}, &out, &errb); code != 0 {
				t.Fatalf("code %d, err %q", code, &errb)
			}
			if api.created["body"] != c.want {
				t.Fatalf("body %q, want %q", api.created["body"], c.want)
			}
		})
	}
}

// Outside a lane nothing is known of an issue: the body is what was given, empty or not.
func TestPushOutsideALaneLeavesTheBodyAlone(t *testing.T) {
	laneDir, _, api := setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d, err %q", code, &errb)
	}
	if api.created["body"] != "" {
		t.Fatalf("body %q", api.created["body"])
	}
}
