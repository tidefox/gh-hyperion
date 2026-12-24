package watch

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Doer sends one GraphQL query. *ghapp.Client is one; so are the fakes in the tests.
type Doer interface {
	GraphQL(ctx context.Context, query string, vars map[string]any, out any) error
}

// maxPages bounds the pages of checks one pass reads, 100 to a page. A pull request with more
// is an error: a verdict from a part of its checks could call it green.
const maxPages = 5

// snapshotQuery reads a pull request and, on its head commit, every check run and commit
// status, each with whether branch protection requires it (isRequired needs no admin right).
const snapshotQuery = `query($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    defaultBranchRef { name }
    pullRequest(number: $number) {
      number
      url
      state
      isDraft
      mergeable
      mergeStateStatus
      headRefOid
      baseRefName
      createdAt
      reviewDecision
      commits(last: 1) {
        nodes {
          commit {
            oid
            committedDate
            statusCheckRollup {
              contexts(first: 100, after: $after) {
                pageInfo { hasNextPage endCursor }
                nodes {
                  __typename
                  ... on CheckRun {
                    name
                    status
                    conclusion
                    detailsUrl
                    title
                    summary
                    startedAt
                    completedAt
                    databaseId
                    isRequired(pullRequestNumber: $number)
                    ` + RunFields + `
                  }
                  ... on StatusContext {
                    context
                    state
                    targetUrl
                    description
                    createdAt
                    isRequired(pullRequestNumber: $number)
                  }
                }
              }
            }
          }
        }
      }
    }
  }
}`

// branchQuery finds the open pull request from a branch, newest first. It is for showing a
// lane, never for deciding anything about it.
const branchQuery = `query($owner: String!, $name: String!, $branch: String!) {
  repository(owner: $owner, name: $name) {
    pullRequests(headRefName: $branch, states: OPEN, first: 5, orderBy: {field: CREATED_AT, direction: DESC}) {
      nodes { number state url headRefOid }
    }
  }
}`

type contexts struct {
	PageInfo struct {
		HasNextPage bool
		EndCursor   string
	}
	Nodes []struct {
		Typename    string `json:"__typename"`
		Name        string
		Status      string
		Conclusion  string
		DetailsURL  string `json:"detailsUrl"`
		Title       string
		Summary     string
		StartedAt   time.Time
		CompletedAt time.Time
		DatabaseID  int64 `json:"databaseId"`
		Context     string
		State       string
		TargetURL   string `json:"targetUrl"`
		Description string
		CreatedAt   time.Time
		IsRequired  bool
		RunFacts
	}
}

type pullRequest struct {
	Number           int
	URL              string
	State            string
	IsDraft          bool
	Mergeable        string
	MergeStateStatus string
	HeadRefOid       string
	BaseRefName      string
	CreatedAt        time.Time
	ReviewDecision   string
	Commits          struct {
		Nodes []struct {
			Commit struct {
				Oid               string
				CommittedDate     time.Time
				StatusCheckRollup *struct{ Contexts contexts }
			}
		}
	}
}

// snapshot is the pull request without its checks.
func (pr *pullRequest) snapshot(repo string) Snapshot {
	s := Snapshot{
		Repo: repo, Number: pr.Number, URL: pr.URL, State: strings.ToLower(pr.State), Draft: pr.IsDraft,
		Head: pr.HeadRefOid, Base: pr.BaseRefName,
		Mergeable: strings.ToLower(pr.Mergeable), MergeState: strings.ToLower(pr.MergeStateStatus),
		Review: strings.ToLower(pr.ReviewDecision), Created: pr.CreatedAt,
	}
	if len(pr.Commits.Nodes) > 0 {
		s.HeadCommitted = pr.Commits.Nodes[0].Commit.CommittedDate
	}
	return s
}

type snapshotData struct {
	Repository *struct {
		DefaultBranchRef *struct {
			Name string
		}
		PullRequest *pullRequest
	}
}

var jobPat = regexp.MustCompile(`/actions/runs/\d+/job/(\d+)`)

