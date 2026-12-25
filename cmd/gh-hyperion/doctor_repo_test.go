package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

// doctorAdapter is the adapter of the project doctor runs in: rebase merging, two harnesses,
// and a board the fake serves.
const doctorAdapter = `[project]
board = "acme/3"
max_lanes = 2

[commands]
verify = "make verify"

[harness]
order = ["claude", "agy"]

[merge]
auto = "rebase"
`

// repoFake answers the REST reads doctor makes about the repository and the board token's
// owner, from files in testdata/doctor, and hands every other request to the fake the push
// tests use. A file name of "" answers 404.
type repoFake struct {
	t      *testing.T
	next   http.Handler
	repo   string  // GET /repos/acme/widgets, for the App's token
	user   string  // the same, for the board token (a user's)
	rules  string  // the rules in force on the base branch
	lane   string  // the rules in force on a lane branch
	scopes *string // X-OAuth-Scopes on GET /user; nil leaves the header out, as for a fine-grained token
	asked  []string
	// context answers the reads of the agent-context trust check.
	context *fakeContextAPI
}

func (f *repoFake) file(w http.ResponseWriter, name string) {
	if name == "" {
		w.WriteHeader(404)
		fmt.Fprint(w, `{"message": "Not Found"}`)
		return
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "doctor", name))
	if err != nil {
		f.t.Error(err)
		w.WriteHeader(500)
		return
	}
	w.Write(b)
}

func (f *repoFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch p := r.Method + " " + r.URL.Path; p {
	case "GET /repos/acme/widgets":
		f.asked = append(f.asked, p)
		switch bearer {
		case fakeToken:
			f.file(w, f.repo)
		case boardtest.Token:
			f.file(w, f.user)
		default:
			w.WriteHeader(401)
		}
	case "GET /repos/acme/widgets/rules/branches/main":
		f.asked = append(f.asked, p)
		if bearer != fakeToken {
			w.WriteHeader(401)
			return
		}
		f.file(w, f.rules)
	case "GET /repos/acme/widgets/rules/branches/" + doctorLaneBranch:
		f.asked = append(f.asked, p)
		if bearer != fakeToken {
			w.WriteHeader(401)
			return
		}
		f.file(w, f.lane)
	case "GET /user":
		f.asked = append(f.asked, p)
		if bearer != boardtest.Token {
			w.WriteHeader(401)
			return
		}
		if f.scopes != nil {
			w.Header().Set("X-OAuth-Scopes", *f.scopes)
		}
		fmt.Fprint(w, `{"login": "dana"}`)
	default:
		for _, prefix := range []string{"branches/", "git/trees/", "contents/", "commits"} {
			if f.context != nil && strings.HasPrefix(r.URL.Path, "/repos/acme/widgets/"+prefix) {
				f.context.ServeHTTP(w, r)
				return
			}
		}
		if f.context != nil && strings.HasPrefix(r.URL.Path, "/repos/acme/widgets/pulls/") && strings.HasSuffix(r.URL.Path, "/reviews") {
			f.context.ServeHTTP(w, r)
			return
		}
		f.next.ServeHTTP(w, r)
	}
}

// doctorFakes is what a test spoils to make one repository setting wrong.
type doctorFakes struct {
	repo  *repoFake
	board *boardtest.Server
}

// withRepoFakes puts the adapter in the lane and serves a healthy repository, rules and
// board in front of api, with a private home so no real configuration is read.
func withRepoFakes(t *testing.T, lane string, api http.Handler) *doctorFakes {
	t.Helper()
	if err := os.WriteFile(filepath.Join(lane, ".hyperion.toml"), []byte(doctorAdapter), 0o644); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	writeClaudeToken(t)

	scopes := "project, read:user"
	fake := &repoFake{t: t, next: api, repo: "repo-ok.json", user: "repo-ok.json", rules: "rules-ok.json", lane: "lane-rules-ok.json", scopes: &scopes}
	// The trust check reads project.base locally and compares it with GitHub's default branch.
	gitIn(t, lane, "update-ref", "refs/remotes/origin/main", "HEAD")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	fake.context = newFakeContextAPI(t, lane)
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	old := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = old })

	bs := boardtest.New(t).On("Project", "project.json")
	boardAPI = bs.URL
	t.Setenv(board.TokenEnv, boardtest.Token)
	return &doctorFakes{repo: fake, board: bs}
}

// lines splits doctor's output by its first word: "ok", "FAIL" or "info".
func lines(out, kind string) []string {
	var got []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, kind+" ") {
			got = append(got, l)
		}
	}
	return got
}

