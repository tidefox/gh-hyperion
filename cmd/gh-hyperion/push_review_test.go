package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// reviewAdapter is an adapter text whose [review] table is review (none when empty).
func reviewAdapter(review string) string {
	text := scanAdapterFile("")
	if review != "" {
		text += "\n[review]\n" + review + "\n"
	}
	return text
}

// reviewLane is a lane whose project root holds the adapter, apart from the worktree.
func reviewLane(t *testing.T, review string) (laneDir string, jr *journal.Journal, api *fakeAPI) {
	t.Helper()
	laneDir, root, api := scanLane(t, "")
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(reviewAdapter(review)), 0o644); err != nil {
		t.Fatal(err)
	}
	jr, _ = journal.New("")
	return laneDir, jr, api
}

func pushOK(t *testing.T, args ...string) (out, errb string) {
	t.Helper()
	var o, e bytes.Buffer
	if code := run(append([]string{"push"}, args...), &o, &e); code != 0 {
		t.Fatalf("push %v: code %d\nout: %s\nerr: %s", args, code, &o, &e)
	}
	return o.String(), e.String()
}

const reviewKeys = `reviewers = ["dana", "lee"]
teams = ["maintainers"]`

// A new pull request asks the adapter's reviewers; each later push to its branch, forced or
// not, asks them again, so one who has already reviewed is asked once more.
func TestPushRequestsReviewOnOpenAndUpdate(t *testing.T) {
	laneDir, jr, api := reviewLane(t, reviewKeys)
	want := map[string]any{"reviewers": []any{"dana", "lee"}, "team_reviewers": []any{"maintainers"}}

	out, _ := pushOK(t, "-C", laneDir)
	if !strings.Contains(out, "opened #5") || !strings.Contains(out, "requested review from dana, lee, team maintainers") {
		t.Fatalf("out %q", out)
	}
	if len(api.reviews) != 1 || !reflect.DeepEqual(api.reviews[0], want) {
		t.Fatalf("requests %v, want one of %v", api.reviews, want)
	}
	// The token that opened the pull request is the one that asked: no third token.
	if len(api.perms) != 2 || api.revoked != 2 {
		t.Errorf("tokens %v revoked %d", api.perms, api.revoked)
	}

	gitIn(t, laneDir, "commit", "-q", "--allow-empty", "-m", "fix: another commit")
	passHead(t, jr, "acme-widgets", "PVTI_x", laneDir)
	out, _ = pushOK(t, "-C", laneDir)
	if !strings.Contains(out, "updated #5") || len(api.reviews) != 2 || !reflect.DeepEqual(api.reviews[1], want) {
		t.Fatalf("a plain update: out %q, requests %v", out, api.reviews)
	}

	// A rebase, which rewrites the branch: forced.
	gitIn(t, laneDir, "commit", "-q", "--amend", "--allow-empty", "-m", "fix: another commit, reworded")
	passHead(t, jr, "acme-widgets", "PVTI_x", laneDir)
	out, _ = pushOK(t, "-C", laneDir, "--force")
	if !strings.Contains(out, "updated #5") || len(api.reviews) != 3 || !reflect.DeepEqual(api.reviews[2], want) {
		t.Fatalf("a forced update: out %q, requests %v", out, api.reviews)
	}

	es, _ := jr.Read("acme-widgets", "PVTI_x")
	es = nonVerifyEntries(es)
	if len(es) != 3 || !reflect.DeepEqual(es[0].Fields["reviewers"], []any{"dana", "lee", "team maintainers"}) {
		t.Errorf("journal %+v", es)
	}
}

