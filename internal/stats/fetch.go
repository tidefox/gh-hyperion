package stats

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Doer sends one read-only GitHub GraphQL query. *ghapp.Client satisfies it.
type Doer interface {
	GraphQL(ctx context.Context, query string, vars map[string]any, out any) error
}

const (
	maxPRPages     = 10
	maxReviewPages = 5
)

// pullRequestsQuery reads pull requests updated most recently first, along with up to 100
// reviews per pull request. Every query is read-only.
const pullRequestsQuery = `query($owner: String!, $name: String!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequests(first: 100, after: $after, orderBy: {field: UPDATED_AT, direction: DESC}) {
      pageInfo { hasNextPage endCursor }
      nodes {
        number
        title
        url
        state
        headRefName
        createdAt
        updatedAt
        mergedAt
        author {
          login
          __typename
        }
        reviews(first: 100) {
          pageInfo { hasNextPage endCursor }
          nodes {
            id
            databaseId
            state
            submittedAt
            author {
              login
              __typename
            }
          }
        }
      }
    }
  }
}`

// moreReviewsQuery paginates reviews for a pull request that has more than 100 reviews.
const moreReviewsQuery = `query($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviews(first: 100, after: $after) {
        pageInfo { hasNextPage endCursor }
        nodes {
          id
          databaseId
          state
          submittedAt
          author {
            login
            __typename
          }
        }
      }
    }
  }
}`

type reviewNode struct {
	ID          string    `json:"id"`
	DatabaseID  int64     `json:"databaseId"`
	State       string    `json:"state"`
	SubmittedAt time.Time `json:"submittedAt"`
	Author      *struct {
		Login    string `json:"login"`
		Typename string `json:"__typename"`
	} `json:"author"`
}

type prPageData struct {
	Repository *struct {
		PullRequests struct {
			PageInfo struct {
				HasNextPage bool   `json:"hasNextPage"`
				EndCursor   string `json:"endCursor"`
			} `json:"pageInfo"`
			Nodes []struct {
				Number      int        `json:"number"`
				Title       string     `json:"title"`
				URL         string     `json:"url"`
				State       string     `json:"state"`
				HeadRefName string     `json:"headRefName"`
				CreatedAt   time.Time  `json:"createdAt"`
				UpdatedAt   time.Time  `json:"updatedAt"`
				MergedAt    *time.Time `json:"mergedAt"`
				Author      *struct {
					Login    string `json:"login"`
					Typename string `json:"__typename"`
				} `json:"author"`
				Reviews struct {
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
					Nodes []reviewNode `json:"nodes"`
				} `json:"reviews"`
			} `json:"nodes"`
		} `json:"pullRequests"`
	} `json:"repository"`
}

// FetchPRs reads every pull request in owner/name updated on or after since (stopping once
// updatedAt falls before since), including all submitted reviews on each pull request.
func FetchPRs(ctx context.Context, d Doer, owner, name string, since time.Time) ([]PR, error) {
	sinceUTC := since.UTC()
	var out []PR
	var after any

	for page := 0; page < maxPRPages; page++ {
		var data prPageData
		vars := map[string]any{"owner": owner, "name": name, "after": after}
		if err := d.GraphQL(ctx, pullRequestsQuery, vars, &data); err != nil {
			return nil, err
		}
		if data.Repository == nil {
			return nil, fmt.Errorf("no repository %s/%s", owner, name)
		}
		prs := data.Repository.PullRequests
		stopped := false
		for _, n := range prs.Nodes {
			if !n.UpdatedAt.IsZero() && n.UpdatedAt.UTC().Before(sinceUTC) {
				stopped = true
				break
			}
			pr := PR{
				Number:     n.Number,
				Title:      n.Title,
				URL:        n.URL,
				State:      strings.ToLower(n.State),
				HeadBranch: n.HeadRefName,
				CreatedAt:  n.CreatedAt.UTC(),
				UpdatedAt:  n.UpdatedAt.UTC(),
			}
			if n.MergedAt != nil && !n.MergedAt.IsZero() {
				pr.MergedAt = n.MergedAt.UTC()
			}
			if n.Author != nil {
				pr.Author = n.Author.Login
				pr.AuthorIsBot = n.Author.Typename == "Bot" || strings.HasSuffix(strings.ToLower(n.Author.Login), "[bot]")
			}
			for _, rn := range n.Reviews.Nodes {
				pr.Reviews = append(pr.Reviews, toReview(rn))
			}
			if n.Reviews.PageInfo.HasNextPage {
				if n.Reviews.PageInfo.EndCursor == "" {
					return nil, fmt.Errorf("%s/%s#%d: reviews pagination cursor missing", owner, name, n.Number)
				}
				more, err := fetchMoreReviews(ctx, d, owner, name, n.Number, n.Reviews.PageInfo.EndCursor)
				if err != nil {
					return nil, err
				}
				pr.Reviews = append(pr.Reviews, more...)
			}
			out = append(out, pr)
		}
		if stopped || !prs.PageInfo.HasNextPage {
			return out, nil
		}
		if prs.PageInfo.EndCursor == "" {
			return nil, fmt.Errorf("%s/%s: pull request pagination cursor missing", owner, name)
		}
		after = prs.PageInfo.EndCursor
	}
	return nil, fmt.Errorf("%s/%s has more than %d pull requests updated since %s; narrow --since",
		owner, name, maxPRPages*100, sinceUTC.Format(time.RFC3339))
}

func fetchMoreReviews(ctx context.Context, d Doer, owner, name string, number int, cursor string) ([]Review, error) {
	var out []Review
	after := any(cursor)
	for page := 1; page < maxReviewPages; page++ {
		var data struct {
			Repository *struct {
				PullRequest *struct {
					Reviews struct {
						PageInfo struct {
							HasNextPage bool   `json:"hasNextPage"`
							EndCursor   string `json:"endCursor"`
						} `json:"pageInfo"`
						Nodes []reviewNode `json:"nodes"`
					} `json:"reviews"`
				} `json:"pullRequest"`
			} `json:"repository"`
		}
		vars := map[string]any{"owner": owner, "name": name, "number": number, "after": after}
		if err := d.GraphQL(ctx, moreReviewsQuery, vars, &data); err != nil {
			return nil, err
		}
		if data.Repository == nil || data.Repository.PullRequest == nil {
			return nil, fmt.Errorf("no pull request %s/%s#%d", owner, name, number)
		}
		revs := data.Repository.PullRequest.Reviews
		for _, rn := range revs.Nodes {
			out = append(out, toReview(rn))
		}
		if !revs.PageInfo.HasNextPage {
			return out, nil
		}
		if revs.PageInfo.EndCursor == "" {
			return nil, fmt.Errorf("%s/%s#%d: reviews pagination cursor missing", owner, name, number)
		}
		after = revs.PageInfo.EndCursor
	}
	return nil, fmt.Errorf("%s/%s#%d has more than %d reviews", owner, name, number, maxReviewPages*100)
}

func toReview(n reviewNode) Review {
	id := n.ID
	if id == "" && n.DatabaseID > 0 {
		id = strconv.FormatInt(n.DatabaseID, 10)
	}
	r := Review{
		ID:          id,
		State:       strings.ToLower(n.State),
		SubmittedAt: n.SubmittedAt.UTC(),
	}
	if n.Author != nil {
		r.Author = n.Author.Login
		r.AuthorIsBot = n.Author.Typename == "Bot" || strings.HasSuffix(strings.ToLower(n.Author.Login), "[bot]")
	}
	return r
}
