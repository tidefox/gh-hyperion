package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
)

const fakeToken = "ghs_fake_installation_token"

// fakeAPI is GitHub's REST API for one repository, acme/widgets, recording each token minted.
type fakeAPI struct {
	t          *testing.T
	mu         sync.Mutex
	perms      []map[string]any
	revoked    int
	openPR     bool
	prs        []fakePR // pull requests on the branch, in addition to openPR
	created    map[string]any
	failPRs    bool          // answer the open pull request lookup with a server error
	failAllPRs bool          // answer the all-state pull request lookup with a server error
	inst       string        // the installation response; a default when empty, "404" for none
	expiresIn  time.Duration // when set, the expires_at of each token minted, from now

	author      string           // the login of the pull request's author, when set
	reviews     []map[string]any // each review request received
	failReview  bool             // refuse review requests as GitHub refuses a non-collaborator
	comments    []string         // each PR comment posted
	failComment bool             // fail PR comment posts
	edited      []string         // each body the pull request was given after it was opened
	failEdit    bool             // refuse a new body
}

type fakePR struct {
	number   int
	state    string // "open" or "closed"
	mergedAt string // RFC3339 timestamp when merged, empty when not
}

func (p fakePR) json(author string) string {
	merged := "null"
	if p.mergedAt != "" {
		merged = strconv.Quote(p.mergedAt)
	}
	user := ""
	if author != "" {
		user = fmt.Sprintf(`, "user": {"login": %q}`, author)
	}
	return fmt.Sprintf(`{"number": %d, "html_url": "https://github.com/acme/widgets/pull/%d", "state": %q, "merged_at": %s%s}`,
		p.number, p.number, p.state, merged, user)
}

