package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// fakeMerge is GitHub's GraphQL API for one pull request of acme/widgets, beside the REST
// fake of setup: it answers the merge-state query with pr and records each auto-merge
// request.
type fakeMerge struct {
	mu     sync.Mutex
	pr     string // the pullRequest object; "null" for none
	armed  []map[string]any
	reject string // GitHub's refusal of the mutation, when set
}

// mergePR is a pull request object as the query answers it.
func mergePR(state, author, typename, head string, autoMerge bool) string {
	a, h, m := "null", "null", "null"
	if author != "" {
		a = fmt.Sprintf(`{"login": %q, "__typename": %q}`, author, typename)
	}
	if head != "" {
		h = fmt.Sprintf(`{"nameWithOwner": %q}`, head)
	}
	if autoMerge {
		m = `{"enabledAt": "2026-12-13T00:00:00Z"}`
	}
	return fmt.Sprintf(`{"id": "PR_kwDOacme5", "state": %q, "author": %s, "headRepository": %s, "autoMergeRequest": %s}`, state, a, h, m)
}

const botPR = "acme-hyperion"

func (f *fakeMerge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+fakeToken {
		w.WriteHeader(401)
		return
	}
	var body struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	switch {
	case strings.Contains(body.Query, "enablePullRequestAutoMerge"):
		if f.reject != "" {
			fmt.Fprintf(w, `{"data": null, "errors": [{"message": %q}]}`, f.reject)
			return
		}
		f.armed = append(f.armed, body.Variables)
		fmt.Fprint(w, `{"data": {"enablePullRequestAutoMerge": {"pullRequest": {"autoMergeRequest": {"enabledAt": "2026-12-13T00:00:00Z"}}}}}`)
	case strings.Contains(body.Query, "pullRequest(number"):
		if body.Variables["owner"] != "acme" || body.Variables["name"] != "widgets" || body.Variables["number"] != float64(5) && body.Variables["number"] != float64(9) {
			fmt.Fprint(w, `{"data": {"repository": {"pullRequest": null}}}`)
			return
		}
		fmt.Fprintf(w, `{"data": {"repository": {"pullRequest": %s}}}`, f.pr)
	default:
		w.WriteHeader(500)
	}
}

// automergeProject is setup's lane repository with an adapter (merge is its [merge] table
// body, empty for none) and a GraphQL fake on the REST fake's server.
func automergeProject(t *testing.T, merge string) (dir string, api *fakeAPI, gql *fakeMerge) {
	t.Helper()
	dir, _, api = setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	adapterText := "[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\n\n[commands]\nverify = \"true\"\n"
	if merge != "" {
		adapterText += "\n[merge]\n" + merge + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, ".hyperion.toml"), []byte(adapterText), 0o644); err != nil {
		t.Fatal(err)
	}
	gql = &fakeMerge{pr: mergePR("OPEN", botPR, "Bot", "acme/widgets", false)}
	mux := http.NewServeMux()
	mux.Handle("/graphql", gql)
	mux.Handle("/", api)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	old := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = old })
	return dir, api, gql
}

var automergePerms = []map[string]any{{"contents": "write", "pull_requests": "write", "metadata": "read"}}

func TestAutomergeArmsAPullRequest(t *testing.T) {
	for method, enum := range map[string]string{"squash": "SQUASH", "merge": "MERGE", "rebase": "REBASE"} {
		t.Run(method, func(t *testing.T) {
			dir, api, gql := automergeProject(t, `auto = "`+method+`"`)
			var out, errb bytes.Buffer
			if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 0 {
				t.Fatalf("code %d, err %s", code, &errb)
			}
			want := []map[string]any{{"id": "PR_kwDOacme5", "method": enum}}
			if !reflect.DeepEqual(gql.armed, want) {
				t.Fatalf("armed %v, want %v", gql.armed, want)
			}
			if !strings.Contains(out.String(), "acme/widgets#5: auto-merge is on ("+method+")") {
				t.Errorf("out %q", &out)
			}
			if !reflect.DeepEqual(api.perms, automergePerms) || api.revoked != 1 {
				t.Errorf("tokens %v revoked %d, want %v and 1", api.perms, api.revoked, automergePerms)
			}
			if strings.Contains(out.String()+errb.String(), fakeToken) {
				t.Fatal("the token reached the output")
			}
		})
	}
}

// The App is the author as a Bot GraphQL names by its slug, or by the slug and "[bot]".
func TestAutomergeKnowsTheApp(t *testing.T) {
	for _, c := range []struct{ login, typename string }{{"acme-hyperion", "Bot"}, {"acme-hyperion[bot]", "Bot"}, {"Acme-Hyperion[bot]", "Bot"}} {
		dir, _, gql := automergeProject(t, `auto = "squash"`)
		gql.pr = mergePR("OPEN", c.login, c.typename, "Acme/Widgets", false)
		var out, errb bytes.Buffer
		if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 0 || len(gql.armed) != 1 {
			t.Errorf("%+v: code %d, armed %v, err %s", c, code, gql.armed, &errb)
		}
	}
}

