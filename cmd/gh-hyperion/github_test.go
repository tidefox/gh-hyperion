package main

import (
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
	t           *testing.T
	mu          sync.Mutex
	pr          string // the file answering a pull request query
	branch      string // the file answering a branch query
	comments    []string
	queries     int
	failPR      bool
	failComment bool
	head        string // replaces the fixtures' head commit, abc123, when set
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
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(500)
	}
}
