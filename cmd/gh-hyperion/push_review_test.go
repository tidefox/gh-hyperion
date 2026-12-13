package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/journal"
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
	out, _ = pushOK(t, "-C", laneDir)
	if !strings.Contains(out, "updated #5") || len(api.reviews) != 2 || !reflect.DeepEqual(api.reviews[1], want) {
		t.Fatalf("a plain update: out %q, requests %v", out, api.reviews)
	}

	// A rebase, which rewrites the branch: forced.
	gitIn(t, laneDir, "commit", "-q", "--amend", "--allow-empty", "-m", "fix: another commit, reworded")
	out, _ = pushOK(t, "-C", laneDir, "--force")
	if !strings.Contains(out, "updated #5") || len(api.reviews) != 3 || !reflect.DeepEqual(api.reviews[2], want) {
		t.Fatalf("a forced update: out %q, requests %v", out, api.reviews)
	}

	es, _ := jr.Read("acme-widgets", "PVTI_x")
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
