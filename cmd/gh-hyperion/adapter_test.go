package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	root, sub := project(t, goodAdapter)
	var out, errb bytes.Buffer
	if code := run([]string{"adapter", "check", "-C", sub}, &out, &errb); code != 0 {
		t.Fatalf("code %d, out %q, err %q", code, out.String(), errb.String())
	}
	want := "adapter: " + filepath.Join(root, ".hyperion.toml") + " ok (project acme-widgets, board acme/3, 2 lanes)\n"
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}

func TestAdapterCheckJSON(t *testing.T) {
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
