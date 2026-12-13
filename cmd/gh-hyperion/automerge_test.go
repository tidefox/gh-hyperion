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
	mu      sync.Mutex
	pr      string // the pullRequest object; "null" for none
	armed   []map[string]any
	reject  string // GitHub's refusal of the mutation, when set
	queries int    // GraphQL requests of any kind

	adapter string   // the adapter on the default branch; noAdapter for none
	refs    []string // the ref and Accept of each read of it
}

// noAdapter makes the default branch hold no adapter file.
const noAdapter = "\x00none"

// defaultAdapter is an adapter text whose [merge] table is merge, none when merge is empty.
func defaultAdapter(merge string) string {
	if merge == "" {
		return scanAdapterFile("")
	}
	return scanAdapterFile("") + "\n[merge]\n" + merge + "\n"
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
	if r.URL.Path == "/repos/acme/widgets/contents/.hyperion.toml" {
		f.refs = append(f.refs, r.URL.Query().Get("ref")+" "+r.Header.Get("Accept"))
		if f.adapter == noAdapter {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"message": "Not Found"}`)
			return
		}
		fmt.Fprint(w, f.adapter)
		return
	}
	f.queries++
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

// automergeProject is setup's repository with a GraphQL fake and the default branch's
// adapter (merge is the body of its [merge] table, noAdapter for no file) on the REST fake's
// server. The repository's own adapter, the one -C names, says auto = "rebase": a decoy
// that must never be what arms anything.
func automergeProject(t *testing.T, merge string) (dir string, api *fakeAPI, gql *fakeMerge) {
	t.Helper()
	dir, _, api = setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(dir, ".hyperion.toml"), []byte(defaultAdapter(`auto = "rebase"`)), 0o644); err != nil {
		t.Fatal(err)
	}
	gql = &fakeMerge{pr: mergePR("OPEN", botPR, "Bot", "acme/widgets", false), adapter: defaultAdapter(merge)}
	if merge == noAdapter {
		gql.adapter = noAdapter
	}
	serveMerge(t, api, gql)
	return dir, api, gql
}

// serveMerge puts the GraphQL fake and the adapter reads beside the REST fake.
func serveMerge(t *testing.T, api *fakeAPI, gql *fakeMerge) {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle("/graphql", gql)
	mux.Handle("/repos/acme/widgets/contents/", gql)
	mux.Handle("/", api)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	old := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = old })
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

// Whether a project allows auto-merge is what its default branch says. Without the key, with
// no adapter there, or with one that is not valid, the command refuses and says which,
// before GitHub is asked about the pull request, though the repository's own adapter (the
// one -C names) says auto = "rebase".
func TestAutomergeIsOffWithoutTheKeyOnTheDefaultBranch(t *testing.T) {
	for _, c := range []struct{ name, merge, adapter, msg string }{
		{"no merge table", "", "", "merge.auto is not set"},
		{"empty key", `auto = ""`, "", "merge.auto is not set"},
		{"no adapter", noAdapter, "", "has no .hyperion.toml"},
		{"not valid", "", "not toml [", "is not valid"},
		{"unknown method", `auto = "ff"`, "", "merge.auto"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, api, gql := automergeProject(t, c.merge)
			if c.adapter != "" {
				gql.adapter = c.adapter
			}
			var out, errb bytes.Buffer
			if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), c.msg) ||
				!strings.Contains(errb.String(), "default branch (main) of acme/widgets") {
				t.Fatalf("code %d, err %q, want %q", code, &errb, c.msg)
			}
			if gql.queries != 0 || len(gql.armed) != 0 {
				t.Errorf("GitHub was asked about the pull request (%d queries) or armed %v", gql.queries, gql.armed)
			}
			if len(api.perms) != 1 || api.revoked != 1 {
				t.Errorf("tokens %v revoked %d", api.perms, api.revoked)
			}
		})
	}
}

// The method is the default branch's, read at that branch as raw text; the repository at -C
// says what it likes.
func TestAutomergeReadsTheDefaultBranchNotTheLocalAdapter(t *testing.T) {
	dir, _, gql := automergeProject(t, `auto = "squash"`)
	var out, errb bytes.Buffer
	if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 0 {
		t.Fatalf("code %d, err %q", code, &errb)
	}
	if len(gql.armed) != 1 || gql.armed[0]["method"] != "SQUASH" {
		t.Fatalf("armed %v: the local adapter's rebase was used", gql.armed)
	}
	if want := []string{"main application/vnd.github.raw+json"}; !reflect.DeepEqual(gql.refs, want) {
		t.Errorf("reads %q, want %q", gql.refs, want)
	}
}

// In a lane too: neither the worktree's adapter nor the project root's decides.
func TestAutomergeInALaneReadsTheDefaultBranch(t *testing.T) {
	laneDir, root, api := scanLane(t, "")
	os.WriteFile(filepath.Join(laneDir, ".hyperion.toml"), []byte(defaultAdapter(`auto = "squash"`)), 0o644)
	os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(defaultAdapter(`auto = "merge"`)), 0o644)
	gql := &fakeMerge{pr: mergePR("OPEN", botPR, "Bot", "acme/widgets", false), adapter: defaultAdapter("")}
	serveMerge(t, api, gql)

	var out, errb bytes.Buffer
	if code := run([]string{"automerge", "-C", laneDir, "5"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "merge.auto is not set") || gql.queries != 0 {
		t.Fatalf("code %d, err %q: a local adapter turned auto-merge on", code, &errb)
	}
	gql.adapter = defaultAdapter(`auto = "rebase"`)
	errb.Reset()
	if code := run([]string{"automerge", "5", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d, err %q", code, &errb)
	}
	if len(gql.armed) != 1 || gql.armed[0]["method"] != "REBASE" {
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