func TestDoctorReportsHealthyRepositorySettings(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	code, out := doctor(t, lane)
	if code != 0 || len(lines(out, "FAIL")) != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	for _, want := range []string{
		"the adapter loads",
		"acme/widgets allows auto-merge",
		"merge.auto = rebase is a merge method acme/widgets allows (allowed: rebase)",
		"main requires status checks (lint, test)",
		"the rules on main allow merging by rebase",
		"the rules on a lane branch let the App create, update and force-push it",
		"the board token has the project scope",
		"the board acme/3 is reachable",
		"the Claude Code token file is usable",
	} {
		found := false
		for _, l := range lines(out, "ok") {
			found = found || strings.Contains(l, want)
		}
		if !found {
			t.Errorf("no ok line for %q\n%s", want, out)
		}
	}
}

func TestDoctorFailsClosedOnRepositorySettings(t *testing.T) {
	scopes := func(s string) *string { return &s }
	for name, c := range map[string]struct {
		spoil func(f *doctorFakes)
		fails string // the rule that fails
		fix   string // what its fix line names
	}{
		"auto-merge off": {
			func(f *doctorFakes) { f.repo.repo = "repo-no-auto-merge.json" },
			"acme/widgets allows auto-merge", "Allow auto-merge",
		},
		"rebase merging off": {
			func(f *doctorFakes) { f.repo.repo = "repo-squash-only.json" },
			"merge.auto = rebase is a merge method acme/widgets allows (allowed: squash)", "Allow rebase merging",
		},
		"settings neither token can read": {
			func(f *doctorFakes) { f.repo.repo, f.repo.user = "repo-hidden.json", "repo-hidden.json" },
			"acme/widgets allows auto-merge", "could not be read",
		},
		"repository not readable": {
			func(f *doctorFakes) { f.repo.repo, f.repo.user = "", "" },
			"acme/widgets allows auto-merge", "404",
		},
		"no required checks": {
			func(f *doctorFakes) { f.repo.rules = "rules-no-checks.json" },
			"main requires status checks", "Rulesets",
		},
		"an empty list of required checks": {
			func(f *doctorFakes) { f.repo.rules = "rules-empty-checks.json" },
			"main requires status checks", "Rulesets",
		},
		"rules not readable": {
			func(f *doctorFakes) { f.repo.rules = "" },
			"main requires status checks", "could not be read",
		},
		"a ruleset allows squash only": {
			func(f *doctorFakes) { f.repo.rules = "rules-squash-only.json" },
			"the rules on main allow merging by rebase", "allowed merge methods",
		},
		"lane branches blocked": {
			func(f *doctorFakes) { f.repo.lane = "lane-rules-blocked.json" },
			"the rules on a lane branch let the App", "bypass list",
		},
		"lane branch rules not readable": {
			func(f *doctorFakes) { f.repo.lane = "" },
			"the rules on a lane branch let the App", "could not be read",
		},
		"board token without the project scope": {
			func(f *doctorFakes) { f.repo.scopes = scopes("repo, read:user") },
			"the board token has the project scope", "scope",
		},
		"board token with an empty scope list": {
			func(f *doctorFakes) { f.repo.scopes = scopes("") },
			"the board token has the project scope", "scope",
		},
		"board not reachable": {
			func(f *doctorFakes) { f.board.Reset("Project").OnRaw("Project", 500, `{"message": "boom"}`) },
			"the board acme/3 is reachable", "acme/3",
		},
		"board token with too few scopes for the board": {
			func(f *doctorFakes) { f.board.Reset("Project").On("Project", "error-scope.json") },
			"the board acme/3 is reachable", "project",
		},
	} {
		t.Run(name, func(t *testing.T) {
			lane, _, _, fakes := doctorHost(t)
			c.spoil(fakes)
			code, out := doctor(t, lane)
			if code != 1 {
				t.Fatalf("code %d, want 1\n%s", code, out)
			}
			failing := lines(out, "FAIL")
			// A repository no token can read also leaves unknown the agent-context trust and
			// whether the deny list applies.
			if name == "repository not readable" && len(failing) == 3 && strings.Contains(failing[0], "unknown") && strings.Contains(failing[1], "deny list") {
				failing = failing[2:]
			}
			if len(failing) != 1 || !strings.Contains(failing[0], c.fails) {
				t.Fatalf("want only %q to fail, got %q\n%s", c.fails, failing, out)
			}
			if !strings.Contains(out, "fix: ") || !strings.Contains(out[strings.Index(out, failing[0]):], c.fix) {
				t.Fatalf("the fix under %q does not name %q\n%s", failing[0], c.fix, out)
			}
		})
	}
}

