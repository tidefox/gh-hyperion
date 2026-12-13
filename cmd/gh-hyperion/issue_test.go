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

// issueReq is one request the fake issue API saw.
type issueReq struct {
	Method, Path string
	Body         map[string]any
}

func (r issueReq) String() string { return r.Method + " " + r.Path }

// fakeIssueAPI is GitHub's REST API for the issues of acme/widgets, beside setup's fake.
type fakeIssueAPI struct {
	mu        sync.Mutex
	reqs      []issueReq
	failPatch bool
}

func (f *fakeIssueAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+fakeToken {
		w.WriteHeader(401)
		return
	}
	var body map[string]any
	json.NewDecoder(r.Body).Decode(&body)
	f.reqs = append(f.reqs, issueReq{r.Method, r.URL.Path, body})
	switch {
	case r.Method == "POST" && r.URL.Path == "/repos/acme/widgets/issues":
		w.WriteHeader(201)
		fmt.Fprint(w, `{"number": 12, "html_url": "https://github.com/acme/widgets/issues/12"}`)
	case r.Method == "GET" && r.URL.Path == "/repos/acme/widgets/milestones":
		fmt.Fprint(w, `[{"number": 1, "title": "v1"}, {"number": 2, "title": "v2"}, {"number": 3, "title": "dup"}, {"number": 4, "title": "dup"}]`)
	case r.Method == "PATCH" && f.failPatch:
		w.WriteHeader(500)
		fmt.Fprint(w, `{"message": "server error"}`)
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/comments"):
		w.WriteHeader(201)
		fmt.Fprint(w, `{}`)
	case strings.HasPrefix(r.URL.Path, "/repos/acme/widgets/issues/"):
		fmt.Fprint(w, `{}`)
	default:
		w.WriteHeader(404)
	}
}

func (f *fakeIssueAPI) paths() []string {
	var out []string
	for _, r := range f.reqs {
		out = append(out, r.String())
	}
	return out
}

// issueProject is setup's repository with an adapter (scan is its commands.scan, empty for
// none) and the issue fake on the REST fake's server. The scan logs each text it is given.
func issueProject(t *testing.T, scan string) (dir string, api *fakeAPI, issues *fakeIssueAPI) {
	t.Helper()
	dir, _, api = setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(dir, ".hyperion.toml"), []byte(scanAdapterFile(scan)), 0o644); err != nil {
		t.Fatal(err)
	}
	issues = &fakeIssueAPI{}
	mux := http.NewServeMux()
	mux.Handle("/repos/acme/widgets/issues", issues)
	mux.Handle("/repos/acme/widgets/issues/", issues)
	mux.Handle("/repos/acme/widgets/milestones", issues)
	mux.Handle("/", api)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	old := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = old })
	return dir, api, issues
}

// logScan appends each text it is given, and its kind, to scan.log in the project.
const logScan = `{ printf '[%s] ' "$HYPERION_SCAN_KIND"; cat; printf '\n'; } >> scan.log`

func writeText(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "text.md")
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func issueHyp(args []string, stdin string) (code int, out, errb string) {
	var o, e bytes.Buffer
	code = runWith(append([]string{"issue"}, args...), strings.NewReader(stdin), &o, &e)
	return code, o.String(), e.String()
}

var issuePermsWant = []map[string]any{{"issues": "write", "metadata": "read"}}