// The App and the pull request's author are never asked; with no one left, nothing is sent.
func TestPushSkipsTheAppAndTheAuthor(t *testing.T) {
	laneDir, _, api := reviewLane(t, `reviewers = ["Dana", "acme-hyperion", "lee"]`)
	api.author = "dana"
	pushOK(t, "-C", laneDir)
	if want := []map[string]any{{"reviewers": []any{"lee"}}}; !reflect.DeepEqual(api.reviews, want) {
		t.Fatalf("requests %v, want %v", api.reviews, want)
	}

	laneDir, _, api = reviewLane(t, `reviewers = ["acme-hyperion", "dana"]`)
	api.author = "acme-hyperion[bot]"
	pushOK(t, "-C", laneDir)
	if want := []map[string]any{{"reviewers": []any{"dana"}}}; !reflect.DeepEqual(api.reviews, want) {
		t.Fatalf("a bot author: requests %v, want %v", api.reviews, want)
	}

	laneDir, _, api = reviewLane(t, `reviewers = ["dana"]`)
	api.author = "dana"
	out, _ := pushOK(t, "-C", laneDir)
	if len(api.reviews) != 0 || strings.Contains(out, "requested review") {
		t.Errorf("only the author named: requests %v, out %q", api.reviews, out)
	}
}

// No key, no adapter, a push with no pull request: no call.
func TestPushRequestsNoReviewWithoutAKey(t *testing.T) {
	laneDir, _, api := reviewLane(t, "")
	pushOK(t, "-C", laneDir)
	pushOK(t, "-C", laneDir)
	if len(api.reviews) != 0 {
		t.Errorf("no key: requests %v", api.reviews)
	}

	laneDir, _, api = reviewLane(t, `reviewers = []`)
	pushOK(t, "-C", laneDir)
	if len(api.reviews) != 0 {
		t.Errorf("an empty list: requests %v", api.reviews)
	}

	repo, _, api := setup(t) // no adapter anywhere, outside a lane
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	pushOK(t, "-C", repo)
	if len(api.reviews) != 0 {
		t.Errorf("no adapter: requests %v", api.reviews)
	}

	laneDir, _, api = reviewLane(t, reviewKeys)
	pushOK(t, "-C", laneDir, "--no-pr")
	if len(api.reviews) != 0 {
		t.Errorf("--no-pr: requests %v", api.reviews)
	}
}

// Read as pre_pr is: in a lane from the project root, never the worktree's copy; outside a
// lane from the adapter at -C.
func TestPushReadsReviewersFromTheProjectNotTheWorktree(t *testing.T) {
	laneDir, _, api := reviewLane(t, `reviewers = ["lee"]`)
	os.WriteFile(filepath.Join(laneDir, ".hyperion.toml"), []byte(reviewAdapter(`reviewers = ["mallory"]`)), 0o644)
	pushOK(t, "-C", laneDir)
	if want := []map[string]any{{"reviewers": []any{"lee"}}}; !reflect.DeepEqual(api.reviews, want) {
		t.Fatalf("in a lane: requests %v, want %v", api.reviews, want)
	}

	repo, _, api := setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	os.WriteFile(filepath.Join(repo, ".hyperion.toml"), []byte(reviewAdapter(`teams = ["maintainers"]`)), 0o644)
	pushOK(t, "-C", repo)
	if want := []map[string]any{{"team_reviewers": []any{"maintainers"}}}; !reflect.DeepEqual(api.reviews, want) {
		t.Fatalf("outside a lane: requests %v, want %v", api.reviews, want)
	}
}

// A request GitHub refuses is a warning, in the output and the journal; the push stands.
func TestPushWarnsWhenReviewCannotBeRequested(t *testing.T) {
	laneDir, jr, api := reviewLane(t, reviewKeys)
	api.failReview = true
	out, errb := pushOK(t, "-C", laneDir)
	if !strings.Contains(out, "opened #5") || strings.Contains(out, "requested review") {
		t.Errorf("out %q", out)
	}
	if !strings.Contains(errb, "warning: review was not requested") || !strings.Contains(errb, "Reviews may only be requested from collaborators") {
		t.Errorf("err %q", errb)
	}
	if strings.Contains(out+errb, fakeToken) {
		t.Fatal("the token reached the output")
	}
	if got := gitIn(t, laneDir, "for-each-ref", "refs/remotes/origin/feat/x"); got == "" {
		t.Error("the branch was not pushed")
	}
	es, _ := jr.Read("acme-widgets", "PVTI_x")
	es = nonVerifyEntries(es)
	if len(es) != 1 || es[0].Kind != "push" || es[0].Fields["pr"] != float64(5) ||
		!strings.Contains(es[0].Fields["review_error"].(string), "collaborators") || es[0].Fields["reviewers"] != nil {
		t.Fatalf("journal %+v", es)
	}
	if api.revoked != 2 {
		t.Errorf("revoked %d of 2 tokens", api.revoked)
	}
}

