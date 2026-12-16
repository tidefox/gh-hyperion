package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

// boardEnv points hyp at a fake API and a project whose board is acme/3.
func boardEnv(t *testing.T) (*boardtest.Server, string) {
	t.Helper()
	s := boardtest.New(t).On("Project", "project.json").OnItems()
	oldAPI, oldGh := boardAPI, ghToken
	boardAPI = s.URL
	ghToken = func(context.Context) (string, error) { return "", errors.New("gh must not run") }
	t.Cleanup(func() { boardAPI, ghToken = oldAPI, oldGh })
	t.Setenv(board.TokenEnv, boardtest.Token)
	_, sub := project(t, goodAdapter)
	return s, sub
}

func hyp(args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = run(args, &out, &errb)
	return code, out.String(), errb.String()
}

const (
	row1 = "PVTI_lADOacme0001\tReady\tdraft\t-\tP1\tM\t-\tAdd widget export"
	row2 = "PVTI_lADOacme0002\tIn progress\tissue\tacme/widgets#12\tP0\tS\t1\tFix gizmo crash"
	row3 = "PVTI_lADOacme0003\tIn review\tpull_request\tacme/widgets#15\t-\tS\t-\tBump deps"
	row4 = "PVTI_lADOacme0004\t-\tredacted\t-\t-\t-\t-\t-"
	row6 = "PVTI_lADOacme0006\t-\tdraft\t-\t-\t-\t2\tTab and newline in title"
	row7 = "PVTI_lADOacme0007\tInbox\tdraft\t-\t-\t-\t-\tTriage the backlog"
)

func TestBoardList(t *testing.T) {
	_, sub := boardEnv(t)
	code, out, errb := hyp("board", "list", "-C", sub)
	if code != 0 || errb != "" {
		t.Fatalf("code %d, err %q", code, errb)
	}
	want := strings.Join([]string{row1, row2, row3, row4, row6, row7}, "\n") + "\n"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if n := strings.Count(line, "\t"); n != 7 {
			t.Errorf("%q has %d tabs, want 7", line, n)
		}
	}
}

func TestBoardListStatus(t *testing.T) {
	_, sub := boardEnv(t)
	code, out, _ := hyp("board", "list", "--status", "in-progress", "-C", sub)
	if code != 0 || out != row2+"\n" {
		t.Fatalf("code %d, out %q", code, out)
	}
	// An empty list prints nothing; as JSON it is [], never null.
	code, out, _ = hyp("board", "list", "--status", "Done", "-C", sub)
	if code != 0 || out != "" {
		t.Fatalf("code %d, out %q", code, out)
	}
	code, out, _ = hyp("board", "list", "--status", "Done", "--json", "-C", sub)
	if code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatalf("code %d, out %q", code, out)
	}
}

func TestBoardListJSON(t *testing.T) {
	_, sub := boardEnv(t)
	code, out, errb := hyp("board", "list", "--json", "-C", sub)
	if code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(out), &items); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	if len(items) != 6 {
		t.Fatalf("%d items", len(items))
	}
	want := map[string]any{
		"id": "PVTI_lADOacme0002", "kind": "issue", "title": "Fix gizmo crash", "body": "It crashes.",
		"status": "In progress", "priority": "P0", "size": "S", "lane": "1",
		"repo": "acme/widgets", "number": float64(12), "url": "https://github.com/acme/widgets/issues/12",
		"created": "2026-11-20T08:30:00Z", "labels": []any{"bug", "risk:high"},
	}
	if !reflect.DeepEqual(items[1], want) {
		t.Fatalf("item = %v\nwant   %v", items[1], want)
	}
	// Every item has the same keys, whatever it holds.
	if _, ok := items[0]["lane"]; !ok {
		t.Errorf("a draft lacks the lane key: %v", items[0])
	}
}

