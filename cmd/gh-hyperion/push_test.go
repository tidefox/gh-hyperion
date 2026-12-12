package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
)

const fakeToken = "ghs_fake_installation_token"

// fakeAPI is GitHub's REST API for one repository, acme/widgets, recording each token minted.
type fakeAPI struct {
	t       *testing.T
	mu      sync.Mutex
	perms   []map[string]any
	revoked int
	openPR  bool
	created map[string]any
	failPRs bool   // answer the pull request lookup with a server error
	inst    string // the installation response; a default when empty, "404" for none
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
	case "GET /repos/acme/widgets/pulls":
		if !tokenOnly() {
			return
		}
		if f.failPRs {
			w.WriteHeader(500)
			return
		}
		if got := r.URL.Query().Get("head"); got != "acme:feat/x" {
			f.t.Errorf("pulls?head=%s", got)
		}
		if f.openPR {
			fmt.Fprint(w, `[{"number": 5, "html_url": "https://github.com/acme/widgets/pull/5"}]`)
			return
		}
		fmt.Fprint(w, `[]`)
	case "POST /repos/acme/widgets/pulls":
		if !tokenOnly() {
			return
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &f.created)
		f.openPR = true
		w.WriteHeader(201)
		fmt.Fprint(w, `{"number": 5, "html_url": "https://github.com/acme/widgets/pull/5"}`)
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
	t.Setenv("HYPERION_APP_ID", "6169875")
	t.Setenv("HYPERION_APP_KEY", keyPath)
	oldURL, oldAPI := pushURL, apiBase
	pushURL, apiBase = func(push.Remote) string { return remote }, srv.URL
	t.Cleanup(func() { pushURL, apiBase = oldURL, oldAPI })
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
		{"contents": "write", "metadata": "read"},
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
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x", Worktree: laneDir}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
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
	if err != nil || len(es) != 1 || es[0].Kind != "push" || es[0].Fields["sha"] != head || es[0].Fields["pr"] != float64(5) ||
		es[0].Fields["branch"] != "feat/x" || !strings.Contains(es[0].Fields["url"].(string), "/pull/5") {
		t.Fatalf("journal %+v, %v", es, err)
	}

	// The default branch is refused after the token was minted: a failure, journaled.
	exec.Command("git", "-C", laneDir, "switch", "-q", "main").Run()
	out.Reset()
	if code := run([]string{"push", "-C", laneDir, "--no-pr"}, &out, &errb); code != 1 {
		t.Fatalf("code %d", code)
	}
	es, _ = jr.Read("acme-widgets", "PVTI_x")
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
