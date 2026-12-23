package ghapp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func shortRetry(t *testing.T, d time.Duration) {
	t.Helper()
	old := retryBase
	retryBase = d
	t.Cleanup(func() { retryBase = old })
}

// flaky answers the first len(fail) requests with those statuses, 0 meaning the connection is
// dropped, and every later one with body.
func flaky(t *testing.T, body string, fail ...int) (*Client, *int) {
	t.Helper()
	shortRetry(t, time.Millisecond)
	calls := new(int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		*calls++
		if *calls > len(fail) {
			_, _ = io.WriteString(w, body)
			return
		}
		if fail[*calls-1] == 0 {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(fail[*calls-1])
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "t", srv.Client()), calls
}

func TestGetIsTriedAgain(t *testing.T) {
	for name, fail := range map[string][]int{
		"502":                {502},
		"429 then 503":       {429, 503},
		"500 then 504":       {500, 504},
		"dropped connection": {0},
	} {
		t.Run(name, func(t *testing.T) {
			c, calls := flaky(t, `{"default_branch":"main"}`, fail...)
			r, err := c.Repo(context.Background(), "acme", "widgets")
			if err != nil || r.DefaultBranch != "main" || *calls != len(fail)+1 {
				t.Fatalf("repo = %+v, err = %v, calls = %d", r, err, *calls)
			}
		})
	}
}

func TestGetGivesUpAfterTwoRetries(t *testing.T) {
	c, calls := flaky(t, `{}`, 500, 502, 503, 504)
	shortRetry(t, 20*time.Millisecond)
	start := time.Now()
	_, err := c.Repo(context.Background(), "acme", "widgets")
	var se *StatusError
	if !errors.As(err, &se) || se.Code != 503 || *calls != 3 {
		t.Fatalf("err = %v, calls = %d, want the third answer", err, *calls)
	}
	// One wait of the base and one of twice that.
	if d := time.Since(start); d < 60*time.Millisecond {
		t.Fatalf("waited %v, want at least 60ms", d)
	}
}

func TestOtherAnswerIsNotTriedAgain(t *testing.T) {
	for _, code := range []int{401, 403, 404, 422} {
		c, calls := flaky(t, `{}`, code)
		if _, err := c.Repo(context.Background(), "acme", "widgets"); err == nil || *calls != 1 {
			t.Fatalf("%d: err = %v, calls = %d", code, err, *calls)
		}
	}
}

func TestWriteIsSentOnce(t *testing.T) {
	ctx := context.Background()
	writes := map[string]func(*Client) error{
		"POST":    func(c *Client) error { return c.Comment(ctx, "acme", "widgets", 1, "hi") },
		"PATCH":   func(c *Client) error { return c.EditIssue(ctx, "acme", "widgets", 1, IssuePatch{State: "closed"}) },
		"DELETE":  func(c *Client) error { return c.Revoke(ctx) },
		"GraphQL": func(c *Client) error { return c.GraphQL(ctx, "mutation{x}", nil, nil) },
	}
	for name, write := range writes {
		for _, fail := range []int{0, 429, 502} {
			c, calls := flaky(t, `{}`, fail)
			if err := write(c); err == nil || *calls != 1 {
				t.Fatalf("%s after %d: err = %v, calls = %d", name, fail, err, *calls)
			}
		}
	}
}

func TestRetryStopsWhenContextIsDone(t *testing.T) {
	shortRetry(t, time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	_, err := NewClient(srv.URL, "t", srv.Client()).Repo(ctx, "acme", "widgets")
	var se *StatusError
	if !errors.As(err, &se) || se.Code != http.StatusBadGateway || calls != 1 {
		t.Fatalf("err = %v, calls = %d, want the 502", err, calls)
	}
}

func TestFileAndJobLogAreTriedAgain(t *testing.T) {
	ctx := context.Background()

	c, calls := flaky(t, "text", 502, 0)
	b, err := c.FileAt(ctx, "acme", "widgets", "a.txt", "main")
	if err != nil || string(b) != "text" || *calls != 3 {
		t.Fatalf("file = %q, err = %v, calls = %d", b, err, *calls)
	}

	c, calls = flaky(t, "log", 0, 502)
	rc, err := c.JobLog(ctx, "acme", "widgets", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, err = io.ReadAll(rc)
	if err != nil || string(b) != "log" || *calls != 3 {
		t.Fatalf("log = %q, err = %v, calls = %d", b, err, *calls)
	}
}
