package ciledger

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	apiVersion     = "2026-03-10"
	maxRunPages    = 10
	maxJobPages    = 10
	maxResponseLen = 16 << 20 // 16 MiB: a 100-run page can exceed 1 MiB
	fetchWorkers   = 4
)

// Fetcher reads GitHub Actions runs, jobs, and timing for one repository.
// Every method is read-only.
type Fetcher interface {
	ListRuns(ctx context.Context, owner, repo string, since time.Time) ([]Run, error)
	ListJobs(ctx context.Context, owner, repo string, runID int64) ([]Job, error)
	RunTiming(ctx context.Context, owner, repo string, runID int64) (Timing, error)
}

// RESTFetcher calls GitHub's REST API directly with a bearer token (GET only).
// Its String method never exposes the token.
type RESTFetcher struct {
	api    string
	token  string
	client *http.Client
}

// NewRESTFetcher returns a read-only Fetcher talking to apiBase (default https://api.github.com).
func NewRESTFetcher(apiBase, token string, client *http.Client) *RESTFetcher {
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}
	if client == nil {
		client = http.DefaultClient
	}
	return &RESTFetcher{
		api:    strings.TrimRight(apiBase, "/"),
		token:  token,
		client: client,
	}
}

func (f *RESTFetcher) String() string { return "ciledger.RESTFetcher{token: redacted}" }

// Fetch reads every workflow run since the given timestamp along with all of its jobs
// (across all attempts) and its billable timing.
func Fetch(ctx context.Context, f Fetcher, owner, repo string, since time.Time) ([]RunDetail, error) {
	runs, err := f.ListRuns(ctx, owner, repo, since)
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		return nil, nil
	}

	details := make([]RunDetail, len(runs))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	workers := fetchWorkers
	if len(runs) < workers {
		workers = len(runs)
	}
	work := make(chan int, len(runs))
	for i := range runs {
		work <- i
	}
	close(work)

	var (
		mu       sync.Mutex
		firstErr error
		wg       sync.WaitGroup
	)
	recordErr := func(e error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = e
			cancel()
		}
		mu.Unlock()
	}

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range work {
				if ctx.Err() != nil {
					return
				}
				r := runs[idx]
				jobs, err := f.ListJobs(ctx, owner, repo, r.ID)
				if err != nil {
					recordErr(fmt.Errorf("run %d jobs: %w", r.ID, err))
					return
				}
				timing, err := f.RunTiming(ctx, owner, repo, r.ID)
				if err != nil {
					recordErr(fmt.Errorf("run %d timing: %w", r.ID, err))
					return
				}
				details[idx] = RunDetail{Run: r, Jobs: jobs, Timing: timing}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return details, nil
}

// ListRuns lists workflow runs created on or after since across all pages (up to 1000).
func (f *RESTFetcher) ListRuns(ctx context.Context, owner, repo string, since time.Time) ([]Run, error) {
	var all []Run
	created := ">=" + since.UTC().Format(time.RFC3339)
	for page := 1; page <= maxRunPages; page++ {
		q := url.Values{
			"created":  {created},
			"per_page": {"100"},
			"page":     {fmt.Sprintf("%d", page)},
		}
		path := fmt.Sprintf("/repos/%s/%s/actions/runs?%s", url.PathEscape(owner), url.PathEscape(repo), q.Encode())
		var resp struct {
			TotalCount   int   `json:"total_count"`
			WorkflowRuns []Run `json:"workflow_runs"`
		}
		if err := f.get(ctx, path, &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.WorkflowRuns...)
		if len(resp.WorkflowRuns) < 100 || (resp.TotalCount > 0 && len(all) >= resp.TotalCount) {
			return all, nil
		}
	}
	return nil, fmt.Errorf("%s/%s has more than %d workflow runs since %s; narrow --since",
		owner, repo, maxRunPages*100, since.UTC().Format(time.RFC3339))
}

// ListJobs lists every job of a workflow run across all attempts (filter=all).
func (f *RESTFetcher) ListJobs(ctx context.Context, owner, repo string, runID int64) ([]Job, error) {
	var all []Job
	for page := 1; page <= maxJobPages; page++ {
		q := url.Values{
			"filter":   {"all"},
			"per_page": {"100"},
			"page":     {fmt.Sprintf("%d", page)},
		}
		path := fmt.Sprintf("/repos/%s/%s/actions/runs/%d/jobs?%s", url.PathEscape(owner), url.PathEscape(repo), runID, q.Encode())
		var resp struct {
			TotalCount int   `json:"total_count"`
			Jobs       []Job `json:"jobs"`
		}
		if err := f.get(ctx, path, &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.Jobs...)
		if len(resp.Jobs) < 100 || (resp.TotalCount > 0 && len(all) >= resp.TotalCount) {
			return all, nil
		}
	}
	return nil, fmt.Errorf("%s/%s run %d has more than %d jobs", owner, repo, runID, maxJobPages*100)
}

// RunTiming reads the billable timing breakdown for one workflow run.
func (f *RESTFetcher) RunTiming(ctx context.Context, owner, repo string, runID int64) (Timing, error) {
	path := fmt.Sprintf("/repos/%s/%s/actions/runs/%d/timing", url.PathEscape(owner), url.PathEscape(repo), runID)
	var t Timing
	if err := f.get(ctx, path, &t); err != nil {
		return Timing{}, err
	}
	return t, nil
}

func (f *RESTFetcher) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.api+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("Authorization", "Bearer "+f.token)
	resp, err := f.client.Do(req)
	if err != nil {
		return fmt.Errorf("GET %s: %w", strings.SplitN(path, "?", 2)[0], err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseLen+1))
	if err != nil {
		return fmt.Errorf("GET %s: %w", strings.SplitN(path, "?", 2)[0], err)
	}
	if len(data) > maxResponseLen {
		return fmt.Errorf("GET %s: response exceeds %d bytes", strings.SplitN(path, "?", 2)[0], maxResponseLen)
	}
	if resp.StatusCode/100 != 2 {
		var apiErr struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &apiErr)
		return fmt.Errorf("GET %s: %s: %s", strings.SplitN(path, "?", 2)[0], resp.Status, apiErr.Message)
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("GET %s: %w", strings.SplitN(path, "?", 2)[0], err)
	}
	return nil
}
