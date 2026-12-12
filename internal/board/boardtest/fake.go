// Package boardtest is a fake GitHub GraphQL API for tests: it answers each operation with a
// canned response from testdata/board, so tests run with no network, and records what it was
// asked.
package boardtest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// Token is the only token the fake accepts.
const Token = "ghp_fake_board_token"

// Request is one operation the fake received.
type Request struct {
	Op    string
	Query string
	Vars  map[string]any
}

type reply struct {
	code int
	body []byte
}

// when picks the requests a reply is for: those whose variable name equals value (nil also
// matches a variable that is absent or null).
type when struct {
	name  string
	value any
}

// Server is the fake API. Script each operation with On before the code under test runs.
type Server struct {
	// URL is the GraphQL endpoint.
	URL string

	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	replies map[string][]reply
	byVar   map[string][]varReply
	reqs    []Request
}

// New starts a fake and stops it when the test ends.
func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{t: t, replies: map[string][]reply{}, byVar: map[string][]varReply{}}
	s.srv = httptest.NewServer(s)
	s.URL = s.srv.URL + "/graphql"
	t.Cleanup(s.srv.Close)
	return s
}

// Dir is testdata/board at the repository root.
func Dir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "testdata", "board")
}

// On answers the operation op with the given testdata files in turn: the first for the
// first request, and so on; the last one answers every request after that.
func (s *Server) On(op string, files ...string) *Server {
	s.t.Helper()
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(Dir(), f))
		if err != nil {
			s.t.Fatal(err)
		}
		s.replies[op] = append(s.replies[op], reply{http.StatusOK, b})
	}
	return s
}

type varReply struct {
	when
	reply
}

// OnVar answers the operation op with a testdata file whenever variable name equals value,
// ahead of any answer set by On.
func (s *Server) OnVar(op, name string, value any, file string) *Server {
	s.t.Helper()
	b, err := os.ReadFile(filepath.Join(Dir(), file))
	if err != nil {
		s.t.Fatal(err)
	}
	s.byVar[op] = append(s.byVar[op], varReply{when{name, value}, reply{http.StatusOK, b}})
	return s
}

// Reset forgets the answers scripted for op, so a test can change the board between two runs.
func (s *Server) Reset(op string) *Server {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.replies, op)
	delete(s.byVar, op)
	return s
}

// OnItems answers a listing of the board with its two pages of items, however often it is
// asked.
func (s *Server) OnItems() *Server {
	return s.OnVar("Items", "after", nil, "items-1.json").OnVar("Items", "after", "cursor-1", "items-2.json")
}

// OnRaw answers op once, and then forever, with an HTTP status and body.
func (s *Server) OnRaw(op string, code int, body string) *Server {
	s.replies[op] = append(s.replies[op], reply{code, []byte(body)})
	return s
}

// Requests returns every operation received so far, oldest first.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.reqs...)
}

// Ops returns the names of the operations received so far.
func (s *Server) Ops() []string {
	var ops []string
	for _, r := range s.Requests() {
		ops = append(ops, r.Op)
	}
	return ops
}

// Last returns the latest request for op.
func (s *Server) Last(op string) (Request, bool) {
	reqs := s.Requests()
	for i := len(reqs) - 1; i >= 0; i-- {
		if reqs[i].Op == op {
			return reqs[i], true
		}
	}
	return Request{}, false
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+Token {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"message":"Bad credentials"}`)
		return
	}
	var req struct {
		Op    string         `json:"operationName"`
		Query string         `json:"query"`
		Vars  map[string]any `json:"variables"`
	}
	if r.Method != http.MethodPost || r.URL.Path != "/graphql" || json.NewDecoder(r.Body).Decode(&req) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.reqs = append(s.reqs, Request{Op: req.Op, Query: req.Query, Vars: req.Vars})
	for _, vr := range s.byVar[req.Op] {
		if req.Vars[vr.name] == vr.value {
			w.WriteHeader(vr.code)
			w.Write(vr.body)
			return
		}
	}
	queue := s.replies[req.Op]
	if len(queue) == 0 {
		s.t.Errorf("boardtest: unscripted operation %q", req.Op)
		http.Error(w, "unscripted operation "+req.Op, http.StatusInternalServerError)
		return
	}
	n := 0
	for _, q := range s.reqs[:len(s.reqs)-1] {
		if q.Op == req.Op {
			n++
		}
	}
	if n >= len(queue) {
		n = len(queue) - 1
	}
	w.WriteHeader(queue[n].code)
	w.Write(queue[n].body)
}

// Close stops the fake before the test ends, so a test can see an unreachable API.
func (s *Server) Close() { s.srv.Close() }