// The App and the author are left out whatever their case, and a "[bot]" suffix on the
// author's login (which REST gives a bot) is not part of the comparison.
func TestReviewTargets(t *testing.T) {
	a, err := adapter.Parse([]byte(reviewAdapter("reviewers = [\"Dana\", \"lee\", \"ACME-hyperion\", \"Mina\"]\nteams = [\"core\"]")), "/x/.hyperion.toml")
	if err != nil {
		t.Fatal(err)
	}
	users, teams := reviewTargets(a, "acme-hyperion", "mina[bot]")
	if !reflect.DeepEqual(users, []string{"Dana", "lee"}) || !reflect.DeepEqual(teams, []string{"core"}) {
		t.Errorf("users %v teams %v", users, teams)
	}
	if u, tm := reviewTargets(nil, "x", "y"); u != nil || tm != nil {
		t.Errorf("no adapter: %v %v", u, tm)
	}
}

func TestCodeownersOwn(t *testing.T) {
	cases := []struct {
		name  string
		rules string
		paths []string
		want  bool
	}{
		{"empty file", "", []string{"a.go"}, false},
		{"comments only", "# nothing\n\n  # also comment\n", []string{"a.go"}, false},
		{"star matches any path", "* @dana\n", []string{"a/b/c.go"}, true},
		{"star on empty diff", "* @dana\n", nil, false},
		{"later unowned rule resets ownership", "* @dana\ndocs/\n", []string{"docs/guide.md"}, false},
		{"later unowned rule with inline comment", "* @dana\ndocs/ # unowned\n", []string{"docs/guide.md"}, false},
		{"mixed owned and unowned files", "* @dana\ndocs/\n", []string{"docs/guide.md", "cmd/main.go"}, true},
		{"anchored dir only at root", "/docs/ @dana\n", []string{"pkg/docs/guide.md"}, false},
		{"anchored dir matches root subdir", "/docs/ @dana\n", []string{"docs/sub/guide.md"}, true},
		{"unanchored dir matches anywhere", "docs/ @dana\n", []string{"pkg/docs/guide.md"}, true},
		{"dir rule does not match file of same name", "docs/ @dana\n", []string{"docs"}, false},
		{"direct children only with dir/*", "docs/* @dana\n", []string{"docs/guide.md"}, true},
		{"dir/* does not match nested", "docs/* @dana\n", []string{"docs/sub/guide.md"}, false},
		{"extension glob matches anywhere", "*.sql @dana\n", []string{"db/migrations/01.sql"}, true},
		{"double star prefix directory", "**/logs @dana\n", []string{"build/logs/out.txt"}, true},
		{"double star middle zero dirs", "a/**/b @dana\n", []string{"a/b"}, true},
		{"double star middle nested", "a/**/b @dana\n", []string{"a/x/y/b/file.txt"}, true},
		{"double star suffix", "internal/** @dana\n", []string{"internal/a/b.go"}, true},
		{"double star suffix skips bare file", "internal/** @dana\n", []string{"internal"}, false},
		{"literal prefix does not match partial segment", "/foo @dana\n", []string{"foobar.txt"}, false},
		{"escaped space in pattern", `my\ dir/file.txt @dana` + "\n", []string{"my dir/file.txt"}, true},
		{"negation line ignored", "!docs/ @dana\n", []string{"docs/a.md"}, false},
		{"question mark wildcard", "a?.go @dana\n", []string{"pkg/a1.go"}, true},
		{"question mark single char only", "a?.go @dana\n", []string{"pkg/a12.go"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := codeownersOwn([]byte(tc.rules), tc.paths); got != tc.want {
				t.Errorf("codeownersOwn = %v, want %v", got, tc.want)
			}
		})
	}
}

