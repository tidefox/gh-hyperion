package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

// project makes a repository root holding an adapter, and a directory below it.
func project(t *testing.T, adapter string) (root, sub string) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "acme-widgets")
	sub = filepath.Join(root, "internal", "x")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if adapter != "" {
		if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(adapter), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, sub
}

const goodAdapter = "[project]\nboard = \"acme/3\"\nmax_lanes = 2\n\n[commands]\nverify = \"make verify\"\n"

func TestAdapterCheckOK(t *testing.T) {
	noBoardToken(t)
	root, sub := project(t, goodAdapter)
	var out, errb bytes.Buffer
	if code := run([]string{"adapter", "check", "-C", sub}, &out, &errb); code != 0 {
		t.Fatalf("code %d, out %q, err %q", code, out.String(), errb.String())
	}
	want := "adapter: " + filepath.Join(root, ".hyperion.toml") + " ok (project acme-widgets, board acme/3, 2 lanes)\nreviewer: none (default)\n"
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}

func TestAdapterCheckJSON(t *testing.T) {
	noBoardToken(t)
	_, sub := project(t, goodAdapter)
	var out, errb bytes.Buffer
	if code := run([]string{"adapter", "check", "--json", "-C", sub}, &out, &errb); code != 0 {
		t.Fatalf("code %d, err %q", code, errb.String())
	}
	var got struct {
		Project struct {
			Name, Base, Worktree string
			MaxLanes             int `json:"max_lanes"`
		}
		Deadlines struct {
			CIMinutes int `json:"ci_minutes"`
		}
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Project.Name != "acme-widgets" || got.Project.Base != "origin/main" ||
		got.Project.Worktree != "../acme-widgets-{slug}" || got.Project.MaxLanes != 2 || got.Deadlines.CIMinutes != 45 {
		t.Fatalf("defaults not filled in: %s", out.String())
	}
}

func TestAdapterCheckBad(t *testing.T) {
	bad := "[project]\nboard = \"acme\"\nmax_lanes = 0\n\n[comands]\nverify = \"x\"\n"
	_, sub := project(t, bad)
	var out, errb bytes.Buffer
	if code := run([]string{"adapter", "check", "-C", sub}, &out, &errb); code != 1 {
		t.Fatalf("code %d, want 1; out %q err %q", code, out.String(), errb.String())
	}
	for _, key := range []string{"project.board:", "project.max_lanes:", "comands: unknown key", "commands.verify: is required"} {
		if !strings.Contains(out.String(), key) {
			t.Errorf("output lacks %q:\n%s", key, out.String())
		}
	}
}

func TestAdapterCheckNotFound(t *testing.T) {
	_, sub := project(t, "")
	var out, errb bytes.Buffer
	if code := run([]string{"adapter", "check", "-C", sub}, &out, &errb); code != 2 {
		t.Fatalf("code %d, want 2", code)
	}
	if !strings.Contains(errb.String(), ".hyperion.toml") {
		t.Fatalf("stderr %q does not name the file", errb.String())
	}
}

func TestAdapterCheckUsage(t *testing.T) {
	var out, errb bytes.Buffer
	for _, args := range [][]string{{"adapter"}, {"adapter", "check", "extra"}, {"adapter", "check", "--nope"}} {
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("run(%q) = %d, want 2", args, code)
		}
	}
}

// adapterBoard gives adapter check a board token and a fake board, as a host that can read
// the board has.
func adapterBoard(t *testing.T, projectFile string) {
	t.Helper()
	oldAPI := boardAPI
	boardAPI = boardtest.New(t).On("Project", projectFile).URL
	t.Cleanup(func() { boardAPI = oldAPI })
	t.Setenv(board.TokenEnv, boardtest.Token)
}

// noBoardToken makes a host with no board token, whatever the machine running the tests has.
func noBoardToken(t *testing.T) {
	t.Helper()
	t.Setenv(board.TokenEnv, "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

func TestAdapterCheckWarnsOfMissingLane(t *testing.T) {
	_, sub := project(t, goodAdapter)
	adapterBoard(t, "project-no-lane.json")
	var out, errb bytes.Buffer
	if code := run([]string{"adapter", "check", "-C", sub}, &out, &errb); code != 0 {
		t.Fatalf("code %d, want 0 (a warning is not a failure); err %q", code, errb.String())
	}
	if !strings.Contains(out.String(), " ok (") {
		t.Errorf("stdout %q lacks the ok line", out.String())
	}
	if !strings.Contains(errb.String(), "no Lane field") || !strings.Contains(errb.String(), "lanes cannot run") {
		t.Errorf("stderr %q does not warn that lanes cannot run", errb.String())
	}
	// --json keeps standard output pure JSON.
	out.Reset()
	errb.Reset()
	if code := run([]string{"adapter", "check", "--json", "-C", sub}, &out, &errb); code != 0 || !json.Valid(out.Bytes()) {
		t.Fatalf("--json: code %d, out %q", code, out.String())
	}
	if !strings.Contains(errb.String(), "no Lane field") {
		t.Errorf("--json: stderr %q lacks the warning", errb.String())
	}
}

func TestAdapterCheckBoardWithLaneIsQuiet(t *testing.T) {
	_, sub := project(t, goodAdapter)
	adapterBoard(t, "project.json")
	var out, errb bytes.Buffer
	if code := run([]string{"adapter", "check", "-C", sub}, &out, &errb); code != 0 || errb.Len() != 0 {
		t.Fatalf("code %d, err %q", code, errb.String())
	}
}

// Without a token the check reads no board and says nothing of it.
func TestAdapterCheckWithoutTokenSkipsTheBoard(t *testing.T) {
	_, sub := project(t, goodAdapter)
	noBoardToken(t)
	oldGh := ghToken
	ghToken = func(context.Context) (string, error) { return "", errors.New("gh must not run") }
	t.Cleanup(func() { ghToken = oldGh })
	var out, errb bytes.Buffer
	if code := run([]string{"adapter", "check", "-C", sub}, &out, &errb); code != 0 || errb.Len() != 0 {
		t.Fatalf("code %d, err %q", code, errb.String())
	}
}

// A board that cannot be read is a note, not a failure of the adapter.
func TestAdapterCheckUnreadableBoardIsANote(t *testing.T) {
	_, sub := project(t, goodAdapter)
	adapterBoard(t, "project.json")
	t.Setenv(board.TokenEnv, "ghp_the_wrong_token")
	var out, errb bytes.Buffer
	if code := run([]string{"adapter", "check", "-C", sub}, &out, &errb); code != 0 {
		t.Fatalf("code %d, err %q", code, errb.String())
	}
	if !strings.Contains(errb.String(), "board not checked") || strings.Contains(errb.String(), "ghp_the_wrong_token") {
		t.Errorf("stderr %q", errb.String())
	}
}
