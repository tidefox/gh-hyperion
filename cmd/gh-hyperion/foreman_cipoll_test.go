//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// pollServer is a GitHub that answers FetchMany for #7 of acme/widgets.
func pollServer(t *testing.T, answer func(w http.ResponseWriter, r *http.Request)) *atomic.Int32 {
	t.Helper()
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		answer(w, r)
	}))
	old := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = old; srv.Close() })
	return &asked
}

func pollAnswer(head, state, status, conclusion string) string {
	return fmt.Sprintf(`{"data": {"rateLimit": {"cost": 1}, "repository": {"p7": {"number": 7, "state": %q, "mergeable": "MERGEABLE",
	  "headRefOid": %q, "commits": {"nodes": [{"commit": {"oid": %[2]q, "statusCheckRollup": {"contexts": {"nodes": [
	  {"__typename": "CheckRun", "name": "test", "status": %q, "conclusion": %q}]}}}}]}}}}}`, state, head, status, conclusion)
}

func TestCIPollsReadTheLanesPullRequestIntoTheSnapshot(t *testing.T) {
	r := newRunEnv(t)
	head := r.commit(t)
	r.pushed(t, head, 7)
	r.foreman(t, "--once") // the first snapshot
	body := pollAnswer(head, "OPEN", "COMPLETED", "SUCCESS")
	asked := pollServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Remaining", "4321")
		io.WriteString(w, body)
	})
	c := newCIPolls(r.jr, "acme-widgets", time.Minute, func(string) {})
	if ts, err := c.targets(); err != nil || len(ts) != 0 {
		t.Fatalf("before a tick: %v, %v", ts, err)
	}
	c.setLanes([]foreman.LoopLane{{Item: holdItem, Ref: "acme/widgets#42", Headless: true}, {Item: "PVTI_draft"}})
	ts, err := c.targets()
	if err != nil || len(ts) != 1 || ts[0].PR != 7 || ts[0].Repo != "acme/widgets" || ts[0].Head != head || ts[0].Pushed.IsZero() {
		t.Fatalf("targets %+v, %v", ts, err)
	}
	got, err := c.read(context.Background(), "acme/widgets", []int{7})
	if err != nil || got.Cost != 1 || got.Rate.Remaining != 4321 || asked.Load() != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	pr := foreman.SnapshotPRFrom(holdItem, watch.Evaluate(got.PRs[7], watch.Limits{}, watch.Since{}, r.now), r.now.Add(time.Second))
	if err := c.Save(pr); err != nil {
		t.Fatal(err)
	}
	s, err := foreman.ReadSnapshot(r.jr, "acme-widgets")
	if err != nil || len(s.PullRequests) != 1 || s.PullRequests[0].Verdict != watch.Green {
		t.Fatalf("snapshot %+v, %v", s.PullRequests, err)
	}

	// Halted: nothing is polled.
	if code, _, errb := hyp("foreman", "halt", "-C", r.root, "--reason", "stop"); code != 0 {
		t.Fatal(errb)
	}
	if ts, err := c.targets(); err != nil || len(ts) != 0 {
		t.Errorf("halted: %v, %v", ts, err)
	}
}

func TestCIPollIsToldHowLongToWait(t *testing.T) {
	newRunEnv(t)
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	old := ciPollNow
	ciPollNow = func() time.Time { return now }
	t.Cleanup(func() { ciPollNow = old })
	asked := pollServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	c := newCIPolls(nil, "acme-widgets", time.Minute, func(string) {})
	_, err := c.read(context.Background(), "acme/widgets", []int{7})
	var refused *foreman.CIRateError
	if !errors.As(err, &refused) || !refused.Until.Equal(now.Add(2*time.Minute)) || asked.Load() != 1 {
		t.Fatalf("%v, asked %d times", err, asked.Load())
	}
}

// The whole of it: a poll that hangs does not hold up the loop, the verdict the next one sees has
// the lane looked at long before the next tick, and the run ends with its polls.
func TestForemanRunActsOnAVerdictAPollSaw(t *testing.T) {
	r := newRunEnv(t)
	head := r.commit(t)
	r.pushed(t, head, 7)
	r.gh.pr, r.gh.head = "pr_no_rollup.json", head // what the ticks read
	start := r.now
	hung, release := make(chan struct{}), make(chan struct{})
	var polls atomic.Int32
	pollServer(t, func(w http.ResponseWriter, req *http.Request) {
		if body, _ := io.ReadAll(req.Body); !strings.Contains(string(body), "rateLimit") {
			req.Body = io.NopCloser(strings.NewReader(string(body)))
			r.gh.ServeHTTP(w, req)
			return
		}
		if polls.Add(1) == 1 {
			close(hung)
			<-release
			r.gh.mu.Lock()
			r.gh.pr = "pr_green.json"
			r.gh.mu.Unlock()
		}
		io.WriteString(w, pollAnswer(head, "OPEN", "COMPLETED", "SUCCESS"))
	})
	var beats atomic.Int64
	oldNow, oldSleep := ciPollNow, ciPollSleep
	t.Cleanup(func() { ciPollNow, ciPollSleep = oldNow, oldSleep })
	ciPollNow = func() time.Time { return start.Add(time.Duration(beats.Load()) * foreman.CIPollBeat) }
	ciPollSleep = func(ctx context.Context, _ time.Duration) error {
		time.Sleep(time.Millisecond)
		beats.Add(1)
		return ctx.Err()
	}
	var loopTime atomic.Int64 // the poll logs by the loop's clock
	clock = func() time.Time { return start.Add(time.Duration(loopTime.Load())) }
	slept := 0
	foremanSleep = func(_ context.Context, d time.Duration) error {
		if slept++; slept == 1 {
			<-hung
		}
		if slept == 5 { // the loop went round while the request hung
			close(release)
		}
		time.Sleep(time.Millisecond)
		if at := time.Duration(loopTime.Add(int64(d))); len(r.ops) > 0 || at > 50*time.Minute {
			return errors.New("over")
		}
		return nil
	}
	foremanHyp = func(_ context.Context, argv []string) (string, error) {
		r.ops = append(r.ops, argv[0])
		return "", nil
	}
	out := r.foreman(t, "--interval", "3600", "--claim=false")
	if len(r.ops) == 0 || !strings.Contains(out, holdItem+" #7 is green: ") {
		t.Fatalf("ops %v, polls %d, out:\n%s", r.ops, polls.Load(), out)
	}
	if n := strings.Count(out, "CI poll"); n != 0 {
		t.Errorf("%d lines about polls in:\n%s", n, out)
	}
	before := polls.Load()
	time.Sleep(20 * time.Millisecond)
	if polls.Load() != before {
		t.Error("the polls outlived the run")
	}
}
