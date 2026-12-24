package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/agentctx"
	"github.com/tidefox/gh-hyperion/internal/journal"
)

const (
	pushedSHA = "2222222222222222222222222222222222222222"
	mergedSHA = "3333333333333333333333333333333333333333"
)

// trustHost is a set-up host whose base and default branch both hold an AGENTS.md, last
// changed by the commit in the fixture.
func trustHost(t *testing.T, commit string) (string, *fakeContextAPI) {
	t.Helper()
	lane, _, _, fakes := doctorHost(t)
	gitIn(t, lane, "config", "user.name", "Test")
	gitIn(t, lane, "config", "user.email", "acme-bot@users.noreply.github.com")
	commitInRepo(t, lane, "AGENTS.md", "# Rules\n", "docs: add AGENTS.md")
	api := newFakeContextAPI(t, lane)
	api.commitsByPath["AGENTS.md"] = loadAgentCtxFixture(t, commit)
	// The signed fixture's committer owns the file at its parent; the other commits are not
	// signed, so this changes nothing for them.
	api.codeownersByRef["0000000000000000000000000000000000000001"] = map[string][]byte{
		"CODEOWNERS": []byte("AGENTS.md @acme\n"),
	}
	fakes.repo.context = api
	return lane, api
}

// trustLines returns doctor's lines about the agent-context files.
func trustLines(out string) []string {
	var got []string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "the agent-context files are trusted") {
			got = append(got, l)
		}
	}
	return got
}

// reviewedMerge is a squash merge of pull request 42, with no review and no CODEOWNERS.
func reviewedMerge(t *testing.T) (string, *fakeContextAPI) {
	lane, api := trustHost(t, "commit_webflow_squash.json")
	api.pullsByCommit[mergedSHA] = loadAgentCtxFixture(t, "pulls_reviewed.json")
	return lane, api
}

func TestDoctorFailsWhereAClaimWouldRefuseTheContext(t *testing.T) {
	for name, c := range map[string]struct {
		host   func(t *testing.T) string
		commit string
		why    string
	}{
		"a direct push": {
			func(t *testing.T) string {
				lane, api := trustHost(t, "commit_unreviewed_push.json")
				api.pullsByCommit[pushedSHA] = loadAgentCtxFixture(t, "pulls_empty.json")
				return lane
			},
			pushedSHA, "direct push",
		},
		"a merge with no approval": {
			func(t *testing.T) string {
				lane, api := reviewedMerge(t)
				api.codeownersByRef["0000000000000000000000000000000000000002"] = map[string][]byte{
					".github/CODEOWNERS": loadAgentCtxFixture(t, "codeowners_dana.txt"),
				}
				return lane
			},
			mergedSHA, "no approving review",
		},
		"a base with no CODEOWNERS": {
			func(t *testing.T) string {
				lane, api := reviewedMerge(t)
				api.reviewsByPR[42] = loadAgentCtxFixture(t, "reviews_approved_head.json")
				return lane
			},
			mergedSHA, "no CODEOWNERS at base",
		},
	} {
		t.Run(name, func(t *testing.T) {
			code, out := doctor(t, c.host(t))
			got := trustLines(out)
			if code != 1 || len(got) != 1 || !strings.HasPrefix(got[0], "FAIL") ||
				!strings.Contains(got[0], "AGENTS.md at commit "+c.commit) {
				t.Fatalf("code %d, lines %q\n%s", code, got, out)
			}
			// The reason, then every step, in the order they have to happen.
			rest := out[strings.Index(out, got[0]):]
			for _, want := range []string{
				c.why,
				"1. first, have CODEOWNERS",
				"2. then, with that already merged, open a pull request",
				"3. have that owner approve the pull request on its final head",
				"4. merge it",
			} {
				i := strings.Index(rest, want)
				if i < 0 {
					t.Fatalf("no %q after what came before it\n%s", want, out)
				}
				rest = rest[i:]
			}
		})
	}
}

func TestDoctorSaysTrustedContextInOneOkLine(t *testing.T) {
	lane, _ := trustHost(t, "commit_signed_owner.json")
	code, out := doctor(t, lane)
	got := trustLines(out)
	if code != 0 || len(got) != 1 || !strings.HasPrefix(got[0], "ok ") {
		t.Fatalf("code %d, lines %q\n%s", code, got, out)
	}
	// doctor writes nothing, so it leaves no verdict cache for a claim.
	state, err := journal.DefaultRoot()
	if err != nil {
		t.Fatal(err)
	}
	if found, _ := filepath.Glob(filepath.Join(state, "*", agentctx.CacheFileName)); len(found) != 0 {
		t.Errorf("doctor wrote %v", found)
	}
}

func TestDoctorFailsWhenTheBaseDiffersFromTheDefaultBranch(t *testing.T) {
	lane, api := trustHost(t, "commit_signed_owner.json")
	api.files["AGENTS.md"] = []byte("# Other rules\n")
	code, out := doctor(t, lane)
	got := trustLines(out)
	if code != 1 || len(got) != 1 || !strings.HasPrefix(got[0], "FAIL") ||
		!strings.Contains(got[0], "AGENTS.md") || !strings.Contains(got[0], api.headSHA[:12]) {
		t.Fatalf("code %d, lines %q\n%s", code, got, out)
	}
}

func TestDoctorReportsAnUnreadableContextAsUnknown(t *testing.T) {
	for _, read := range []string{"/git/trees/", "/commits/" + mergedSHA + "/pulls", "/pulls/42/reviews"} {
		t.Run(read, func(t *testing.T) {
			lane, api := reviewedMerge(t)
			api.failOn = read
			code, out := doctor(t, lane)
			got := trustLines(out)
			if code != 1 || len(got) != 1 || !strings.HasPrefix(got[0], "FAIL") || !strings.Contains(got[0], "unknown") {
				t.Fatalf("code %d, lines %q\n%s", code, got, out)
			}
		})
	}
}

// A claim accepts what its cache holds for an unchanged head, so doctor must too.
func TestDoctorReadsTheClaimsVerdictCache(t *testing.T) {
	lane, api := trustHost(t, "commit_signed_owner.json")
	state, err := journal.DefaultRoot()
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := loadProject(lane)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state, a.Project.Name, agentctx.CacheFileName)
	m, err := agentctx.NewMatcher(nil)
	if err != nil {
		t.Fatal(err)
	}
	cache := agentctx.LoadCache("")
	cache.Heads["acme/widgets@main"] = agentctx.HeadCache{
		HeadSHA:     api.headSHA,
		Fingerprint: m.Fingerprint(),
		Files:       map[string]agentctx.FileBlob{"AGENTS.md": {SHA: testGitBlobSHA([]byte("# Rules\n")), Mode: "100644"}},
	}
	if err := agentctx.SaveCache(path, cache); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	code, out := doctor(t, lane)
	if code != 0 || api.countCalls("/git/trees/") != 0 {
		t.Fatalf("code %d, calls %v\n%s", code, api.calls, out)
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
		t.Errorf("doctor changed the cache: %v", err)
	}
}