const setTierReply = `{"data":{"updateProjectV2ItemFieldValue":{"projectV2Item":{` +
	`"id":"PVTI_lADOacme0002","type":"ISSUE","isArchived":false,` +
	`"content":{"title":"Fix gizmo crash","number":12,"repository":{"nameWithOwner":"acme/widgets"}},` +
	`"status":{"name":"In progress"},"tier":{"name":"M"}}}}}`

// tierLane sets up a lane with a board server that has a Tier field and commits files onto
// main (pushed to remote) before switching back to feat/x.
func tierLane(t *testing.T, mainFiles map[string]string) (laneDir, remote string, bs *boardtest.Server, jr *journal.Journal) {
	t.Helper()
	laneDir, remote, _ = setup(t)
	if len(mainFiles) > 0 {
		gitIn(t, laneDir, "switch", "-q", "main")
		for rel, content := range mainFiles {
			p := filepath.Join(laneDir, rel)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			gitIn(t, laneDir, "add", rel)
		}
		gitIn(t, laneDir, "commit", "-q", "-m", "chore: add codeowners")
		gitIn(t, laneDir, "push", "-q", remote, "main")
		gitIn(t, laneDir, "switch", "-q", "feat/x")
		gitIn(t, laneDir, "reset", "-q", "--hard", "main")
	}

	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, _ = journal.New("")
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(scanAdapterFile("")), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_lADOacme0002", Worktree: laneDir, Root: root}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}

	bs = boardtest.New(t).On("Project", "project.json").OnItems().OnRaw("SetField", 200, setTierReply)
	boardAPI = bs.URL
	t.Setenv(board.TokenEnv, boardtest.Token)
	return laneDir, remote, bs, jr
}

func commitFile(t *testing.T, dir, rel, content, msg string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", rel)
	gitIn(t, dir, "commit", "-q", "-m", msg)
}

func assertSetTierOption(t *testing.T, bs *boardtest.Server, wantOpt string) {
	t.Helper()
	req, ok := bs.Last("SetField")
	if !ok {
		t.Fatalf("no SetField request sent; ops = %v", bs.Ops())
	}
	want := map[string]any{
		"project": "PVT_kwDOacmeOrg3",
		"item":    "PVTI_lADOacme0002",
		"field":   "PVTSSF_tier",
		"value":   map[string]any{"singleSelectOptionId": wantOpt},
	}
	if !reflect.DeepEqual(req.Vars, want) {
		t.Errorf("SetField vars = %v, want %v", req.Vars, want)
	}
}

func TestPushSetsTierFromCodeowners(t *testing.T) {
	laneDir, _, bs, jr := tierLane(t, map[string]string{
		".github/CODEOWNERS": "internal/sec/ @dana\n*.sql @dana\n",
	})

	// Touching an unowned path sets Tier to S.
	commitFile(t, laneDir, "README.md", "hello\n", "docs: add readme")
	passHead(t, jr, "acme-widgets", "PVTI_lADOacme0002", laneDir)
	out, errb := pushOK(t, "-C", laneDir)
	if !strings.Contains(out, "push: tier S") || errb != "" {
		t.Fatalf("tier S push: out=%q err=%q", out, errb)
	}
	assertSetTierOption(t, bs, "opt_s")

	// Updating the PR to touch an owned path lifts Tier to M.
	commitFile(t, laneDir, "internal/sec/token.go", "package sec\n", "feat: add token helper")
	passHead(t, jr, "acme-widgets", "PVTI_lADOacme0002", laneDir)
	out, errb = pushOK(t, "-C", laneDir)
	if !strings.Contains(out, "push: tier M") || errb != "" {
		t.Fatalf("tier M push: out=%q err=%q", out, errb)
	}
	assertSetTierOption(t, bs, "opt_m")

	// Removing the owned change brings the net diff back to S.
	gitIn(t, laneDir, "rm", "-q", "internal/sec/token.go")
	gitIn(t, laneDir, "commit", "-q", "-m", "chore: drop token helper")
	passHead(t, jr, "acme-widgets", "PVTI_lADOacme0002", laneDir)
	out, errb = pushOK(t, "-C", laneDir)
	if !strings.Contains(out, "push: tier S") || errb != "" {
		t.Fatalf("reverted push: out=%q err=%q", out, errb)
	}
	assertSetTierOption(t, bs, "opt_s")

	es, _ := jr.Read("acme-widgets", "PVTI_lADOacme0002")
	es = nonVerifyEntries(es)
	if len(es) != 3 || es[0].Fields["tier"] != "S" || es[1].Fields["tier"] != "M" || es[2].Fields["tier"] != "S" {
		t.Errorf("journal = %+v", es)
	}
}