func TestDoctorReadsMergeSettingsWithTheBoardTokenWhenTheAppCannot(t *testing.T) {
	lane, _, _, fakes := doctorHost(t)
	fakes.repo.repo = "repo-hidden.json"
	code, out := doctor(t, lane)
	if code != 0 || !strings.Contains(out, "ok    acme/widgets allows auto-merge") {
		t.Fatalf("code %d\n%s", code, out)
	}
	// The user's token reads what the App's cannot, and says the setting is off when it is.
	fakes.repo.user = "repo-no-auto-merge.json"
	code, out = doctor(t, lane)
	if code != 1 || !strings.Contains(out, "FAIL  acme/widgets allows auto-merge") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestDoctorAcceptsABoardTokenThatListsNoScopes(t *testing.T) {
	// A fine-grained token carries no X-OAuth-Scopes header: reaching the board is the proof.
	lane, _, _, fakes := doctorHost(t)
	fakes.repo.scopes = nil
	code, out := doctor(t, lane)
	if code != 0 || len(lines(out, "FAIL")) != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	if !strings.Contains(out, "the board token has the project scope (not listed for this token") {
		t.Fatalf("no line saying the scopes are not listed\n%s", out)
	}
}

func TestDoctorFailsWithoutABoardToken(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	t.Setenv(board.TokenEnv, "")
	code, out := doctor(t, lane)
	failing := lines(out, "FAIL")
	if code != 1 || len(failing) == 0 || !strings.Contains(failing[0], "the board token has the project scope") {
		t.Fatalf("code %d\n%s", code, out)
	}
	if !strings.Contains(out, board.TokenEnv) {
		t.Fatalf("the fix does not name %s\n%s", board.TokenEnv, out)
	}
}

func TestDoctorFailsWithoutAnAdapter(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	os.Remove(filepath.Join(lane, ".hyperion.toml"))
	code, out := doctor(t, lane)
	if code != 1 || !strings.Contains(out, "FAIL  the adapter loads") || !strings.Contains(out, "hyp adapter check") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestDoctorSaysRepositorySettingsNeedTheApp(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	t.Setenv("HYPERION_APP_ID", "")
	code, out := doctor(t, lane)
	if code != 1 || !strings.Contains(out, "FAIL  acme/widgets allows auto-merge") || !strings.Contains(out, "load the App first") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestDoctorReadsSettingsWithAReadOnlyTokenItRevokes(t *testing.T) {
	lane, api, _, _ := doctorHost(t)
	if code, out := doctor(t, lane); code != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	for _, p := range api.perms {
		for k, v := range p {
			if v != "read" {
				t.Errorf("doctor minted a token with %s: %v", k, v)
			}
		}
	}
	if len(api.perms) == 0 || api.revoked != len(api.perms) {
		t.Fatalf("minted %d tokens, revoked %d", len(api.perms), api.revoked)
	}
}

func TestDoctorShowsNoRepositoryToken(t *testing.T) {
	lane, _, _, fakes := doctorHost(t)
	for _, spoil := range []func(){
		func() {},
		func() { fakes.repo.repo, fakes.repo.user = "repo-hidden.json", "repo-hidden.json" },
		func() { fakes.board.Reset("Project").OnRaw("Project", 500, `{"message": "boom"}`) },
	} {
		spoil()
		_, out := doctor(t, lane)
		if strings.Contains(out, boardtest.Token) || strings.Contains(out, fakeToken) {
			t.Fatalf("doctor printed a token\n%s", out)
		}
	}
}

func TestDoctorListsAgentContextOutsideTheRepository(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	home := os.Getenv("HOME")
	mk := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	mk(filepath.Join(home, ".claude", "CLAUDE.md"), "rules\n", 0o644)
	shared := filepath.Join(home, ".agents", "skills", "hyperion")
	mk(filepath.Join(shared, "SKILL.md"), "x\n", 0o644)
	mk(filepath.Join(home, ".gemini", "config", "skills.json"), "{}\n", 0o644)

	code, out := doctor(t, lane)
	if code != 0 {
		t.Fatalf("listing the context must never fail the run: code %d\n%s", code, out)
	}
	info := strings.Join(lines(out, "info"), "\n")
	if strings.Contains(info, filepath.Join(home, ".claude", "CLAUDE.md")) {
		t.Errorf("the user's own Claude Code config is listed as context a lane loads\n%s", out)
	}
	for _, want := range []string{
		"claude: lanes run with a private config directory, ",
		"agy: " + filepath.Join(home, ".gemini", "config", "skills.json") + " (writable)",
		"agy: " + filepath.Join(home, ".agents", "skills", "hyperion") + " (writable)",
		"agy: " + filepath.Join(home, ".gemini", "GEMINI.md") + " (absent",
	} {
		if !strings.Contains(info, want) {
			t.Errorf("no info line containing %q\n%s", want, out)
		}
	}
}

func TestDoctorListsOnlyTheHarnessesTheAdapterOrders(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	adapter := strings.Replace(doctorAdapter, `["claude", "agy"]`, `["agy"]`, 1)
	os.WriteFile(filepath.Join(lane, ".hyperion.toml"), []byte(adapter), 0o644)
	_, out := doctor(t, lane)
	if strings.Contains(strings.Join(lines(out, "info"), "\n"), "claude:") {
		t.Fatalf("listed a harness the adapter does not order\n%s", out)
	}
	if !strings.Contains(out, "info  agy: ") {
		t.Fatalf("no agy lines\n%s", out)
	}
}