func TestAutomergeRefusals(t *testing.T) {
	for _, c := range []struct {
		name, pr, msg string
	}{
		{"closed", mergePR("CLOSED", botPR, "Bot", "acme/widgets", false), "it is closed, not open"},
		{"merged", mergePR("MERGED", botPR, "Bot", "acme/widgets", false), "it is merged, not open"},
		{"fork", mergePR("OPEN", botPR, "Bot", "dana/widgets", false), "its head is in dana/widgets"},
		{"deleted fork", mergePR("OPEN", botPR, "Bot", "", false), "head repository is gone"},
		{"a person", mergePR("OPEN", "dana", "User", "acme/widgets", false), `its author is "dana"`},
		{"a person named like the App", mergePR("OPEN", botPR, "User", "acme/widgets", false), "not the App"},
		{"another App", mergePR("OPEN", "other-app", "Bot", "acme/widgets", false), `its author is "other-app"`},
		{"no author", mergePR("OPEN", "", "", "acme/widgets", false), "not the App"},
		{"a person's, with auto-merge on", mergePR("OPEN", "dana", "User", "acme/widgets", true), "not the App"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, api, gql := automergeProject(t, `auto = "squash"`)
			gql.pr = c.pr
			var out, errb bytes.Buffer
			if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), c.msg) {
				t.Fatalf("code %d, err %q, want %q", code, &errb, c.msg)
			}
			if len(gql.armed) != 0 {
				t.Errorf("armed %v", gql.armed)
			}
			if api.revoked != len(api.perms) {
				t.Errorf("minted %d tokens, revoked %d", len(api.perms), api.revoked)
			}
		})
	}
}

func TestAutomergeAlreadyOn(t *testing.T) {
	dir, api, gql := automergeProject(t, `auto = "squash"`)
	gql.pr = mergePR("OPEN", botPR, "Bot", "acme/widgets", true)
	var out, errb bytes.Buffer
	if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "already on") {
		t.Fatalf("code %d, out %q, err %q", code, &out, &errb)
	}
	if len(gql.armed) != 0 || api.revoked != 1 {
		t.Errorf("armed %v, revoked %d", gql.armed, api.revoked)
	}
}

// Without the key the command refuses and names it, before any token exists.
func TestAutomergeIsOffWithoutTheKey(t *testing.T) {
	for _, merge := range []string{"", `auto = ""`} {
		dir, api, gql := automergeProject(t, merge)
		var out, errb bytes.Buffer
		if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "merge.auto is not set") {
			t.Fatalf("%q: code %d, err %q", merge, code, &errb)
		}
		if len(api.perms) != 0 || len(gql.armed) != 0 {
			t.Errorf("%q: tokens %v, armed %v", merge, api.perms, gql.armed)
		}
	}

	// No adapter at all, and an adapter that cannot be read.
	dir, api, _ := automergeProject(t, "")
	os.Remove(filepath.Join(dir, ".hyperion.toml"))
	var out, errb bytes.Buffer
	if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "no adapter") {
		t.Fatalf("no adapter: code %d, err %q", code, &errb)
	}
	os.WriteFile(filepath.Join(dir, ".hyperion.toml"), []byte("not toml ["), 0o644)
	errb.Reset()
	if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "cannot be read") {
		t.Fatalf("bad adapter: code %d, err %q", code, &errb)
	}
	if len(api.perms) != 0 {
		t.Errorf("tokens %v", api.perms)
	}
}

// In a lane the key is the project's, read from the main checkout; the worktree's own copy
// cannot switch auto-merge on.
func TestAutomergeReadsTheProjectsAdapterNotTheWorktrees(t *testing.T) {
	laneDir, root, api := scanLane(t, "")
	os.WriteFile(filepath.Join(laneDir, ".hyperion.toml"), []byte(scanAdapterFile("")+"\n[merge]\nauto = \"squash\"\n"), 0o644)
	gql := &fakeMerge{pr: mergePR("OPEN", botPR, "Bot", "acme/widgets", false)}
	mux := http.NewServeMux()
	mux.Handle("/graphql", gql)
	mux.Handle("/", api)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	old := apiBase
	apiBase = srv.URL
	defer func() { apiBase = old }()

	var out, errb bytes.Buffer
	if code := run([]string{"automerge", "-C", laneDir, "5"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "merge.auto is not set") {
		t.Fatalf("code %d, err %q: the worktree's adapter turned auto-merge on", code, &errb)
	}
	os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(scanAdapterFile("")+"\n[merge]\nauto = \"merge\"\n"), 0o644)
	errb.Reset()
	if code := run([]string{"automerge", "5", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d, err %q", code, &errb)
	}
	if len(gql.armed) != 1 || gql.armed[0]["method"] != "MERGE" {
		t.Fatalf("armed %v", gql.armed)
	}
}

func TestAutomergeErrorsAndUsage(t *testing.T) {
	dir, _, gql := automergeProject(t, `auto = "squash"`)
	var out, errb bytes.Buffer
	if code := run([]string{"automerge", "-C", dir, "6"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "#6 not found in acme/widgets") {
		t.Fatalf("a missing pull request: code %d, err %q", code, &errb)
	}
	// GitHub's refusal to arm is shown as it is said.
	gql.reject = "Auto merge is not allowed for this repository"
	errb.Reset()
	if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), gql.reject) {
		t.Fatalf("code %d, err %q", code, &errb)
	}
	for _, args := range [][]string{{"automerge"}, {"automerge", "x"}, {"automerge", "0"}, {"automerge", "-3"}, {"automerge", "5", "6"}, {"automerge", "-q", "5"}} {
		out.Reset()
		errb.Reset()
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("%q: code %d, want 2", args, code)
		}
	}
}
