package adapter

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const minimal = `
[project]
board = "acme/3"

[commands]
verify = "make verify"
`

func TestParseDefaults(t *testing.T) {
	a, err := Parse([]byte(minimal), "/work/acme-widgets/.hyperion.toml")
	if err != nil {
		t.Fatal(err)
	}
	want := Defaults()
	want.Project.Name = "acme-widgets"
	want.Project.Board = "acme/3"
	want.Project.Worktree = "../acme-widgets-{slug}"
	want.Commands.Verify = "make verify"
	if !reflect.DeepEqual(*a, want) {
		t.Fatalf("got %+v\nwant %+v", *a, want)
	}
}

func TestParseFile(t *testing.T) {
	data, err := os.ReadFile("testdata/acme.toml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(data, "testdata/.hyperion.toml"); err != nil {
		t.Fatal(err)
	}
}

func TestParseFull(t *testing.T) {
	a, err := Parse([]byte(full), "/x/.hyperion.toml")
	if err != nil {
		t.Fatal(err)
	}
	if a.Project.Name != "widgets" || a.Project.MaxLanes != 2 || a.Project.Worktree != "../wt/{type}-{slug}" ||
		a.Commands.Deliver != "/deliver" || len(a.Gates.Human) != 2 || a.Harness.Order[1] != "agy" ||
		a.Deadlines.CIMinutes != 60 || a.Attribution.Enabled || a.Attribution.HumanCoauthor != "Dana <dana@example.com>" ||
		len(a.Claim.TrustedAuthors) != 2 || a.Claim.TrustedAuthors[1] != "triage-bot[bot]" ||
		!a.Rebase.Auto {
		t.Fatalf("unexpected %+v", *a)
	}
}

// full sets every key to a valid value. Each error case replaces one line of it.
const full = `[project]
name      = "widgets"
board     = "acme-org/12"
base      = "origin/trunk"
worktree  = "../wt/{type}-{slug}"
max_lanes = 2

[commands]
verify  = "make verify"
pre_pr  = "make pre-pr"
scan    = "make scan-text"
deliver = "/deliver"
cleanup = "make clean"

[gates]
human = ["needs:human", "risk:high"]

[harness]
order = ["claude", "agy"]

[deadlines]
ci_minutes        = 60
ci_start_minutes  = 5
lane_turn_minutes = 20

[merge]
auto = "squash"

[rebase]
auto = true

[review]
reviewers = ["dana", "lee"]
teams     = ["maintainers"]

[claim]
trusted_authors = ["dana", "triage-bot[bot]"]

[attribution]
enabled        = false
trailer        = "Co-Assisted-By"
bots           = ["acme-bot@users.noreply.github.com"]
human_coauthor = "Dana <dana@example.com>"
`

// Each bad file must fail with an error that names the bad key.
func TestParseErrors(t *testing.T) {
	cases := []struct{ name, old, new, key, msg string }{
		{"unknown table", "[gates]", "[gate]", "gate", "unknown key"},
		{"unknown key", "ci_minutes        = 60", "ci_minute = 60", "deadlines.ci_minute", "unknown key"},
		{"lanes zero", "max_lanes = 2", "max_lanes = 0", "project.max_lanes", "1 to 16"},
		{"lanes many", "max_lanes = 2", "max_lanes = 17", "project.max_lanes", "1 to 16"},
		{"lanes type", "max_lanes = 2", `max_lanes = "two"`, "project.max_lanes", "line 6"},
		{"bad board", `"acme-org/12"`, `"acme"`, "project.board", "owner/3"},
		{"base space", `"origin/trunk"`, `"origin trunk"`, "project.base", "without spaces"},
		{"worktree slug", `"../wt/{type}-{slug}"`, `"../wt"`, "project.worktree", "{slug}"},
		{"worktree holder", `{type}-{slug}`, `{branch}-{slug}`, "project.worktree", "{branch}"},
		{"name", `"widgets"`, `"a b"`, "project.name", "letters"},
		{"multiline cmd", `"make pre-pr"`, `"a\nb"`, "commands.pre_pr", "one line"},
		{"merge method", `auto = "squash"`, `auto = "ff"`, "merge.auto", "squash, merge, rebase"},
		{"rebase type", "auto = true", `auto = "yes"`, "rebase.auto", "line 30"},
		{"reviewer login", `["dana", "lee"]`, `["dana", "-lee"]`, "review.reviewers[1]", "GitHub user login"},
		{"reviewer dup", `["dana", "lee"]`, `["dana", "Dana"]`, "review.reviewers[1]", "duplicate"},
		{"team slug", `["maintainers"]`, `["org/maintainers"]`, "review.teams[0]", "team slug"},
		{"trusted author bad", `["dana", "triage-bot[bot]"]`, `["dana", "-bad"]`, "claim.trusted_authors[1]", "GitHub login"},
		{"trusted author dup", `["dana", "triage-bot[bot]"]`, `["dana", "Dana"]`, "claim.trusted_authors[1]", "duplicate"},
		{"trusted bot dup", `["dana", "triage-bot[bot]"]`, `["triage-bot[bot]", "Triage-Bot[bot]"]`, "claim.trusted_authors[1]", "duplicate"},
		{"empty cmd", `"make clean"`, `" "`, "commands.cleanup", "empty"},
		{"multiline scan", `"make scan-text"`, `"a\nb"`, "commands.scan", "one line"},
		{"empty scan", `"make scan-text"`, `""`, "commands.scan", "set but empty"},
		{"gate empty", `["needs:human", "risk:high"]`, `[""]`, "gates.human[0]", "label"},
		{"gate dup", `["needs:human", "risk:high"]`, `["a", "a"]`, "gates.human[1]", "duplicate"},
		{"harness unknown", `["claude", "agy"]`, `["clod"]`, "harness.order[0]", `"clod"`},
		{"harness empty", `["claude", "agy"]`, `[]`, "harness.order", "at least one"},
		{"harness dup", `["claude", "agy"]`, `["agy", "agy"]`, "harness.order[1]", "duplicate"},
		{"ci zero", "ci_minutes        = 60", "ci_minutes = 0", "deadlines.ci_minutes", "1 to 1440"},
		{"start over ci", "ci_start_minutes  = 5", "ci_start_minutes = 61", "deadlines.ci_start_minutes", "ci_minutes"},
		{"trailer", `"Co-Assisted-By"`, `"Assisted by"`, "attribution.trailer", "trailer key"},
		{"bot email", `["acme-bot@users.noreply.github.com"]`, `["nobody"]`, "attribution.bots[0]", "email"},
		{"coauthor", `"Dana <dana@example.com>"`, `"dana@example.com"`, "attribution.human_coauthor", "Name <email>"},
	}
	if _, err := Parse([]byte(full), "/x/.hyperion.toml"); err != nil {
		t.Fatalf("the base file is not valid: %v", err)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(full, c.old) {
				t.Fatalf("test bug: %q is not in the base file", c.old)
			}
			text := strings.Replace(full, c.old, c.new, 1)
			_, err := Parse([]byte(text), "/x/.hyperion.toml")
			var es *Errors
			if !errors.As(err, &es) {
				t.Fatalf("got %v, want *Errors\n%s", err, text)
			}
			found := false
			for _, p := range es.List {
				if p.Key == c.key && strings.Contains(p.Msg, c.msg) {
					found = true
				}
			}
			if !found {
				t.Fatalf("no error for %q containing %q in:\n%v", c.key, c.msg, err)
			}
			if !strings.HasPrefix(err.Error(), "/x/.hyperion.toml: ") {
				t.Errorf("error does not start with the file name: %v", err)
			}
		})
	}
}