func TestIssueCreate(t *testing.T) {
	dir, api, issues := issueProject(t, logScan)
	code, out, errb := issueHyp([]string{"create", "-C", dir, "--title", "Widgets crash", "--body-file", writeText(t, "Steps to repeat."),
		"--label", "bug", "--label", "needs triage", "--milestone", "v2"}, "")
	if code != 0 {
		t.Fatalf("code %d, err %s", code, errb)
	}
	if out != "issue: created #12 https://github.com/acme/widgets/issues/12\n" {
		t.Errorf("out %q", out)
	}
	want := []string{"GET /repos/acme/widgets/milestones", "POST /repos/acme/widgets/issues"}
	if !reflect.DeepEqual(issues.paths(), want) {
		t.Fatalf("requests %q, want %q", issues.paths(), want)
	}
	wantBody := map[string]any{"title": "Widgets crash", "body": "Steps to repeat.", "labels": []any{"bug", "needs triage"}, "milestone": float64(2)}
	if !reflect.DeepEqual(issues.reqs[1].Body, wantBody) {
		t.Errorf("body %v, want %v", issues.reqs[1].Body, wantBody)
	}
	if !reflect.DeepEqual(api.perms, issuePermsWant) || api.revoked != 1 {
		t.Errorf("tokens %v revoked %d, want %v and 1", api.perms, api.revoked, issuePermsWant)
	}
	if got := readFile(t, filepath.Join(dir, "scan.log")); got != "[issue_title] Widgets crash\n[issue_body] Steps to repeat.\n" {
		t.Errorf("the scan saw %q", got)
	}
	if strings.Contains(out+errb, fakeToken) {
		t.Fatal("the token reached the output")
	}

	// A number is used as it is, with no list; no body is no body key.
	issues.reqs = nil
	if code, _, errb = issueHyp([]string{"create", "-C", dir, "--title", "Plain", "--milestone", "3"}, ""); code != 0 {
		t.Fatalf("code %d, err %s", code, errb)
	}
	if !reflect.DeepEqual(issues.paths(), []string{"POST /repos/acme/widgets/issues"}) || !reflect.DeepEqual(issues.reqs[0].Body, map[string]any{"title": "Plain", "milestone": float64(3)}) {
		t.Errorf("requests %v, body %v", issues.paths(), issues.reqs[0].Body)
	}
}

// An unknown title is an error, not a new milestone, and nothing is created; two with one
// title are ambiguous.
func TestIssueMilestoneByTitle(t *testing.T) {
	dir, api, issues := issueProject(t, "")
	code, _, errb := issueHyp([]string{"create", "-C", dir, "--title", "x", "--milestone", "v9"}, "")
	if code != 1 || !strings.Contains(errb, `no open milestone is titled "v9"`) || !strings.Contains(errb, `"v1"`) {
		t.Fatalf("code %d, err %q", code, errb)
	}
	code, _, errb = issueHyp([]string{"edit", "-C", dir, "5", "--milestone", "dup"}, "")
	if code != 1 || !strings.Contains(errb, "2 open milestones are titled") {
		t.Fatalf("code %d, err %q", code, errb)
	}
	for _, r := range issues.reqs {
		if r.Method != "GET" {
			t.Errorf("a write followed a milestone error: %v", r)
		}
	}
	if api.revoked != len(api.perms) || len(api.perms) != 2 {
		t.Errorf("minted %d, revoked %d", len(api.perms), api.revoked)
	}
}