func TestPushTierDetectsRenameOutOfOwnedPath(t *testing.T) {
	laneDir, _, bs, _ := tierLane(t, map[string]string{
		".github/CODEOWNERS":  "internal/sec/ @dana\n",
		"internal/sec/old.go": "package sec\n",
	})
	if err := os.MkdirAll(filepath.Join(laneDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, laneDir, "mv", "internal/sec/old.go", "docs/new.go")
	gitIn(t, laneDir, "commit", "-q", "-m", "refactor: move file out of sec")
	passLaneHead(t, laneDir)
	out, errb := pushOK(t, "-C", laneDir)
	if !strings.Contains(out, "push: tier M") || errb != "" {
		t.Fatalf("rename push: out=%q err=%q", out, errb)
	}
	assertSetTierOption(t, bs, "opt_m")
}

func TestPushTierCodeownersLocationsAndPrecedence(t *testing.T) {
	t.Run("root CODEOWNERS", func(t *testing.T) {
		laneDir, _, bs, _ := tierLane(t, map[string]string{"CODEOWNERS": "api/ @dana\n"})
		commitFile(t, laneDir, "api/v1.go", "package api\n", "feat: add api")
		passLaneHead(t, laneDir)
		pushOK(t, "-C", laneDir)
		assertSetTierOption(t, bs, "opt_m")
	})

	t.Run("docs CODEOWNERS", func(t *testing.T) {
		laneDir, _, bs, _ := tierLane(t, map[string]string{"docs/CODEOWNERS": "api/ @dana\n"})
		commitFile(t, laneDir, "api/v1.go", "package api\n", "feat: add api")
		passLaneHead(t, laneDir)
		pushOK(t, "-C", laneDir)
		assertSetTierOption(t, bs, "opt_m")
	})

	t.Run(".github wins over root", func(t *testing.T) {
		laneDir, _, bs, _ := tierLane(t, map[string]string{
			".github/CODEOWNERS": "internal/ @dana\n",
			"CODEOWNERS":         "api/ @dana\n",
		})
		commitFile(t, laneDir, "api/v1.go", "package api\n", "feat: add api")
		passLaneHead(t, laneDir)
		pushOK(t, "-C", laneDir)
		assertSetTierOption(t, bs, "opt_s")
	})

	t.Run("no CODEOWNERS is auto", func(t *testing.T) {
		laneDir, _, bs, _ := tierLane(t, nil)
		passLaneHead(t, laneDir)
		pushOK(t, "-C", laneDir)
		assertSetTierOption(t, bs, "opt_s")
	})
}

func TestPushTierReadsCodeownersFromRemoteBaseNotBranch(t *testing.T) {
	laneDir, remote, bs, _ := tierLane(t, map[string]string{
		".github/CODEOWNERS": "internal/sec/ @dana\n",
	})
	// The lane clears CODEOWNERS on its own branch and touches an owned path: remote main's
	// CODEOWNERS still governs.
	commitFile(t, laneDir, ".github/CODEOWNERS", "", "chore: try clearing codeowners")
	commitFile(t, laneDir, "internal/sec/auth.go", "package sec\n", "feat: touch auth")
	passLaneHead(t, laneDir)
	pushOK(t, "-C", laneDir)
	assertSetTierOption(t, bs, "opt_m")

	// Now remote main advances (not fetched locally) to own docs/ too; a branch touching
	// docs/ picks up the new rule from remote main.
	laneDir, remote, bs, _ = tierLane(t, map[string]string{
		".github/CODEOWNERS": "internal/sec/ @dana\n",
	})
	commitFile(t, laneDir, "docs/guide.md", "hi\n", "docs: add guide")
	passLaneHead(t, laneDir)
	other := filepath.Join(t.TempDir(), "other")
	gitIn(t, filepath.Dir(other), "clone", "-q", "-b", "main", remote, other)
	commitFile(t, other, ".github/CODEOWNERS", "docs/ @dana\n", "chore: own docs")
	gitIn(t, other, "push", "-q", "origin", "main")
	pushOK(t, "-C", laneDir)
	assertSetTierOption(t, bs, "opt_m")
}

func TestPushTierSkipsNoPROutsideLaneAndBoardWithoutTier(t *testing.T) {
	laneDir, _, bs, _ := tierLane(t, map[string]string{".github/CODEOWNERS": "* @dana\n"})
	commitFile(t, laneDir, "a.go", "package a\n", "feat: add a")
	passLaneHead(t, laneDir)
	pushOK(t, "-C", laneDir, "--no-pr")
	if len(bs.Ops()) != 0 {
		t.Errorf("--no-pr touched the board: %v", bs.Ops())
	}

	// Outside a lane: no board call.
	repo, _, _ := setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	bs2 := boardtest.New(t)
	boardAPI = bs2.URL
	t.Setenv(board.TokenEnv, boardtest.Token)
	pushOK(t, "-C", repo)
	if len(bs2.Ops()) != 0 {
		t.Errorf("outside a lane touched the board: %v", bs2.Ops())
	}

	// Board with no Tier field: leaves the board alone without warning.
	laneDir, _, bs, _ = tierLane(t, map[string]string{".github/CODEOWNERS": "* @dana\n"})
	bs.Reset("Project").On("Project", "project-no-lane.json")
	commitFile(t, laneDir, "a.go", "package a\n", "feat: add a")
	passLaneHead(t, laneDir)
	out, errb := pushOK(t, "-C", laneDir)
	if strings.Contains(out, "push: tier") || errb != "" {
		t.Errorf("board without Tier: out=%q err=%q", out, errb)
	}
	if _, ok := bs.Last("SetField"); ok {
		t.Error("board without Tier still wrote SetField")
	}
}

func TestPushWarnsWhenTierCannotBeSet(t *testing.T) {
	laneDir, _, bs, jr := tierLane(t, map[string]string{".github/CODEOWNERS": "* @dana\n"})
	bs.Reset("SetField").OnRaw("SetField", 502, `{"message":"Bad gateway"}`)
	commitFile(t, laneDir, "a.go", "package a\n", "feat: add a")
	passHead(t, jr, "acme-widgets", "PVTI_lADOacme0002", laneDir)
	out, errb := pushOK(t, "-C", laneDir)
	if !strings.Contains(out, "opened #5") || strings.Contains(out, "push: tier") {
		t.Errorf("out %q", out)
	}
	if !strings.Contains(errb, "warning: tier was not set") || !strings.Contains(errb, "502") {
		t.Errorf("err %q", errb)
	}
	if strings.Contains(out+errb, boardtest.Token) {
		t.Fatal("board token reached output")
	}
	es, _ := jr.Read("acme-widgets", "PVTI_lADOacme0002")
	es = nonVerifyEntries(es)
	if len(es) != 1 || es[0].Fields["tier"] != nil || !strings.Contains(es[0].Fields["tier_error"].(string), "502") {
		t.Fatalf("journal %+v", es)
	}
}

func TestPushWarnsWhenCodeownersReadFails(t *testing.T) {
	laneDir, remote, bs, jr := tierLane(t, nil)
	// Commit a file on feat/x so the PR diff is non-empty and tier computation reads CODEOWNERS.
	commitFile(t, laneDir, "README.md", "hello\n", "docs: add readme")
	passHead(t, jr, "acme-widgets", "PVTI_lADOacme0002", laneDir)

	// Advance main with CODEOWNERS (pushed to remote and kept locally) without merging it into
	// feat/x, then remove its CODEOWNERS blob from the local object store so reading CODEOWNERS
	// at base fails while feat/x can still be staged and pushed.
	gitIn(t, laneDir, "switch", "-q", "main")
	commitFile(t, laneDir, ".github/CODEOWNERS", "* @dana\n", "chore: add codeowners")
	gitIn(t, laneDir, "push", "-q", remote, "main")
	blob := gitIn(t, laneDir, "rev-parse", "main:.github/CODEOWNERS")
	gitIn(t, laneDir, "switch", "-q", "feat/x")
	objPath := filepath.Join(laneDir, ".git", "objects", blob[:2], blob[2:])
	if err := os.Remove(objPath); err != nil {
		t.Fatalf("remove CODEOWNERS blob %s: %v", objPath, err)
	}

	out, errb := pushOK(t, "-C", laneDir)
	if !remoteHasBranch(remote, "feat/x") {
		t.Error("branch was not pushed")
	}
	if !strings.Contains(out, "opened #5") || strings.Contains(out, "push: tier") {
		t.Errorf("out %q", out)
	}
	if !strings.Contains(errb, "warning: tier was not set") {
		t.Errorf("err %q", errb)
	}
	if strings.Contains(out+errb, fakeToken) || strings.Contains(out+errb, boardtest.Token) {
		t.Fatal("token reached output")
	}
	if _, ok := bs.Last("SetField"); ok {
		t.Error("SetField was called despite CODEOWNERS read failure")
	}
	es, _ := jr.Read("acme-widgets", "PVTI_lADOacme0002")
	es = nonVerifyEntries(es)
	if len(es) != 1 || es[0].Kind != "push" || es[0].Fields["pr"] != float64(5) || es[0].Fields["tier"] != nil {
		t.Fatalf("journal %+v", es)
	}
	tierErr, _ := es[0].Fields["tier_error"].(string)
	if !strings.Contains(tierErr, "cat-file") {
		t.Errorf("tier_error = %q, want git cat-file failure", tierErr)
	}

	// An empty branch behind base is still refused as empty even when base's CODEOWNERS cannot
	// be read: the empty-branch check does not depend on tier computation.
	t.Run("empty branch still refused when CODEOWNERS unreadable", func(t *testing.T) {
		laneDir, remote, bs, _ := tierLane(t, nil)
		gitIn(t, laneDir, "reset", "-q", "--hard", "main")
		gitIn(t, laneDir, "switch", "-q", "main")
		commitFile(t, laneDir, ".github/CODEOWNERS", "* @dana\n", "chore: add codeowners")
		gitIn(t, laneDir, "push", "-q", remote, "main")
		blob := gitIn(t, laneDir, "rev-parse", "main:.github/CODEOWNERS")
		gitIn(t, laneDir, "switch", "-q", "feat/x")
		passLaneHead(t, laneDir)
		if err := os.Remove(filepath.Join(laneDir, ".git", "objects", blob[:2], blob[2:])); err != nil {
			t.Fatal(err)
		}
		var out, errb bytes.Buffer
		if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 1 {
			t.Fatalf("code %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
		}
		if !strings.Contains(errb.String(), "empty") {
			t.Errorf("err %q: want empty-branch refusal", &errb)
		}
		if remoteHasBranch(remote, "feat/x") {
			t.Error("empty branch was pushed")
		}
		if len(bs.Ops()) != 0 {
			t.Errorf("refused empty branch touched the board: %v", bs.Ops())
		}
	})
}