func TestBoardAdd(t *testing.T) {
	s, sub := boardEnv(t)
	s.On("AddDraft", "add-draft.json").On("SetStatus", "set-status-inbox.json")
	body := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(body, []byte("Cover the adapter."), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errb := hyp("board", "add", "--title", "Write the docs", "--body-file", body, "-C", sub)
	if code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if want := "PVTI_lADOacme0008\tInbox\tdraft\t-\t-\t-\t-\tWrite the docs\n"; out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
	add, _ := s.Last("AddDraft")
	if add.Vars["title"] != "Write the docs" || add.Vars["body"] != "Cover the adapter." {
		t.Errorf("AddDraft vars = %v", add.Vars)
	}
	// As JSON, with the flags last.
	code, out, _ = hyp("board", "add", "-C", sub, "--json", "--title", "Write the docs")
	var it board.Item
	if code != 0 || json.Unmarshal([]byte(out), &it) != nil || it.ID != "PVTI_lADOacme0008" || it.Status != "Inbox" {
		t.Fatalf("code %d, out %q", code, out)
	}
}

func TestBoardMove(t *testing.T) {
	s, sub := boardEnv(t)
	s.On("SetStatus", "set-status-in-progress.json")
	// Flags may follow the positional arguments.
	code, out, errb := hyp("board", "move", "PVTI_lADOacme0001", "in-progress", "-C", sub)
	if code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if want := "PVTI_lADOacme0001\tIn progress\tdraft\t-\tP1\tM\t-\tAdd widget export\n"; out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
	set, _ := s.Last("SetStatus")
	if set.Vars["option"] != "opt_in_progress" || set.Vars["item"] != "PVTI_lADOacme0001" {
		t.Errorf("SetStatus vars = %v", set.Vars)
	}
	code, out, _ = hyp("board", "move", "acme/widgets#12", "--json", "Done", "-C", sub)
	var it board.Item
	if code != 0 || json.Unmarshal([]byte(out), &it) != nil {
		t.Fatalf("code %d, out %q", code, out)
	}
	if set, _ = s.Last("SetStatus"); set.Vars["item"] != "PVTI_lADOacme0002" || set.Vars["option"] != "opt_done" {
		t.Errorf("SetStatus vars = %v", set.Vars)
	}
}

func TestBoardConvert(t *testing.T) {
	s, sub := boardEnv(t)
	s.On("Repo", "repo.json").On("Convert", "convert.json")
	code, out, errb := hyp("board", "convert", "PVTI_lADOacme0001", "--repo", "acme/widgets", "-C", sub)
	if code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if want := "PVTI_lADOacme0001\tReady\tissue\tacme/widgets#21\tP1\tM\t-\tAdd widget export\n"; out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
	// An issue is not converted again.
	code, _, errb = hyp("board", "convert", "acme/widgets#12", "--repo", "acme/widgets", "-C", sub)
	if code != 1 || !strings.Contains(errb, "already acme/widgets#12") {
		t.Fatalf("code %d, err %q", code, errb)
	}
}

func TestBoardUsageErrors(t *testing.T) {
	s, sub := boardEnv(t)
	for name, args := range map[string][]string{
		"no subcommand":   {"board"},
		"unknown":         {"board", "frobnicate"},
		"list extra":      {"board", "list", "extra", "-C", sub},
		"bad status":      {"board", "list", "--status", "blocked", "-C", sub},
		"add no title":    {"board", "add", "-C", sub},
		"add blank":       {"board", "add", "--title", "  ", "-C", sub},
		"move no status":  {"board", "move", "PVTI_lADOacme0001", "-C", sub},
		"move too many":   {"board", "move", "a", "b", "c", "-C", sub},
		"convert no repo": {"board", "convert", "PVTI_lADOacme0001", "-C", sub},
		"bad flag":        {"board", "list", "--nope"},
	} {
		if code, _, _ := hyp(args...); code != 2 {
			t.Errorf("%s: code %d, want 2", name, code)
		}
	}
	// None of these reached the board.
	for _, r := range s.Requests() {
		if r.Op == "SetStatus" || r.Op == "AddDraft" || r.Op == "Convert" {
			t.Errorf("a usage error wrote to the board: %s", r.Op)
		}
	}
}

func TestBoardBodyFileErrors(t *testing.T) {
	_, sub := boardEnv(t)
	if code, _, errb := hyp("board", "add", "--title", "x", "--body-file", filepath.Join(t.TempDir(), "nope"), "-C", sub); code != 1 || !strings.Contains(errb, "nope") {
		t.Errorf("missing file: code %d, err %q", code, errb)
	}
	big := filepath.Join(t.TempDir(), "big.md")
	if err := os.WriteFile(big, bytes.Repeat([]byte("x"), 70000), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := hyp("board", "add", "--title", "x", "--body-file", big, "-C", sub); code != 1 || !strings.Contains(errb, "at most 65536") {
		t.Errorf("big file: code %d, err %q", code, errb)
	}
}

func TestBoardTokenFromGh(t *testing.T) {
	_, sub := boardEnv(t)
	t.Setenv(board.TokenEnv, "")
	ghToken = func(context.Context) (string, error) { return boardtest.Token + "\n", nil }
	if code, _, errb := hyp("board", "list", "-C", sub); code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
}

// TestBoardTokenFromConfigFile is the bare-session case: no variable, no gh login, and the
// token in the config directory's board-token file.
func TestBoardTokenFromConfigFile(t *testing.T) {
	_, sub := boardEnv(t) // gh fails if it runs
	t.Setenv(board.TokenEnv, "")
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	if err := os.MkdirAll(filepath.Join(cfg, "hyperion"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "hyperion", board.TokenFile), []byte(boardtest.Token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := hyp("board", "list", "-C", sub); code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
}

func TestBoardNoToken(t *testing.T) {
	_, sub := boardEnv(t)
	t.Setenv(board.TokenEnv, "")
	ghToken = func(context.Context) (string, error) { return "", errors.New("gh auth token: not logged in") }
	code, out, errb := hyp("board", "list", "-C", sub)
	if code != 1 || out != "" || !strings.Contains(errb, board.TokenEnv) {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
}

func TestBoardWrongTokenIsNotPrinted(t *testing.T) {
	_, sub := boardEnv(t)
	t.Setenv(board.TokenEnv, "ghp_the_wrong_token")
	code, out, errb := hyp("board", "list", "-C", sub)
	if code != 1 || !strings.Contains(errb, "refused") {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if strings.Contains(out+errb, "ghp_the_wrong_token") {
		t.Fatalf("the token was printed: %q %q", out, errb)
	}
}

func TestBoardAdapterProblems(t *testing.T) {
	boardEnv(t)
	_, sub := project(t, "")
	if code, _, errb := hyp("board", "list", "-C", sub); code != 1 || !strings.Contains(errb, ".hyperion.toml") {
		t.Errorf("no adapter: code %d, err %q", code, errb)
	}
	_, sub = project(t, "[project]\nboard = \"nope\"\n[commands]\nverify = \"x\"\n")
	if code, _, errb := hyp("board", "list", "-C", sub); code != 1 || !strings.Contains(errb, "project.board") {
		t.Errorf("bad adapter: code %d, err %q", code, errb)
	}
}

func TestBoardMissingStatusOption(t *testing.T) {
	_, sub := boardEnv(t)
	boardAPI = boardtest.New(t).On("Project", "project-missing-status.json").URL
	code, out, errb := hyp("board", "list", "-C", sub)
	if code != 1 || out != "" || !strings.Contains(errb, `"Needs you"`) || !strings.Contains(errb, "Status field") {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
}

func TestBoardUsageListsCommands(t *testing.T) {
	_, _, errb := hyp()
	for _, c := range []string{"board list", "board add", "board move", "board convert", "board setup"} {
		if !strings.Contains(errb, c) {
			t.Errorf("usage lacks %q", c)
		}
	}
}

func TestParseInterspersed(t *testing.T) {
	for _, tc := range []struct {
		args []string
		pos  []string
		json bool
	}{
		{[]string{"a", "b"}, []string{"a", "b"}, false},
		{[]string{"--json", "a", "b"}, []string{"a", "b"}, true},
		{[]string{"a", "--json", "b"}, []string{"a", "b"}, true},
		{[]string{"a", "b", "--json"}, []string{"a", "b"}, true},
		{[]string{"a", "--", "--json", "-x"}, []string{"a", "--json", "-x"}, false},
		{nil, nil, false},
	} {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		j := fs.Bool("json", false, "")
		pos, err := parseInterspersed(fs, tc.args)
		if err != nil || !reflect.DeepEqual(pos, tc.pos) || *j != tc.json {
			t.Errorf("%v: pos %v json %v err %v; want %v %v", tc.args, pos, *j, err, tc.pos, tc.json)
		}
	}
}

func TestBoardSetup(t *testing.T) {
	_, sub := boardEnv(t)
	s := boardtest.New(t).On("Project", "project-new.json").On("StatusUse", "setup-items.json").
		On("UpdateField", "setup-update-field.json").On("CreateField", "setup-create-field.json")
	boardAPI = s.URL
	code, out, errb := hyp("board", "setup", "-C", sub)
	if code != 0 || errb != "" {
		t.Fatalf("code %d, err %q", code, errb)
	}
	for _, w := range []string{`Status: renamed option "In Progress" to "In progress"`, "Lane: created (text)", `kept option "Backlog"`} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
	if strings.Contains(out, "nothing to change") {
		t.Errorf("output says nothing changed:\n%s", out)
	}

	// A second run, on the board as the first left it, changes nothing.
	boardAPI = boardtest.New(t).On("Project", "project.json").URL
	code, out, errb = hyp("board", "setup", "-C", sub)
	if code != 0 || errb != "" || out != "board acme/3: nothing to change\n" {
		t.Errorf("second run: code %d, out %q, err %q", code, out, errb)
	}
}

func TestBoardSetupFailures(t *testing.T) {
	_, sub := boardEnv(t)
	boardAPI = boardtest.New(t).On("Project", "project-lane-date.json").URL
	if code, out, errb := hyp("board", "setup", "-C", sub); code != 1 || out != "" || !strings.Contains(errb, "Lane") {
		t.Errorf("wrong type: code %d, out %q, err %q", code, out, errb)
	}
	if code, _, errb := hyp("board", "setup", "-C", sub, "extra"); code != 2 || !strings.Contains(errb, "board setup") {
		t.Errorf("extra argument: code %d, err %q", code, errb)
	}
	t.Setenv(board.TokenEnv, "")
	ghToken = func(context.Context) (string, error) { return "", errors.New("no gh login") }
	if code, _, errb := hyp("board", "setup", "-C", sub); code != 1 || !strings.Contains(errb, "board setup:") {
		t.Errorf("no token: code %d, err %q", code, errb)
	}
}

// A board without a Lane field lists fine, but the setup step that missed it is told at once:
// a warning on standard error, the list itself unchanged.
func TestBoardListWarnsOfMissingLane(t *testing.T) {
	_, sub := boardEnv(t)
	boardAPI = boardtest.New(t).On("Project", "project-no-lane.json").OnItems().URL
	code, out, errb := hyp("board", "list", "-C", sub)
	if code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if !strings.Contains(errb, "no Lane field") || !strings.Contains(errb, "lanes cannot run") {
		t.Errorf("stderr %q does not warn that lanes cannot run", errb)
	}
	if out == "" || strings.Contains(out, "no Lane field") {
		t.Errorf("stdout is not the plain list: %q", out)
	}
	// --json keeps standard output pure JSON.
	_, out, errb = hyp("board", "list", "--json", "-C", sub)
	if !json.Valid([]byte(out)) || !strings.Contains(errb, "no Lane field") {
		t.Errorf("--json: out %q, err %q", out, errb)
	}
}

func TestBoardListWithLaneDoesNotWarn(t *testing.T) {
	_, sub := boardEnv(t)
	if _, _, errb := hyp("board", "list", "-C", sub); errb != "" {
		t.Errorf("stderr %q, want none", errb)
	}
}