func TestParseRequired(t *testing.T) {
	_, err := Parse([]byte("[gates]\nhuman = []\n"), "/x/.hyperion.toml")
	var es *Errors
	if !errors.As(err, &es) || len(es.List) != 2 {
		t.Fatalf("want two errors (board, verify), got %v", err)
	}
	for i, k := range []string{"project.board", "commands.verify"} {
		if es.List[i].Key != k || !strings.Contains(es.List[i].Msg, "required") {
			t.Errorf("error %d = %+v, want %s required", i, es.List[i], k)
		}
	}
}

func TestParseSyntax(t *testing.T) {
	_, err := Parse([]byte("[project\nboard = 1"), "/x/.hyperion.toml")
	var es *Errors
	if !errors.As(err, &es) || !strings.Contains(es.List[0].Msg, "line") {
		t.Fatalf("want a syntax error with a line, got %v", err)
	}
}

func TestFind(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "repo", "a", "b")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	os.Mkdir(filepath.Join(repo, ".git"), 0o755)

	var nf *NotFoundError
	if _, err := Find(deep); !errors.As(err, &nf) {
		t.Fatalf("no adapter: got %v, want NotFoundError", err)
	}

	// An adapter above the repository root is not this project's.
	os.WriteFile(filepath.Join(root, FileName), []byte(minimal), 0o644)
	if _, err := Find(deep); !errors.As(err, &nf) {
		t.Fatalf("adapter above the root: got %v, want NotFoundError", err)
	}

	want := filepath.Join(repo, FileName)
	os.WriteFile(want, []byte(minimal), 0o644)
	for _, d := range []string{deep, repo} {
		got, err := Find(d)
		if err != nil || got != want {
			t.Errorf("Find(%s) = %q, %v; want %q", d, got, err, want)
		}
	}
}

// In a linked worktree .git is a file; it still marks the root.
func TestFindLinkedWorktree(t *testing.T) {
	root := t.TempDir()
	wt := filepath.Join(root, "wt")
	os.MkdirAll(filepath.Join(wt, "sub"), 0o755)
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: /elsewhere\n"), 0o644)
	os.WriteFile(filepath.Join(root, FileName), []byte(minimal), 0o644)
	var nf *NotFoundError
	if _, err := Find(filepath.Join(wt, "sub")); !errors.As(err, &nf) {
		t.Fatalf("got %v, want NotFoundError", err)
	}
	os.WriteFile(filepath.Join(wt, FileName), []byte(minimal), 0o644)
	if _, err := Find(filepath.Join(wt, "sub")); err != nil {
		t.Fatal(err)
	}
}

func TestLoad(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "acme-widgets")
	os.MkdirAll(filepath.Join(repo, "cmd"), 0o755)
	os.Mkdir(filepath.Join(repo, ".git"), 0o755)
	os.WriteFile(filepath.Join(repo, FileName), []byte(minimal), 0o644)
	a, path, err := Load(filepath.Join(repo, "cmd"))
	if err != nil {
		t.Fatal(err)
	}
	if a.Project.Name != "acme-widgets" || path != filepath.Join(repo, FileName) {
		t.Fatalf("got %q at %q", a.Project.Name, path)
	}
}