// Fetch reads pull request number in owner/name: its state and every check on its head
// commit. One pass, a handful of requests at most, and no waiting.
func Fetch(ctx context.Context, d Doer, owner, name string, number int) (Snapshot, error) {
	var s Snapshot
	var after any
	for page := 0; page < maxPages; page++ {
		var data snapshotData
		vars := map[string]any{"owner": owner, "name": name, "number": number, "after": after}
		if err := d.GraphQL(ctx, snapshotQuery, vars, &data); err != nil {
			return Snapshot{}, err
		}
		if data.Repository == nil || data.Repository.PullRequest == nil {
			return Snapshot{}, fmt.Errorf("no pull request %s/%s#%d", owner, name, number)
		}
		pr := data.Repository.PullRequest
		if page == 0 {
			s = pr.snapshot(owner + "/" + name)
			if data.Repository.DefaultBranchRef != nil {
				s.DefaultBranch = data.Repository.DefaultBranchRef.Name
			}
		}
		if len(pr.Commits.Nodes) == 0 || pr.Commits.Nodes[0].Commit.StatusCheckRollup == nil {
			return s, nil // nothing has reported on the head commit yet
		}
		if oid := pr.Commits.Nodes[0].Commit.Oid; oid != s.Head {
			// The branch moved between two pages: the pages describe different commits.
			return Snapshot{}, errors.New("the head commit moved while its checks were read; ask again")
		}
		ctxs := pr.Commits.Nodes[0].Commit.StatusCheckRollup.Contexts
		checks, err := ctxs.checks()
		if err != nil {
			return Snapshot{}, err
		}
		s.Checks = append(s.Checks, checks...)
		if !ctxs.PageInfo.HasNextPage {
			return s, nil
		}
		after = ctxs.PageInfo.EndCursor
	}
	return Snapshot{}, fmt.Errorf("%s/%s#%d has more than %d checks; a verdict from some of them could miss a failure", owner, name, number, maxPages*100)
}

// checks maps the page's check runs and commit statuses.
func (cs contexts) checks() ([]Check, error) {
	var out []Check
	for _, n := range cs.Nodes {
		switch n.Typename {
		case "CheckRun":
			c := Check{
				Name: n.Name, Source: "check_run", Status: strings.ToLower(n.Status), Conclusion: strings.ToLower(n.Conclusion),
				Required: n.IsRequired, URL: n.DetailsURL, JobID: n.DatabaseID, Title: n.Title, Summary: n.Summary,
				Started: n.StartedAt, Completed: n.CompletedAt, NeverStarted: n.NeverStarted(n.Conclusion),
			}
			// For GitHub Actions a job's ID is its check run's ID; for any other app
			// the check run's ID names no job, so there is no log command to give.
			if m := jobPat.FindStringSubmatch(n.DetailsURL); m != nil {
				c.JobID, _ = strconv.ParseInt(m[1], 10, 64)
			} else if !strings.Contains(n.DetailsURL, "/actions/runs/") {
				c.JobID = 0
			}
			out = append(out, c)
		case "StatusContext":
			out = append(out, statusCheck(n.Context, n.State, n.TargetURL, n.Description, n.CreatedAt, n.IsRequired))
		default:
			return nil, fmt.Errorf("a check of type %q is not one this version reads", n.Typename)
		}
	}
	return out, nil
}

// statusCheck maps a commit status onto a check: success, failure and error are finished,
// pending and expected (a required status nobody has reported) are not.
func statusCheck(name, state, url, desc string, at time.Time, required bool) Check {
	c := Check{Name: name, Source: "status", Required: required, URL: url, Title: desc, Started: at}
	switch state = strings.ToLower(state); state {
	case "success", "failure", "error":
		c.Status, c.Conclusion = "completed", state
	default: // pending, expected
		c.Status = "pending"
	}
	return c
}

// ForBranch returns the newest open pull request from branch in owner/name, or 0 if there is
// none. A branch name says nothing of which repository its head lives in, nor whether this
// run of a lane made it: use it to display, never to act.
func ForBranch(ctx context.Context, d Doer, owner, name, branch string) (int, error) {
	var data struct {
		Repository *struct {
			PullRequests struct{ Nodes []struct{ Number int } }
		}
	}
	if err := d.GraphQL(ctx, branchQuery, map[string]any{"owner": owner, "name": name, "branch": branch}, &data); err != nil {
		return 0, err
	}
	if data.Repository == nil {
		return 0, fmt.Errorf("no repository %s/%s", owner, name)
	}
	if len(data.Repository.PullRequests.Nodes) == 0 {
		return 0, nil
	}
	return data.Repository.PullRequests.Nodes[0].Number, nil
}

var (
	refPat = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9-]*)/([A-Za-z0-9._-]+)#([1-9][0-9]*)$`)
	urlPat = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9][A-Za-z0-9-]*)/([A-Za-z0-9._-]+)/pull/([1-9][0-9]*)/?$`)
)

// ParseRef reads a pull request named as "owner/name#12", a pull request URL, or "12" or
// "#12" (the repository is then the caller's default, returned as empty strings).
func ParseRef(s string) (owner, name string, number int, err error) {
	s = strings.TrimSpace(s)
	if m := refPat.FindStringSubmatch(s); m != nil {
		number, _ = strconv.Atoi(m[3])
		return m[1], m[2], number, nil
	}
	if m := urlPat.FindStringSubmatch(s); m != nil {
		number, _ = strconv.Atoi(m[3])
		return m[1], m[2], number, nil
	}
	if n, err := strconv.Atoi(strings.TrimPrefix(s, "#")); err == nil && n > 0 {
		return "", "", n, nil
	}
	return "", "", 0, fmt.Errorf("%q is not a pull request: use 12, #12, owner/name#12 or its URL", s)
}
