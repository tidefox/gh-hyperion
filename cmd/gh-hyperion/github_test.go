package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

// fakeGitHub answers the REST and GraphQL calls the foreman's commands make as a user's
// token (the board token): a pull request's checks, the pull request of a branch, and issue
// comments. Responses are canned files in testdata/watch.
type fakeGitHub struct {
	t              *testing.T
	mu             sync.Mutex
	pr             string // the file answering a pull request query
	branch         string // the file answering a branch query
	reviews        string // optional file under testdata/watch answering a reviews query
	defaultAdapter string // optional .hyperion.toml content on the default branch (404 when empty)
	comments       []string
	queries        int
	failPR         bool
	failComment    bool
	head           string // replaces the fixtures' head commit, abc123, when set
	noLogs         bool   // job logs answer 410, as GitHub's do once they expire
	logFetches     int    // job logs read, which is once per new failure, never once per tick
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{t: t, pr: "pr_mixed.json", branch: "branch_prs.json"}
	srv := httptest.NewServer(f)
	oldAPI, oldGh := apiBase, ghToken
	apiBase = srv.URL
	ghToken = func(context.Context) (string, error) { return "", fmt.Errorf("gh must not run") }
	t.Cleanup(func() { srv.Close(); apiBase, ghToken = oldAPI, oldGh })
	t.Setenv("HYPERION_APP_ID", "")
	t.Setenv(board.TokenEnv, boardtest.Token)
	return f
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+boardtest.Token {
		w.WriteHeader(401)
		return
	}
	b, _ := io.ReadAll(r.Body)
	switch {
	case r.Method == "POST" && r.URL.Path == "/graphql":
		var req struct{ Query string }
		json.Unmarshal(b, &req)
		f.queries++
		file := f.pr
		if strings.Contains(req.Query, "pullRequests(") {
			file = f.branch
		} else if strings.Contains(req.Query, "reviews(") && f.reviews != "" {
			file = f.reviews
		} else if f.failPR {
			w.WriteHeader(502)
			fmt.Fprint(w, `{"message": "Bad Gateway"}`)
			return
		}
		data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "watch", file))
		if err != nil {
			f.t.Error(err)
		}
		if f.head != "" {
			data = []byte(strings.ReplaceAll(string(data), "abc123", f.head))
		}
		w.Write(data)
	case r.Method == "GET" && r.URL.Path == "/repos/acme/widgets":
		fmt.Fprint(w, `{"default_branch": "main", "owner": {"login": "acme", "type": "User"}}`)
	case r.Method == "GET" && r.URL.Path == "/repos/acme/widgets/contents/.hyperion.toml":
		if f.defaultAdapter == "" && handleActiveClaimContext(w, r) {
			return
		}
		if f.defaultAdapter == "" {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"message": "Not Found"}`)
			return
		}
		fmt.Fprint(w, f.defaultAdapter)
	case r.Method == "GET" && r.URL.Path == "/repos/acme/widgets/actions/jobs/9001/logs":
		// GitHub answers with a redirect to a signed address on another host.
		f.logFetches++
		if f.noLogs {
			w.WriteHeader(410)
			fmt.Fprint(w, `{"message": "Logs expired"}`)
			return
		}
		http.Redirect(w, r, "/blob/job_9001.log", http.StatusFound)
	case r.Method == "GET" && r.URL.Path == "/blob/job_9001.log":
		data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "watch", "job_9001.log"))
		if err != nil {
			f.t.Error(err)
		}
		w.Write(data)
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/comments"):
		if f.failComment {
			w.WriteHeader(403)
			fmt.Fprint(w, `{"message": "Resource not accessible by integration"}`)
			return
		}
		var body struct{ Body string }
		json.Unmarshal(b, &body)
		f.comments = append(f.comments, r.URL.Path+" "+body.Body)
		w.WriteHeader(201)
		fmt.Fprint(w, `{}`)
	default:
		r.Body = io.NopCloser(bytes.NewReader(b)) // read above; the claim fake's writes need it
		if handleActiveClaimContext(w, r) {
			return
		}
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(500)
	}
}
