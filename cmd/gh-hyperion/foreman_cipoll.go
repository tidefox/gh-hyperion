package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/push"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// The poll's own ties to the clock: it runs beside the loop, whose clock a test moves.
var (
	ciPollNow   = time.Now
	ciPollSleep = func(ctx context.Context, d time.Duration) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
			return nil
		}
	}
)

// clientAge is how long the poll keeps a client. The token cache serves none with less than
// its margin of ten minutes left.
const clientAge = 5 * time.Minute

// ciPolls ties foreman.CIPoll to the project's journal and to GitHub.
type ciPolls struct {
	*foreman.CIPoll
	jr      *journal.Journal
	project string

	mu    sync.Mutex
	lanes []foreman.LoopLane // as the loop's last tick read them

	clients map[string]ciClient // by repository
}

type ciClient struct {
	*ghapp.Client
	made time.Time
}

func newCIPolls(jr *journal.Journal, project string, interval time.Duration, log func(string)) *ciPolls {
	c := &ciPolls{jr: jr, project: project, clients: map[string]ciClient{}}
	c.CIPoll = &foreman.CIPoll{
		Interval: interval, Now: ciPollNow, Sleep: ciPollSleep, Log: log,
		Targets: c.targets,
		Last:    func(item string) (foreman.SnapshotPR, bool) { return foreman.ReadPRSeenOf(jr, project, item) },
		Save:    func(p foreman.SnapshotPR) error { return foreman.WritePRSeen(jr, project, p) },
		Read:    c.read, Full: c.full,
	}
	return c
}

// start polls beside the caller until the func it returns is called, which waits for the end.
func (c *ciPolls) start(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

func (c *ciPolls) setLanes(lanes []foreman.LoopLane) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lanes = lanes
}

// targets are the pull requests the ticks look at: those that this host's lanes pushed, by the
// journal. A halted foreman has none.
func (c *ciPolls) targets() ([]foreman.CITarget, error) {
	if h, err := foreman.ReadHalt(c.jr, c.project); err != nil || h != nil {
		return nil, err
	}
	c.mu.Lock()
	lanes := c.lanes
	c.mu.Unlock()
	var out []foreman.CITarget
	for _, l := range lanes {
		repo, _, ok := strings.Cut(l.Ref, "#")
		if !ok || l.Stranded {
			continue
		}
		entries, err := c.jr.Read(c.project, l.Item)
		if err != nil {
			return nil, err
		}
		pr := foreman.PRNumber(entries)
		if pr == 0 {
			continue
		}
		t := foreman.CITarget{Item: l.Item, Repo: repo, PR: pr, Head: foreman.Pushed(entries)}
		if since, ok := foreman.SinceFor(entries, t.Head); ok {
			t.Pushed = since.Time
		}
		out = append(out, t)
	}
	return out, nil
}

// client is one for repo with the token that hyp's own cache holds, so that a poll mints at most
// one an hour. A token GitHub no longer takes is dropped by failed.
func (c *ciPolls) client(ctx context.Context, owner, name string) (*ghapp.Client, error) {
	key := owner + "/" + name
	if had, ok := c.clients[key]; ok && ciPollNow().Sub(had.made) < clientAge {
		return had.Client, nil
	}
	id, err := appID()
	if err != nil {
		return nil, err
	}
	var tok string
	if id != "" {
		tok, err = hostToken(ctx, push.Remote{Owner: owner, Repo: name}, readPerms, io.Discard)
	} else { // as openGitHub does
		tok, err = board.Token(ctx, os.Getenv, boardTokenPath(), ghToken)
	}
	if err != nil {
		return nil, err
	}
	cl := ghapp.NewClient(apiBase, tok, nil)
	c.clients[key] = ciClient{cl, ciPollNow()}
	return cl, nil
}

// ratedDoer sends a query and keeps what GitHub said of its limit.
type ratedDoer struct {
	c    *ghapp.Client
	rate ghapp.Rate
}

func (d *ratedDoer) GraphQL(ctx context.Context, query string, vars map[string]any, out any) (err error) {
	d.rate, err = d.c.GraphQLRate(ctx, query, vars, out)
	return err
}

func (d *ratedDoer) ciRate() foreman.CIRate {
	return foreman.CIRate{Limit: d.rate.Limit, Remaining: d.rate.Remaining, Reset: d.rate.Reset}
}

// ask runs one read of repo and gives its failure the shape the poll backs off by.
func (c *ciPolls) ask(ctx context.Context, repo string, f func(d *ratedDoer, owner, name string) error) (foreman.CIRate, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok {
		return foreman.CIRate{}, fmt.Errorf("%q is not a repository", repo)
	}
	cl, err := c.client(ctx, owner, name)
	if err != nil {
		return foreman.CIRate{}, err
	}
	d := &ratedDoer{c: cl}
	err = f(d, owner, name)
	var limited *ghapp.RateLimitError
	var status *ghapp.StatusError
	switch {
	case errors.As(err, &limited):
		refused := &foreman.CIRateError{Until: limited.Reset, Err: err}
		if at := ciPollNow().Add(limited.RetryAfter); limited.RetryAfter > 0 && at.After(refused.Until) {
			refused.Until = at
		}
		return d.ciRate(), refused
	case errors.As(err, &status) && status.Code == http.StatusUnauthorized:
		delete(c.clients, repo)
		if id, _ := appID(); id != "" {
			dropHostToken(push.Remote{Owner: owner, Repo: name}, readPerms)
		}
	}
	return d.ciRate(), err
}

func (c *ciPolls) read(ctx context.Context, repo string, prs []int) (got foreman.CIReading, err error) {
	got.Rate, err = c.ask(ctx, repo, func(d *ratedDoer, owner, name string) (err error) {
		got.PRs, got.Cost, err = watch.FetchMany(ctx, d, owner, name, prs)
		return err
	})
	return got, err
}

func (c *ciPolls) full(ctx context.Context, repo string, pr int) (s watch.Snapshot, rate foreman.CIRate, err error) {
	rate, err = c.ask(ctx, repo, func(d *ratedDoer, owner, name string) (err error) {
		s, err = watch.Fetch(ctx, d, owner, name, pr)
		return err
	})
	return s, rate, err
}