func TestIssueEdit(t *testing.T) {
	dir, api, issues := issueProject(t, logScan)
	code, out, errb := issueHyp([]string{"edit", "5", "-C", dir, "--title", "New title", "--body-file", "-",
		"--add-label", "bug", "--add-label", "p1", "--remove-label", "needs triage", "--milestone", "v1"}, "Body from stdin.")
	if code != 0 {
		t.Fatalf("code %d, err %s", code, errb)
	}
	want := []string{"GET /repos/acme/widgets/milestones", "PATCH /repos/acme/widgets/issues/5",
		"POST /repos/acme/widgets/issues/5/labels", "DELETE /repos/acme/widgets/issues/5/labels/needs triage"}
	if !reflect.DeepEqual(issues.paths(), want) {
		t.Fatalf("requests %q, want %q", issues.paths(), want)
	}
	if got, want := issues.reqs[1].Body, map[string]any{"title": "New title", "body": "Body from stdin.", "milestone": float64(1)}; !reflect.DeepEqual(got, want) {
		t.Errorf("patch %v, want %v", got, want)
	}
	if got, want := issues.reqs[2].Body, map[string]any{"labels": []any{"bug", "p1"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("labels %v, want %v", got, want)
	}
	if !strings.HasPrefix(out, "issue: edited #5") || !reflect.DeepEqual(api.perms, issuePermsWant) || api.revoked != 1 {
		t.Errorf("out %q, tokens %v, revoked %d", out, api.perms, api.revoked)
	}
	if got := readFile(t, filepath.Join(dir, "scan.log")); got != "[issue_title] New title\n[issue_body] Body from stdin.\n" {
		t.Errorf("the scan saw %q", got)
	}

	// Labels alone change no field; --no-milestone sends a null.
	issues.reqs = nil
	if code, _, errb = issueHyp([]string{"edit", "-C", dir, "5", "--add-label", "bug"}, ""); code != 0 || !reflect.DeepEqual(issues.paths(), []string{"POST /repos/acme/widgets/issues/5/labels"}) {
		t.Fatalf("labels only: code %d, %q, err %s", code, issues.paths(), errb)
	}
	issues.reqs = nil
	if code, _, errb = issueHyp([]string{"edit", "-C", dir, "5", "--no-milestone"}, ""); code != 0 || !reflect.DeepEqual(issues.reqs[0].Body, map[string]any{"milestone": nil}) {
		t.Fatalf("--no-milestone: code %d, body %v, err %s", code, issues.reqs, errb)
	}
}

func TestIssueCloseAndReopen(t *testing.T) {
	dir, api, issues := issueProject(t, logScan)
	code, out, errb := issueHyp([]string{"close", "-C", dir, "7", "--reason", "not_planned", "--comment-file", "-"}, "Out of scope.")
	if code != 0 || out != "issue: closed #7 (not_planned)\n" {
		t.Fatalf("code %d, out %q, err %s", code, out, errb)
	}
	want := []string{"POST /repos/acme/widgets/issues/7/comments", "PATCH /repos/acme/widgets/issues/7"}
	if !reflect.DeepEqual(issues.paths(), want) {
		t.Fatalf("requests %q, want %q", issues.paths(), want)
	}
	if !reflect.DeepEqual(issues.reqs[0].Body, map[string]any{"body": "Out of scope."}) ||
		!reflect.DeepEqual(issues.reqs[1].Body, map[string]any{"state": "closed", "state_reason": "not_planned"}) {
		t.Errorf("bodies %v, %v", issues.reqs[0].Body, issues.reqs[1].Body)
	}
	if got := readFile(t, filepath.Join(dir, "scan.log")); got != "[comment] Out of scope.\n" {
		t.Errorf("the scan saw %q", got)
	}
	if !reflect.DeepEqual(api.perms, issuePermsWant) || api.revoked != 1 {
		t.Errorf("tokens %v revoked %d", api.perms, api.revoked)
	}

	issues.reqs = nil
	if code, out, errb = issueHyp([]string{"close", "-C", dir, "7"}, ""); code != 0 || out != "issue: closed #7\n" ||
		!reflect.DeepEqual(issues.reqs[0].Body, map[string]any{"state": "closed"}) || len(issues.reqs) != 1 {
		t.Fatalf("plain close: code %d, out %q, %v, err %s", code, out, issues.reqs, errb)
	}
	issues.reqs = nil
	if code, out, errb = issueHyp([]string{"reopen", "-C", dir, "7", "--comment-file", writeText(t, "Back on.")}, ""); code != 0 || out != "issue: reopened #7\n" {
		t.Fatalf("reopen: code %d, out %q, err %s", code, out, errb)
	}
	if !reflect.DeepEqual(issues.paths(), []string{"POST /repos/acme/widgets/issues/7/comments", "PATCH /repos/acme/widgets/issues/7"}) ||
		!reflect.DeepEqual(issues.reqs[1].Body, map[string]any{"state": "open", "state_reason": "reopened"}) {
		t.Errorf("reopen requests %v", issues.reqs)
	}

	// The comment is not lost silently when the close then fails.
	issues.failPatch = true
	if code, _, errb = issueHyp([]string{"close", "-C", dir, "7", "--comment-file", writeText(t, "Done.")}, ""); code != 1 || !strings.Contains(errb, "the comment was posted, but the issue is not changed") {
		t.Fatalf("code %d, err %q", code, errb)
	}
}

// A comment takes pull requests write too, so it works on a pull request.
func TestIssueComment(t *testing.T) {
	dir, api, issues := issueProject(t, logScan)
	code, out, errb := issueHyp([]string{"comment", "-C", dir, "9", "--body-file", "-"}, "Looks good.\nSecond line.\n")
	if code != 0 || out != "issue: commented on #9\n" {
		t.Fatalf("code %d, out %q, err %s", code, out, errb)
	}
	if !reflect.DeepEqual(issues.paths(), []string{"POST /repos/acme/widgets/issues/9/comments"}) ||
		!reflect.DeepEqual(issues.reqs[0].Body, map[string]any{"body": "Looks good.\nSecond line.\n"}) {
		t.Errorf("requests %v", issues.reqs)
	}
	want := []map[string]any{{"issues": "write", "pull_requests": "write", "metadata": "read"}}
	if !reflect.DeepEqual(api.perms, want) || api.revoked != 1 {
		t.Errorf("tokens %v revoked %d, want %v and 1", api.perms, api.revoked, want)
	}
}

// A scan that stops a text stops the act before any token is minted or any request made.
func TestIssueActsScanBeforeAnyToken(t *testing.T) {
	scan := `cat > /dev/null; echo "has a secret" >&2; exit 1`
	body := writeText(t, "text")
	for _, args := range [][]string{
		{"create", "--title", "t"},
		{"create", "--title", "t", "--body-file", body},
		{"edit", "5", "--title", "t"},
		{"edit", "5", "--body-file", body},
		{"close", "5", "--comment-file", body},
		{"reopen", "5", "--comment-file", body},
		{"comment", "5", "--body-file", body},
	} {
		dir, api, issues := issueProject(t, scan)
		code, _, errb := issueHyp(append(args, "-C", dir), "")
		if code != 1 || !strings.Contains(errb, "commands.scan stopped the") || !strings.Contains(errb, "has a secret") {
			t.Errorf("%q: code %d, err %q", args, code, errb)
		}
		if len(api.perms) != 0 || api.revoked != 0 || len(issues.reqs) != 0 {
			t.Errorf("%q: tokens %v, requests %v", args, api.perms, issues.paths())
		}
	}
	// Only the texts the act sends are scanned: a label or a milestone is not text.
	dir, api, _ := issueProject(t, scan)
	if code, _, errb := issueHyp([]string{"edit", "-C", dir, "5", "--add-label", "bug"}, ""); code != 0 || len(api.perms) != 1 {
		t.Errorf("a label-only edit: code %d, err %q", code, errb)
	}
}

func TestIssueUsage(t *testing.T) {
	dir, api, issues := issueProject(t, "")
	body := writeText(t, "text")
	for _, args := range [][]string{
		nil, {"frobnicate", "5"}, {"create"}, {"create", "--title", " "}, {"create", "--title", "t", "5"},
		{"create", "--title", "t", "--add-label", "x"},
		{"edit"}, {"edit", "x", "--title", "t"}, {"edit", "0", "--title", "t"}, {"edit", "5"}, {"edit", "5", "--title", ""},
		{"edit", "5", "--milestone", "1", "--no-milestone"}, {"edit", "5", "--add-label", "a", "--remove-label", "a"},
		{"edit", "5", "--milestone", ""}, {"edit", "5", "--reason", "completed"},
		{"close"}, {"close", "5", "6"}, {"close", "5", "--reason", "wontfix"}, {"close", "5", "--title", "x"},
		{"close", "5", "--comment-file", writeText(t, " \n")},
		{"reopen", "5", "--reason", "completed"}, {"comment", "5"}, {"comment", "5", "--body-file", writeText(t, "")},
		{"comment", "5", "--comment-file", body},
	} {
		code, _, errb := issueHyp(append(args, "-C", dir), "")
		if code != 2 {
			t.Errorf("%q: code %d, want 2 (err %q)", args, code, errb)
		}
	}
	if len(api.perms) != 0 || len(issues.reqs) != 0 {
		t.Errorf("a usage error minted %v or sent %v", api.perms, issues.paths())
	}
	// A missing file is an error, not a usage mistake, and still sends nothing.
	if code, _, _ := issueHyp([]string{"comment", "-C", dir, "5", "--body-file", filepath.Join(t.TempDir(), "none")}, ""); code != 1 {
		t.Errorf("a missing file: code %d, want 1", code)
	}
	if len(api.perms) != 0 {
		t.Errorf("tokens %v", api.perms)
	}
}
