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

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/ghapp"
)

type fakeMergeCommit struct {
	OID         string
	Message     string
	AuthorName  string
	AuthorEmail string
}

// fakeMerge is GitHub's GraphQL API for one pull request of acme/widgets, beside the REST
// fake of setup: it answers the merge-state and commits queries with pr and commits, and
// records each auto-merge request.
type fakeMerge struct {
	mu            sync.Mutex
	pr            string // the pullRequest object; "null" for none
	commits       []fakeMergeCommit
	commitsErr    string
	commitQueries int
	armed         []map[string]any
	armedQueries  []string
	reject        string // GitHub's refusal of the mutation, when set
	queries       int    // GraphQL requests of any kind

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
		f.armedQueries = append(f.armedQueries, body.Query)
		fmt.Fprint(w, `{"data": {"enablePullRequestAutoMerge": {"pullRequest": {"autoMergeRequest": {"enabledAt": "2026-12-13T00:00:00Z"}}}}}`)
	case strings.Contains(body.Query, "commits("):
		f.commitQueries++
		if f.commitsErr != "" {
			fmt.Fprintf(w, `{"data": null, "errors": [{"message": %q}]}`, f.commitsErr)
			return
		}
		if body.Variables["owner"] != "acme" || body.Variables["name"] != "widgets" || body.Variables["number"] != float64(5) && body.Variables["number"] != float64(9) {
			fmt.Fprint(w, `{"data": {"repository": {"pullRequest": null}}}`)
			return
		}
		nodes := make([]map[string]any, len(f.commits))
		for i, c := range f.commits {
			nodes[i] = map[string]any{
				"commit": map[string]any{
					"oid":     c.OID,
					"message": c.Message,
					"author":  map[string]any{"name": c.AuthorName, "email": c.AuthorEmail},
				},
			}
		}
		json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"pullRequest": map[string]any{
						"commits": map[string]any{
							"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
							"nodes":    nodes,
						},
					},
				},
			},
		})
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
	if len(gql.armed) != 0 || gql.commitQueries != 0 || api.revoked != 1 {
		t.Errorf("armed %v, commitQueries %d, revoked %d", gql.armed, gql.commitQueries, api.revoked)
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

// For squash, enablePullRequestAutoMerge carries the distinct attribution trailers and
// supervising human co-author as commitBody (never an AI tool co-author, and leaving the
// headline at GitHub's default). For rebase and merge, each commit survives as it is, so no
// commitBody is passed and commits are not even fetched.
func TestAutomergeSquashCarriesTrailersAndRebasePassesNone(t *testing.T) {
	commits := []fakeMergeCommit{
		{
			OID:         "1111111",
			AuthorName:  "acme-hyperion[bot]",
			AuthorEmail: "acme-bot@users.noreply.github.com",
			Message: "feat: first part\n\nBody text.\n\n" +
				"Assisted-by: claude-code:claude-opus-5-5\n" +
				"Co-authored-by: Dana <dana@example.com>\n",
		},
		{
			OID:         "2222222",
			AuthorName:  "acme-hyperion[bot]",
			AuthorEmail: "acme-bot@users.noreply.github.com",
			Message: "feat: second part\n\n" +
				"assisted-by: claude-code:claude-opus-5-5\n" +
				"Assisted-by: agy:gemini-4-neon-high\n" +
				"Co-authored-by: Claude Opus 5.5 <noreply@anthropic.com>\n" +
				"co-authored-by: Dana <Dana@Example.com>\n" +
				"Signed-off-by: Dana <dana@example.com>\n" +
				"Reviewed-by: Lee <lee@example.com>\n",
		},
	}
	attrTable := "\n[attribution]\nbots = [\"acme-bot@users.noreply.github.com\"]\nhuman_coauthor = \"Dana <dana@example.com>\"\n"

	t.Run("squash carries distinct trailers without AI co-author", func(t *testing.T) {
		dir, _, gql := automergeProject(t, `auto = "squash"`)
		gql.adapter += attrTable
		gql.commits = commits

		var out, errb bytes.Buffer
		if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 0 {
			t.Fatalf("code %d, err %s", code, &errb)
		}
		wantBody := "Assisted-by: claude-code:claude-opus-5-5\n" +
			"Assisted-by: agy:gemini-4-neon-high\n" +
			"Co-authored-by: Dana <dana@example.com>"
		want := []map[string]any{{"id": "PR_kwDOacme5", "method": "SQUASH", "body": wantBody}}
		if !reflect.DeepEqual(gql.armed, want) {
			t.Fatalf("armed %#v, want %#v", gql.armed, want)
		}
		if len(gql.armedQueries) != 1 || !strings.Contains(gql.armedQueries[0], "commitBody:") {
			t.Errorf("mutation did not pass commitBody: %q", gql.armedQueries)
		}
		if strings.Contains(gql.armedQueries[0], "commitHeadline") {
			t.Errorf("mutation must leave commitHeadline at GitHub's default: %q", gql.armedQueries[0])
		}
		if gql.commitQueries != 1 {
			t.Errorf("commitQueries = %d, want 1", gql.commitQueries)
		}
	})

	for _, c := range []struct{ method, enum string }{{"rebase", "REBASE"}, {"merge", "MERGE"}} {
		t.Run(c.method+" passes no commitBody", func(t *testing.T) {
			dir, _, gql := automergeProject(t, `auto = "`+c.method+`"`)
			gql.adapter += attrTable
			gql.commits = commits

			var out, errb bytes.Buffer
			if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 0 {
				t.Fatalf("code %d, err %s", code, &errb)
			}
			want := []map[string]any{{"id": "PR_kwDOacme5", "method": c.enum}}
			if !reflect.DeepEqual(gql.armed, want) {
				t.Fatalf("armed %#v, want %#v", gql.armed, want)
			}
			if len(gql.armedQueries) != 1 || strings.Contains(gql.armedQueries[0], "commitBody") || strings.Contains(gql.armedQueries[0], "commitHeadline") {
				t.Errorf("mutation passed commit fields for %s: %q", c.method, gql.armedQueries)
			}
			if gql.commitQueries != 0 {
				t.Errorf("commitQueries = %d, want 0 for %s", gql.commitQueries, c.method)
			}
		})
	}

	t.Run("squash without human_coauthor drops every Co-authored-by", func(t *testing.T) {
		dir, _, gql := automergeProject(t, `auto = "squash"`)
		gql.commits = commits

		var out, errb bytes.Buffer
		if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 0 {
			t.Fatalf("code %d, err %s", code, &errb)
		}
		wantBody := "Assisted-by: claude-code:claude-opus-5-5\nAssisted-by: agy:gemini-4-neon-high"
		want := []map[string]any{{"id": "PR_kwDOacme5", "method": "SQUASH", "body": wantBody}}
		if !reflect.DeepEqual(gql.armed, want) {
			t.Fatalf("armed %#v, want %#v", gql.armed, want)
		}
	})

	t.Run("squash with custom trailer key", func(t *testing.T) {
		dir, _, gql := automergeProject(t, `auto = "squash"`)
		gql.adapter += "\n[attribution]\ntrailer = \"Generated-by\"\n"
		gql.commits = []fakeMergeCommit{
			{OID: "111", Message: "feat: x\n\nGenerated-by: agy:gemini-4-neon-high\nAssisted-by: claude-code:opus\n"},
		}
		var out, errb bytes.Buffer
		if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 0 {
			t.Fatalf("code %d, err %s", code, &errb)
		}
		want := []map[string]any{{"id": "PR_kwDOacme5", "method": "SQUASH", "body": "Generated-by: agy:gemini-4-neon-high"}}
		if !reflect.DeepEqual(gql.armed, want) {
			t.Fatalf("armed %#v, want %#v", gql.armed, want)
		}
	})

	t.Run("squash with no qualifying trailers passes no commitBody", func(t *testing.T) {
		dir, _, gql := automergeProject(t, `auto = "squash"`)
		gql.commits = []fakeMergeCommit{
			{OID: "111", Message: "feat: plain commit\n\nAssisted-by: in body not trailer\n\nMore text.\n"},
		}
		var out, errb bytes.Buffer
		if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 0 {
			t.Fatalf("code %d, err %s", code, &errb)
		}
		want := []map[string]any{{"id": "PR_kwDOacme5", "method": "SQUASH"}}
		if !reflect.DeepEqual(gql.armed, want) {
			t.Fatalf("armed %#v, want %#v", gql.armed, want)
		}
		if strings.Contains(gql.armedQueries[0], "commitBody") {
			t.Errorf("empty trailer set should omit commitBody: %q", gql.armedQueries[0])
		}
	})

	t.Run("commits query error stops before arming and revokes token", func(t *testing.T) {
		dir, api, gql := automergeProject(t, `auto = "squash"`)
		gql.commitsErr = "commits unavailable"
		var out, errb bytes.Buffer
		if code := run([]string{"automerge", "-C", dir, "5"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "commits unavailable") {
			t.Fatalf("code %d, err %q", code, &errb)
		}
		if len(gql.armed) != 0 || api.revoked != 1 {
			t.Errorf("armed %v, revoked %d", gql.armed, api.revoked)
		}
	})
}

func TestSquashBodyEdgeCases(t *testing.T) {
	attr := adapter.Attribution{Trailer: "Assisted-by", HumanCoauthor: "Dana <dana@example.com>"}
	commits := []ghapp.PRCommit{
		{Message: "feat: a\n\nAssisted-by: \nAssisted-by: claude-code:opus\nCo-authored-by: Dana\nCo-authored-by: dana@example.com\nCo-authored-by: Dana <>\nCo-authored-by: Dana <a b@example.com>\nCo-authored-by: Dana <dana@example.com>\n"},
		{Message: "feat: b\r\n\r\nAssisted-by: Claude-Code:Opus\r\nCo-authored-by: AI <ai@example.com>\r\n"},
	}
	got := squashBody(commits, attr)
	want := "Assisted-by: claude-code:opus\nCo-authored-by: Dana <dana@example.com>"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// Zero Attribution defaults to Assisted-by and allows no Co-authored-by.
	if got := squashBody(commits, adapter.Attribution{}); got != "Assisted-by: claude-code:opus" {
		t.Fatalf("zero attr: got %q", got)
	}
}
