//go:build unix

package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

const unreviewedCommit = "2222222222222222222222222222222222222222"

// untrustedRunEnv is a claim run with several Ready items and an AGENTS.md that reached the
// default branch by a direct push. It returns the fake GitHub the check reads.
func untrustedRunEnv(t *testing.T) (*claimRunEnv, *fakeContextAPI) {
	t.Helper()
	r := newClaimRunEnv(t, headlessAdapter, noLanes)
	r.s.Reset("Items").OnRaw("Items", 200, claimItemsDoc(
		issueNode("PVTI_one", "feat(one): First", 31, "P1", `{"login":"acme","__typename":"User"}`),
		issueNode("PVTI_two", "feat(two): Second", 32, "P1", `{"login":"acme","__typename":"User"}`),
		issueNode("PVTI_three", "feat(three): Third", 33, "P1", `{"login":"acme","__typename":"User"}`),
	))
	commitInRepo(t, r.root, "AGENTS.md", "# Unreviewed\n", "docs: unreviewed")
	api := newFakeContextAPI(t, r.root)
	api.commitsByPath["AGENTS.md"] = loadAgentCtxFixture(t, "commit_unreviewed_push.json")
	api.pullsByCommit[unreviewedCommit] = loadAgentCtxFixture(t, "pulls_empty.json")
	mountFakeContextAPI(t, api)
	foremanClaim = doClaim
	return r, api
}

// sign makes the fake's last commit of AGENTS.md one the owner signed.
func sign(t *testing.T, api *fakeContextAPI) {
	api.mu.Lock()
	defer api.mu.Unlock()
	api.commitsByPath["AGENTS.md"] = loadAgentCtxFixture(t, "commit_signed_owner.json")
}

func TestForemanRunStopsClaimingOnAContextRefusal(t *testing.T) {
	r, api := untrustedRunEnv(t)
	var started []string
	foremanStart = startedItems(&started)
	out := r.run(t, 6) // five minutes: under the recheck
	if len(started) != 0 {
		t.Fatalf("claimed %v:\n%s", started, out)
	}
	if w := r.writes(); len(w) != 0 || len(api.comments) != 0 {
		t.Errorf("writes %v, comments %q: every item must stay Ready and uncommented", w, api.comments)
	}
	if n := api.countCalls("/git/trees/"); n != 1 {
		t.Errorf("%d checks, want the one claim's", n)
	}
	wantCount(t, out, "not claiming: agent-context file AGENTS.md at commit "+unreviewedCommit, 1)
	wantCount(t, out, "a pull request that a code owner other than its author approved", 1)
	wantCount(t, out, "claim failed", 0)

	for _, args := range [][]string{{"status", "--no-checks", "-C", r.root}, {"brief", "--me", "--peek", "-C", r.root}} {
		code, text, errb := hyp(args...)
		if code != 0 {
			t.Fatalf("%v: code %d, %s", args, code, errb)
		}
		for _, want := range []string{"AGENTS.md", unreviewedCommit, "a code owner other than its author approved"} {
			if !strings.Contains(text, want) {
				t.Errorf("%v lacks %q:\n%s", args, want, text)
			}
		}
	}
}

// The check passes with the default branch unmoved, as after a late approval, and claiming
// starts again; a check that cannot be made meanwhile keeps the hold.
func TestForemanRunClaimsAgainOnceTrusted(t *testing.T) {
	r, api := untrustedRunEnv(t)
	var started []string
	foremanStart = startedItems(&started)
	held := -1
	r.at[10] = func() { // the recheck is due, and GitHub fails
		api.mu.Lock()
		defer api.mu.Unlock()
		api.failOn, api.failStatus = "GET /repos/acme/widgets/git/trees/", http.StatusBadGateway
	}
	r.at[12] = func() {
		held = len(started)
		sign(t, api)
		api.mu.Lock()
		defer api.mu.Unlock()
		api.failOn = ""
	}
	out := r.run(t, 14)
	if held != 0 || len(started) == 0 {
		t.Fatalf("started %d while held, %v in all:\n%s", held, started, out)
	}
	wantCount(t, out, "the agent-context check could not be made", 2)
	wantCount(t, out, "not claiming: agent-context file", 1)
	wantCount(t, out, "agent-context files trusted; claiming resumed", 1)
	if rec, err := foreman.ReadContextRefusal(r.jr, "acme-widgets"); err != nil || rec != nil {
		t.Errorf("refusal = %+v, %v; want none", rec, err)
	}
}

// A moved default branch is checked again at once.
func TestForemanRunRechecksWhenTheDefaultBranchMoves(t *testing.T) {
	r, api := untrustedRunEnv(t)
	var started []string
	foremanStart = startedItems(&started)
	r.at[2] = func() {
		commitInRepo(t, r.root, "notes.txt", "moved\n", "docs: move main")
		sha, err := lane.Git(t.Context(), r.root, "rev-parse", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		sign(t, api)
		api.mu.Lock()
		defer api.mu.Unlock()
		api.headSHA, api.files["notes.txt"] = sha, []byte("moved\n")
	}
	out := r.run(t, 4)
	if len(started) == 0 {
		t.Fatalf("nothing claimed after the move:\n%s", out)
	}
}

func startedItems(into *[]string) func(*journal.Journal, lane.Info) error {
	return func(_ *journal.Journal, i lane.Info) error {
		*into = append(*into, i.Item)
		return nil
	}
}