// prJSON is the pull request as the API answers with it.
func (f *fakeAPI) prJSON() string {
	pr := fakePR{number: 5, state: "open"}.json(f.author)
	body, _ := f.created["body"].(string)
	if n := len(f.edited); n > 0 {
		body = f.edited[n-1]
	}
	b, _ := json.Marshal(body)
	return strings.TrimSuffix(pr, "}") + `, "body": ` + string(b) + "}"
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	tokenOnly := func() bool {
		if auth != fakeToken {
			w.WriteHeader(401)
			return false
		}
		return true
	}
	switch p := r.Method + " " + r.URL.Path; p {
	case "GET /repos/acme/widgets/installation":
		switch f.inst {
		case "":
			fmt.Fprint(w, `{"id": 7, "app_slug": "acme-hyperion", "repository_selection": "selected",
				"permissions": {"contents": "write", "pull_requests": "write", "metadata": "read"}}`)
		case "404":
			w.WriteHeader(404)
			fmt.Fprint(w, `{"message": "Not Found"}`)
		default:
			fmt.Fprint(w, f.inst)
		}
	case "GET /app":
		fmt.Fprint(w, `{"id": 1, "slug": "acme-hyperion"}`)
	case "GET /app/installations":
		fmt.Fprint(w, `[]`)
	case "POST /app/installations/7/access_tokens":
		var body struct {
			Repositories []string       `json:"repositories"`
			Permissions  map[string]any `json:"permissions"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if !reflect.DeepEqual(body.Repositories, []string{"widgets"}) {
			f.t.Errorf("token for %v", body.Repositories)
		}
		f.perms = append(f.perms, body.Permissions)
		if f.expiresIn != 0 {
			fmt.Fprintf(w, `{"token": %q, "expires_at": %q}`, fakeToken, time.Now().Add(f.expiresIn).UTC().Format(time.RFC3339))
			return
		}
		fmt.Fprintf(w, `{"token": %q}`, fakeToken)
	case "DELETE /installation/token":
		if tokenOnly() {
			f.revoked++
			w.WriteHeader(204)
		}
	case "GET /repos/acme/widgets":
		if tokenOnly() {
			fmt.Fprint(w, `{"default_branch": "main"}`)
		}
	case "GET /repos/acme/widgets/contents/.hyperion.toml":
		// push reads merge.auto from the default branch after opening a pull request; this
		// repository has no adapter there, so nothing is armed.
		if tokenOnly() {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"message": "Not Found"}`)
		}
	case "GET /repos/acme/widgets/pulls":
		if !tokenOnly() {
			return
		}
		state := r.URL.Query().Get("state")
		if (state == "all" && f.failAllPRs) || (state != "all" && f.failPRs) {
			w.WriteHeader(500)
			return
		}
		if got := r.URL.Query().Get("head"); got != "acme:feat/x" {
			f.t.Errorf("pulls?head=%s", got)
		}
		var out []string
		if f.openPR {
			out = append(out, f.prJSON())
		}
		for _, p := range f.prs {
			if state == "all" || p.state == state {
				out = append(out, p.json(f.author))
			}
		}
		fmt.Fprint(w, "["+strings.Join(out, ",")+"]")
	case "POST /repos/acme/widgets/pulls":
		if !tokenOnly() {
			return
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &f.created)
		f.openPR = true
		w.WriteHeader(201)
		fmt.Fprint(w, f.prJSON())
	case "PATCH /repos/acme/widgets/pulls/5":
		if !tokenOnly() {
			return
		}
		if f.failEdit {
			w.WriteHeader(403)
			fmt.Fprint(w, `{"message": "Resource not accessible by integration"}`)
			return
		}
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if len(body) != 1 {
			f.t.Errorf("a push changed more than the body: %v", body)
		}
		f.edited = append(f.edited, body["body"])
		fmt.Fprint(w, f.prJSON())
	case "POST /repos/acme/widgets/issues/5/comments":
		if !tokenOnly() {
			return
		}
		if f.failComment {
			w.WriteHeader(403)
			fmt.Fprint(w, `{"message": "Resource not accessible by integration"}`)
			return
		}
		var body struct {
			Body string `json:"body"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		f.comments = append(f.comments, body.Body)
		w.WriteHeader(201)
		fmt.Fprint(w, `{}`)
	case "POST /repos/acme/widgets/pulls/5/requested_reviewers":
		if !tokenOnly() {
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if f.failReview {
			w.WriteHeader(422)
			fmt.Fprint(w, `{"message": "Reviews may only be requested from collaborators."}`)
			return
		}
		f.reviews = append(f.reviews, body)
		w.WriteHeader(201)
		fmt.Fprint(w, `{}`)
	default:
		f.t.Errorf("unexpected %s", p)
		w.WriteHeader(500)
	}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=Dana", "GIT_AUTHOR_EMAIL=dana@example.com",
		"GIT_COMMITTER_NAME=Dana", "GIT_COMMITTER_EMAIL=dana@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// setup makes a lane repository on feat/x with origin at acme/widgets, a local "GitHub"
// that pushes land in, an App key in a temp dir, and the fake API.
func setup(t *testing.T) (lane, remote string, api *fakeAPI) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	lane, remote = filepath.Join(root, "lane"), filepath.Join(root, "remote.git")
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=Acme Bot", "GIT_AUTHOR_EMAIL=bot@example.com",
			"GIT_COMMITTER_NAME=Acme Bot", "GIT_COMMITTER_EMAIL=bot@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	os.Mkdir(lane, 0o755)
	git(root, "init", "-q", "--bare", "-b", "main", remote)
	git(lane, "init", "-q", "-b", "main")
	git(lane, "commit", "-q", "--allow-empty", "-m", "chore: start")
	git(lane, "push", "-q", remote, "main")
	git(lane, "remote", "add", "origin", "https://github.com/acme/widgets.git")
	git(lane, "switch", "-q", "-c", "feat/x")
	git(lane, "commit", "-q", "--allow-empty", "-m", "feat: add a widget")

	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(root, "app.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})
	os.WriteFile(keyPath, pemBytes, 0o600)

	api = &fakeAPI{t: t}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	t.Setenv("HYPERION_APP_ID", "123456")
	t.Setenv("HYPERION_APP_KEY", keyPath)
	t.Setenv(board.TokenEnv, "")
	oldURL, oldAPI, oldBoardAPI, oldGh := pushURL, apiBase, boardAPI, ghToken
	pushURL, apiBase = func(push.Remote) string { return remote }, srv.URL
	ghToken = func(context.Context) (string, error) { return "", errors.New("no board token in test") }
	t.Cleanup(func() { pushURL, apiBase, boardAPI, ghToken = oldURL, oldAPI, oldBoardAPI, oldGh })
	return lane, remote, api
}

func TestPushOpensThenUpdatesPR(t *testing.T) {
	lane, remote, api := setup(t)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", lane}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	if !strings.Contains(out.String(), "opened #5") {
		t.Fatalf("out %q", &out)
	}
	if api.created["title"] != "feat: add a widget" || api.created["head"] != "feat/x" || api.created["base"] != "main" {
		t.Fatalf("created %v", api.created)
	}
	wantPerms := []map[string]any{
		{"contents": "write", "pull_requests": "read", "metadata": "read"},
		{"pull_requests": "write", "contents": "read", "metadata": "read"},
	}
	if !reflect.DeepEqual(api.perms, wantPerms) {
		t.Fatalf("tokens minted with %v, want %v", api.perms, wantPerms)
	}
	if api.revoked != 2 {
		t.Fatalf("revoked %d of 2 tokens", api.revoked)
	}
	cmd := exec.Command("git", "-C", remote, "rev-parse", "--verify", "refs/heads/feat/x")
	if err := cmd.Run(); err != nil {
		t.Fatal("branch not pushed")
	}

	out.Reset()
	if code := run([]string{"push", "-C", lane}, &out, &errb); code != 0 || !strings.Contains(out.String(), "updated #5") {
		t.Fatalf("second push: code %d, out %q, err %q", code, &out, &errb)
	}
	if strings.Contains(out.String()+errb.String(), fakeToken) {
		t.Fatal("the token reached the output")
	}
}

func TestPushRefusesDefaultBranch(t *testing.T) {
	lane, _, api := setup(t)
	exec.Command("git", "-C", lane, "switch", "-q", "main").Run()
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", lane, "--no-pr"}, &out, &errb); code != 1 {
		t.Fatalf("code %d, want 1", code)
	}
	if !strings.Contains(errb.String(), "default branch") {
		t.Fatalf("err %q", &errb)
	}
	if api.revoked != 1 {
		t.Fatalf("revoked %d of 1 token", api.revoked)
	}
}

func TestPushNeedsAppID(t *testing.T) {
	lane, _, _ := setup(t)
	t.Setenv("HYPERION_APP_ID", "")
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", lane}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "HYPERION_APP_ID") {
		t.Fatalf("code %d, err %q", code, &errb)
	}
}

func TestPushForceLeasesOnWhatHypPushed(t *testing.T) {
	lane, remote, _ := setup(t)
	var out, errb bytes.Buffer
	pushForce := func() int {
		out.Reset()
		errb.Reset()
		return run([]string{"push", "-C", lane, "--force", "--no-pr"}, &out, &errb)
	}
	if code := run([]string{"push", "-C", lane, "--no-pr"}, &out, &errb); code != 0 {
		t.Fatalf("first push: %s", &errb)
	}
	if got := gitIn(t, lane, "rev-parse", "refs/remotes/origin/feat/x"); got != gitIn(t, lane, "rev-parse", "HEAD") {
		t.Fatal("pushed commit not recorded")
	}

	// The lane rebases its own work: --force replaces it.
	gitIn(t, lane, "commit", "-q", "--amend", "--allow-empty", "-m", "feat: add a widget, reworded")
	if code := pushForce(); code != 0 {
		t.Fatalf("force after amend: %s", &errb)
	}

	// Someone adds a commit on the pull request, then the lane rebases: --force must refuse.
	other := filepath.Join(t.TempDir(), "other")
	gitIn(t, filepath.Dir(other), "clone", "-q", "-b", "feat/x", remote, other)
	gitIn(t, other, "commit", "-q", "--allow-empty", "-m", "fix: review suggestion")
	gitIn(t, other, "push", "-q", "origin", "feat/x")
	theirs := gitIn(t, other, "rev-parse", "HEAD")
	gitIn(t, lane, "commit", "-q", "--amend", "--allow-empty", "-m", "feat: add a widget, again")
	if code := pushForce(); code != 1 || !strings.Contains(errb.String(), "moved on GitHub") {
		t.Fatalf("force over someone's commit: code %d, err %q", code, &errb)
	}
	if got := gitIn(t, remote, "rev-parse", "refs/heads/feat/x"); got != theirs {
		t.Fatal("their commit was dropped")
	}

	// No record of pushing a branch that exists on GitHub: refuse rather than guess.
	gitIn(t, lane, "update-ref", "-d", "refs/remotes/origin/feat/x")
	if code := pushForce(); code != 1 || !strings.Contains(errb.String(), "no record") {
		t.Fatalf("force without a record: code %d, err %q", code, &errb)
	}
}

// In a lane, a push is journaled with its commit and pull request: the foreman starts its
// deadlines from it and finds the pull request by it. A failed push is journaled too.
func TestPushJournalsInALane(t *testing.T) {
	laneDir, _, api := setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, _ := journal.New("")
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x", Worktree: laneDir, Root: prePRProject(t, "")}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	passHead(t, jr, rec.Project, rec.Item, laneDir)
	// The agent points the worktree's copy at another lane: the push is still journaled as
	// this lane's, from the state directory's record.
	os.WriteFile(lanerec.RecordPath(laneDir), []byte(`{"project":"acme-widgets","item":"PVTI_elsewhere","worktree":"`+laneDir+`"}`), 0o644)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d, err %q", code, &errb)
	}
	es, err := jr.Read("acme-widgets", "PVTI_x")
	if other, _ := jr.Read("acme-widgets", "PVTI_elsewhere"); len(other) != 0 {
		t.Fatalf("a push was journaled in a lane the worktree's copy named: %+v", other)
	}
	head := gitIn(t, laneDir, "rev-parse", "HEAD")
	es = nonVerifyEntries(es)
	if err != nil || len(es) != 1 || es[0].Kind != "push" || es[0].Fields["sha"] != head || es[0].Fields["pr"] != float64(5) ||
		es[0].Fields["branch"] != "feat/x" || !strings.Contains(es[0].Fields["url"].(string), "/pull/5") {
		t.Fatalf("journal %+v, %v", es, err)
	}

	// The default branch is refused after the token was minted: a failure, journaled.
	exec.Command("git", "-C", laneDir, "switch", "-q", "main").Run()
	passHead(t, jr, rec.Project, rec.Item, laneDir)
	out.Reset()
	if code := run([]string{"push", "-C", laneDir, "--no-pr"}, &out, &errb); code != 1 {
		t.Fatalf("code %d", code)
	}
	es, _ = jr.Read("acme-widgets", "PVTI_x")
	es = nonVerifyEntries(es)
	if len(es) != 2 || es[1].Kind != "push_failed" || !strings.Contains(es[1].Fields["output"].(string), "default branch") {
		t.Fatalf("journal %+v", es)
	}
	_ = api
}

func TestPushOutsideALaneWritesNoJournal(t *testing.T) {
	laneDir, _, _ := setup(t)
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d, err %q", code, &errb)
	}
	if entries, _ := os.ReadDir(state); len(entries) != 0 {
		t.Errorf("state dir holds %v", entries)
	}
}

// prePRProject makes a project's main checkout whose adapter sets commands.pre_pr (none when
// it is empty), and returns it.
func prePRProject(t *testing.T, prePR string) string {
	t.Helper()
	root := t.TempDir()
	toml := "[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\n\n[commands]\nverify = \"true\"\n"
	if prePR != "" {
		toml += "pre_pr = " + strconv.Quote(prePR) + "\n"
	}
	toml += "\n[deadlines]\nlane_turn_minutes = 1\n"
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// prePRLane makes a lane whose project sets pre_pr, and returns its worktree and journal.
func prePRLane(t *testing.T, prePR string) (laneDir string, jr *journal.Journal, api *fakeAPI) {
	t.Helper()
	laneDir, _, api = setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, _ = journal.New("")
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x", Worktree: laneDir, Root: prePRProject(t, prePR)}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	return laneDir, jr, api
}

// commands.pre_pr runs in the lane's worktree, from the adapter in the project's main
// checkout, before anything is pushed; a pass changes nothing else.
func TestPushRunsPrePR(t *testing.T) {
	outDir := t.TempDir()
	ranFile := filepath.Join(outDir, "ran.txt")
	envFile := filepath.Join(outDir, "env.txt")
	laneDir, jr, api := prePRLane(t, "pwd > "+ranFile+"; env > "+envFile)
	t.Setenv("PRE_PR_CHECK", "x") // anything in hyp's environment reaches the check, bar credentials and HYPERION_ variables
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	if !strings.Contains(out.String(), "running commands.pre_pr") || !strings.Contains(out.String(), "opened #5") {
		t.Fatalf("out %q", &out)
	}
	ran, err := os.ReadFile(ranFile)
	if err != nil || strings.TrimSpace(string(ran)) != laneDir {
		t.Fatalf("pre_pr ran in %q, %v; want the worktree %s", ran, err, laneDir)
	}
	env, _ := os.ReadFile(envFile)
	for _, v := range []string{"HYPERION_APP_ID=", "HYPERION_APP_KEY="} {
		if strings.Contains(string(env), v) {
			t.Errorf("the check saw %s", v)
		}
	}
	if !strings.Contains(string(env), "PRE_PR_CHECK=x") {
		t.Errorf("the check lost the rest of the environment")
	}
	es, _ := jr.Read("acme-widgets", "PVTI_x")
	if len(es) != 2 || es[0].Kind != lanerec.KindVerifyPassed || es[1].Kind != lanerec.KindPush || len(api.perms) != 2 {
		t.Fatalf("journal %+v, tokens %v", es, api.perms)
	}
}

// A failing pre_pr stops the push and the pull request, before any token exists, and is
// journaled as pre_pr_failed (the foreman wakes the lane for it) with the end of its output.
func TestPushStopsOnFailingPrePR(t *testing.T) {
	laneDir, jr, api := prePRLane(t, "echo first; yes line | head -3000; echo 'scrub: found a secret' >&2; exit 3")
	head := gitIn(t, laneDir, "rev-parse", "HEAD")
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 1 {
		t.Fatalf("code %d, want 1\nout: %s", code, &out)
	}
	if !strings.Contains(errb.String(), "scrub: found a secret") || !strings.Contains(errb.String(), "exit code 3") ||
		!strings.Contains(errb.String(), "nothing was pushed") {
		t.Errorf("err %q", &errb)
	}
	if len(api.perms) != 0 || api.created != nil {
		t.Errorf("a token was minted (%v) or a pull request opened (%v)", api.perms, api.created)
	}
	es, err := jr.Read("acme-widgets", "PVTI_x")
	if err != nil || len(es) != 1 || es[0].Kind != "pre_pr_failed" {
		t.Fatalf("journal %+v, %v", es, err)
	}
	f := es[0].Fields
	output, _ := f["output"].(string)
	if f["sha"] != head || f["branch"] != "feat/x" || f["exit"] != float64(3) || f["timed_out"] != false || f["command"] == "" ||
		!strings.HasSuffix(output, "scrub: found a secret") || strings.Contains(output, "first") || len(output) > 8100 ||
		!strings.Contains(f["reason"].(string), "failed before the pull request was opened") {
		t.Errorf("fields %+v", f)
	}
}

// A project with no pre_pr, and a push that opens no pull request, run nothing.
func TestPushWithoutPrePRRunsNothing(t *testing.T) {
	laneDir, jr, _ := prePRLane(t, "")
	passHead(t, jr, "acme-widgets", "PVTI_x", laneDir)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 || strings.Contains(out.String(), "pre_pr") {
		t.Fatalf("code %d, out %q, err %q", code, &out, &errb)
	}
	if es, _ := jr.Read("acme-widgets", "PVTI_x"); len(nonVerifyEntries(es)) != 1 || nonVerifyEntries(es)[0].Kind != "push" {
		t.Fatalf("journal %+v", es)
	}

	laneDir, jr, _ = prePRLane(t, "exit 1")
	passHead(t, jr, "acme-widgets", "PVTI_x", laneDir)
	out.Reset()
	if code := run([]string{"push", "-C", laneDir, "--no-pr"}, &out, &errb); code != 0 {
		t.Fatalf("--no-pr: code %d, err %q", code, &errb)
	}
}

// The adapter is the project's, not the worktree's: a lane that edits its own copy changes
// nothing, and a project's adapter that cannot be read stops the push.
func TestPushReadsPrePRFromTheMainCheckout(t *testing.T) {
	laneDir, jr, _ := prePRLane(t, "exit 1")
	os.WriteFile(filepath.Join(laneDir, ".hyperion.toml"), []byte("[commands]\npre_pr = \"true\"\n"), 0o644)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 1 {
		t.Fatalf("code %d: the lane's own adapter passed its pre_pr\nerr %q", code, &errb)
	}
	if es, _ := jr.Read("acme-widgets", "PVTI_x"); len(es) != 1 || es[0].Kind != "pre_pr_failed" {
		t.Fatalf("journal %+v", es)
	}

	laneDir, jr, _ = prePRLane(t, "true")
	rec, _ := lanerec.FindState(jr, laneDir)
	os.WriteFile(filepath.Join(rec.Root, ".hyperion.toml"), []byte("not toml ["), 0o644)
	errb.Reset()
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "adapter cannot be loaded") {
		t.Fatalf("code %d, err %q", code, &errb)
	}
}

// A pre_pr that runs past deadlines.lane_turn_minutes is stopped and fails the push.
func TestPushPrePRTimesOut(t *testing.T) {
	laneDir, jr, _ := prePRLane(t, "sleep 30")
	old := minuteUnit
	minuteUnit = 100 * time.Millisecond // lane_turn_minutes = 1
	t.Cleanup(func() { minuteUnit = old })
	var out, errb bytes.Buffer
	start := time.Now()
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 1 || time.Since(start) > 20*time.Second {
		t.Fatalf("code %d after %v, err %q", code, time.Since(start), &errb)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_x")
	if len(es) != 1 || es[0].Kind != "pre_pr_failed" || es[0].Fields["timed_out"] != true || !strings.Contains(es[0].Fields["reason"].(string), "did not finish within") {
		t.Fatalf("journal %+v", es)
	}
}

func TestPushRefusesCommitsThatBreakAttribution(t *testing.T) {
	lane, _, api := setup(t)
	toml := "[project]\nboard = \"acme/3\"\n[commands]\nverify = \"true\"\n[attribution]\n" +
		"bots = [\"bot@example.com\"]\nhuman_coauthor = \"Dana <dana@example.com>\"\n"
	if err := os.WriteFile(filepath.Join(lane, ".hyperion.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	amend := func(msg string) {
		t.Helper()
		cmd := exec.Command("git", "commit", "-q", "--amend", "--allow-empty", "-m", msg)
		cmd.Dir = lane
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=Acme Bot", "GIT_AUTHOR_EMAIL=bot@example.com",
			"GIT_COMMITTER_NAME=Acme Bot", "GIT_COMMITTER_EMAIL=bot@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("amend: %v\n%s", err, out)
		}
	}
	// origin's main is known, so only the branch's own commit is what the push adds.
	gitIn(t, lane, "update-ref", "refs/remotes/origin/main", "main")

	amend("feat: add a widget\n\nAssisted-by: claude-code:claude-opus-5-5\nCo-authored-by: Claude Opus 5.5 <noreply@anthropic.com>")
	var out, errb bytes.Buffer
	code := run([]string{"push", "-C", lane}, &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "attribution policy") || !strings.Contains(errb.String(), "Claude Opus 5.5") {
		t.Fatalf("AI co-author: code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	if len(api.perms) != 0 {
		t.Fatalf("a token was minted before the refusal: %v", api.perms)
	}

	amend("feat: add a widget\n\nAssisted-by: claude-code:claude-opus-5-5\nCo-authored-by: Dana <dana@example.com>")
	out.Reset()
	errb.Reset()
	if code := run([]string{"push", "-C", lane}, &out, &errb); code != 0 {
		t.Fatalf("good commit: code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
}

func remoteHasBranch(remote, branch string) bool {
	return exec.Command("git", "-C", remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

// A branch whose pull request already merged is always refused — even with --force, --no-pr,
// --reopen-pr, or another open pull request — and nothing is pushed, so a deleted branch is
// never recreated.
func TestPushRefusesMergedBranch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		openPR bool
		empty  bool
	}{
		{"plain", nil, false, false},
		{"force", []string{"--force"}, false, false},
		{"no-pr", []string{"--no-pr"}, false, false},
		{"reopen-pr", []string{"--reopen-pr"}, false, false},
		{"merged wins over open", nil, true, false},
		{"merged wins over empty", nil, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lane, remote, api := setup(t)
			if tc.empty {
				gitIn(t, lane, "reset", "-q", "--hard", "main")
			}
			api.openPR = tc.openPR
			api.prs = []fakePR{{number: 4, state: "closed", mergedAt: "2026-12-13T00:00:00Z"}}
			var out, errb bytes.Buffer
			args := append([]string{"push", "-C", lane}, tc.args...)
			code := run(args, &out, &errb)
			if code != 1 {
				t.Fatalf("code %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
			}
			msg := errb.String()
			if !strings.Contains(msg, "#4") || !strings.Contains(msg, "merged") || !strings.Contains(msg, "new branch") {
				t.Errorf("err %q: want merged PR #4 and advice to start a new branch", msg)
			}
			if strings.Contains(out.String()+msg, fakeToken) {
				t.Fatal("the token reached the output")
			}
			if remoteHasBranch(remote, "feat/x") {
				t.Error("the merged branch was pushed to remote")
			}
			if api.created != nil {
				t.Errorf("a pull request was opened: %v", api.created)
			}
			if api.revoked != len(api.perms) {
				t.Errorf("minted %d tokens, revoked %d", len(api.perms), api.revoked)
			}
		})
	}
}

// A branch whose pull request closed without merging is refused unless --reopen-pr is passed;
// nothing is pushed on refusal, and --reopen-pr pushes and opens a new pull request. Once an
// open pull request exists beside an older closed one, later pushes do not need --reopen-pr.
func TestPushRefusesClosedBranchUnlessReopenPR(t *testing.T) {
	lane, remote, api := setup(t)
	api.prs = []fakePR{{number: 3, state: "closed"}}

	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", lane}, &out, &errb); code != 1 {
		t.Fatalf("without --reopen-pr: code %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
	}
	if !strings.Contains(errb.String(), "#3") || !strings.Contains(errb.String(), "--reopen-pr") {
		t.Errorf("err %q: want closed PR #3 and --reopen-pr hint", &errb)
	}
	if remoteHasBranch(remote, "feat/x") {
		t.Fatal("the closed branch was pushed without --reopen-pr")
	}
	if api.created != nil {
		t.Fatalf("a pull request was opened without --reopen-pr: %v", api.created)
	}
	if api.revoked != len(api.perms) {
		t.Fatalf("minted %d tokens, revoked %d", len(api.perms), api.revoked)
	}

	// With --reopen-pr, the branch is pushed and a new pull request opens.
	out.Reset()
	errb.Reset()
	if code := run([]string{"push", "-C", lane, "--reopen-pr"}, &out, &errb); code != 0 {
		t.Fatalf("with --reopen-pr: code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	if !remoteHasBranch(remote, "feat/x") || !strings.Contains(out.String(), "opened #5") {
		t.Fatalf("reopen push did not open PR: out %q", &out)
	}

	// With the new pull request open, a subsequent push succeeds without --reopen-pr.
	out.Reset()
	errb.Reset()
	if code := run([]string{"push", "-C", lane}, &out, &errb); code != 0 || !strings.Contains(out.String(), "updated #5") {
		t.Fatalf("follow-up push: code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
}

// A branch that adds no commits to the default branch — either at the same commit or behind
// it — is refused when opening a pull request, with nothing pushed.
func TestPushRefusesEmptyBranch(t *testing.T) {
	t.Run("same commit as base", func(t *testing.T) {
		lane, remote, api := setup(t)
		gitIn(t, lane, "reset", "-q", "--hard", "main")
		var out, errb bytes.Buffer
		if code := run([]string{"push", "-C", lane}, &out, &errb); code != 1 {
			t.Fatalf("code %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
		}
		if !strings.Contains(errb.String(), "empty") {
			t.Errorf("err %q: want mention of empty pull request", &errb)
		}
		if remoteHasBranch(remote, "feat/x") {
			t.Error("the empty branch was pushed to remote")
		}
		if api.created != nil {
			t.Errorf("a pull request was opened: %v", api.created)
		}
		if api.revoked != len(api.perms) {
			t.Errorf("minted %d tokens, revoked %d", len(api.perms), api.revoked)
		}
	})

	t.Run("behind remote base not yet fetched", func(t *testing.T) {
		lane, remote, api := setup(t)
		gitIn(t, lane, "reset", "-q", "--hard", "main")
		// Advance main on remote without fetching it into lane.
		other := filepath.Join(t.TempDir(), "other")
		gitIn(t, filepath.Dir(other), "clone", "-q", "-b", "main", remote, other)
		gitIn(t, other, "commit", "-q", "--allow-empty", "-m", "chore: advance main")
		gitIn(t, other, "push", "-q", "origin", "main")

		var out, errb bytes.Buffer
		if code := run([]string{"push", "-C", lane}, &out, &errb); code != 1 {
			t.Fatalf("code %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
		}
		if !strings.Contains(errb.String(), "empty") {
			t.Errorf("err %q: want mention of empty pull request", &errb)
		}
		if remoteHasBranch(remote, "feat/x") {
			t.Error("the behind branch was pushed to remote")
		}
		if api.created != nil {
			t.Errorf("a pull request was opened: %v", api.created)
		}
		if got := gitIn(t, lane, "for-each-ref", "refs/remotes/origin/main"); got != "" {
			t.Errorf("refusal modified local origin/main: %q", got)
		}
	})

	t.Run("behind base already fetched locally", func(t *testing.T) {
		lane, remote, api := setup(t)
		gitIn(t, lane, "reset", "-q", "--hard", "main")
		// Advance main on remote and bring the commit into lane locally.
		gitIn(t, lane, "switch", "-q", "main")
		gitIn(t, lane, "commit", "-q", "--allow-empty", "-m", "chore: advance main locally")
		gitIn(t, lane, "push", "-q", remote, "main")
		gitIn(t, lane, "switch", "-q", "feat/x")

		var out, errb bytes.Buffer
		if code := run([]string{"push", "-C", lane}, &out, &errb); code != 1 {
			t.Fatalf("code %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
		}
		if !strings.Contains(errb.String(), "empty") {
			t.Errorf("err %q: want mention of empty pull request", &errb)
		}
		if remoteHasBranch(remote, "feat/x") {
			t.Error("the behind branch was pushed to remote")
		}
		if api.created != nil {
			t.Errorf("a pull request was opened: %v", api.created)
		}
	})

	t.Run("no-pr allows an empty branch", func(t *testing.T) {
		lane, remote, _ := setup(t)
		gitIn(t, lane, "reset", "-q", "--hard", "main")
		var out, errb bytes.Buffer
		if code := run([]string{"push", "-C", lane, "--no-pr"}, &out, &errb); code != 0 {
			t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
		}
		if !remoteHasBranch(remote, "feat/x") {
			t.Error("--no-pr did not push branch")
		}
	})

	t.Run("diverged from remote base not yet fetched still pushes", func(t *testing.T) {
		lane, remote, _ := setup(t)
		// Advance main on remote without fetching it into lane; feat/x still has its own commit.
		other := filepath.Join(t.TempDir(), "other")
		gitIn(t, filepath.Dir(other), "clone", "-q", "-b", "main", remote, other)
		gitIn(t, other, "commit", "-q", "--allow-empty", "-m", "chore: advance main")
		gitIn(t, other, "push", "-q", "origin", "main")

		var out, errb bytes.Buffer
		if code := run([]string{"push", "-C", lane}, &out, &errb); code != 0 || !strings.Contains(out.String(), "opened #5") {
			t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
		}
		if !remoteHasBranch(remote, "feat/x") {
			t.Error("branch was not pushed")
		}
	})
}

// If the pre-push pull request lookup fails, nothing is pushed.
func TestPushStopsWhenPrePushPRLookupFails(t *testing.T) {
	lane, remote, api := setup(t)
	api.failAllPRs = true
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", lane}, &out, &errb); code != 1 {
		t.Fatalf("code %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
	}
	if remoteHasBranch(remote, "feat/x") {
		t.Error("branch was pushed despite PR lookup error")
	}
	if api.revoked != len(api.perms) {
		t.Errorf("minted %d tokens, revoked %d", len(api.perms), api.revoked)
	}
}
