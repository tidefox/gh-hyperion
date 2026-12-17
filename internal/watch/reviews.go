package watch

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Pull request review states, normalized to lowercase as GitHub reports them.
const (
	ReviewChangesRequested = "changes_requested"
	ReviewApproved         = "approved"
	ReviewCommented        = "commented"
	ReviewDismissed        = "dismissed"
	ReviewPending          = "pending"
)

// Review is one submitted pull request review and its inline comments.
type Review struct {
	ID          string          `json:"id"`
	Author      string          `json:"author"`
	AuthorIsBot bool            `json:"author_is_bot,omitempty"`
	State       string          `json:"state"`
	Body        string          `json:"body,omitempty"`
	Commit      string          `json:"commit,omitempty"`
	SubmittedAt time.Time       `json:"submitted_at,omitempty"`
	Comments    []ReviewComment `json:"comments,omitempty"`
	Truncated   bool            `json:"truncated,omitempty"`
}

// ReviewComment is one inline diff comment submitted as part of a pull request review.
type ReviewComment struct {
	ID       string `json:"id,omitempty"`
	Path     string `json:"path"`
	Line     int    `json:"line,omitempty"`
	DiffHunk string `json:"diff_hunk,omitempty"`
	Body     string `json:"body"`
}

// reviewsQuery reads a pull request's reviews and each review's inline comments.
const reviewsQuery = `query($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviews(first: 100, after: $after) {
        pageInfo { hasNextPage endCursor }
        nodes {
          id
          databaseId
          state
          body
          submittedAt
          author {
            login
            __typename
          }
          commit {
            oid
          }
          comments(first: 100) {
            pageInfo { hasNextPage }
            nodes {
              id
              path
              line
              originalLine
              diffHunk
              body
            }
          }
        }
      }
    }
  }
}`

type reviewsData struct {
	Repository *struct {
		PullRequest *struct {
			Reviews struct {
				PageInfo struct {
					HasNextPage bool
					EndCursor   string
				}
				Nodes []struct {
					ID          string
					DatabaseID  int64 `json:"databaseId"`
					State       string
					Body        string
					SubmittedAt time.Time
					Author      *struct {
						Login    string
						Typename string `json:"__typename"`
					}
					Commit *struct {
						Oid string
					}
					Comments struct {
						PageInfo struct {
							HasNextPage bool
						}
						Nodes []struct {
							ID           string
							Path         string
							Line         int
							OriginalLine int
							DiffHunk     string
							Body         string
						}
					}
				}
			}
		}
	}
}

// FetchReviews reads the reviews (and each review's inline comments) of pull request number
// in owner/name, up to maxPages*100 reviews.
func FetchReviews(ctx context.Context, d Doer, owner, name string, number int) ([]Review, error) {
	var out []Review
	var after any
	for page := 0; page < maxPages; page++ {
		var data reviewsData
		vars := map[string]any{"owner": owner, "name": name, "number": number, "after": after}
		if err := d.GraphQL(ctx, reviewsQuery, vars, &data); err != nil {
			return nil, err
		}
		if data.Repository == nil || data.Repository.PullRequest == nil {
			return nil, fmt.Errorf("no pull request %s/%s#%d", owner, name, number)
		}
		revs := data.Repository.PullRequest.Reviews
		for _, n := range revs.Nodes {
			id := n.ID
			if id == "" && n.DatabaseID > 0 {
				id = strconv.FormatInt(n.DatabaseID, 10)
			}
			r := Review{
				ID:          id,
				State:       strings.ToLower(n.State),
				Body:        n.Body,
				SubmittedAt: n.SubmittedAt,
				Truncated:   n.Comments.PageInfo.HasNextPage,
			}
			if n.Author != nil {
				r.Author = n.Author.Login
				r.AuthorIsBot = n.Author.Typename == "Bot"
			}
			if n.Commit != nil {
				r.Commit = n.Commit.Oid
			}
			for _, c := range n.Comments.Nodes {
				line := c.Line
				if line == 0 {
					line = c.OriginalLine
				}
				r.Comments = append(r.Comments, ReviewComment{
					ID:       c.ID,
					Path:     c.Path,
					Line:     line,
					DiffHunk: c.DiffHunk,
					Body:     c.Body,
				})
			}
			out = append(out, r)
		}
		if !revs.PageInfo.HasNextPage {
			return out, nil
		}
		after = revs.PageInfo.EndCursor
	}
	return nil, fmt.Errorf("%s/%s#%d has more than %d reviews", owner, name, number, maxPages*100)
}

// IsAllowedReviewer reports whether author is a non-bot GitHub user login listed in
// reviewers (compared without regard to case). A bot account never matches a user login.
func IsAllowedReviewer(author string, isBot bool, reviewers []string) bool {
	if author == "" || isBot || len(reviewers) == 0 {
		return false
	}
	lower := strings.ToLower(author)
	if strings.HasSuffix(lower, "[bot]") {
		return false
	}
	for _, r := range reviewers {
		if strings.EqualFold(r, author) {
			return true
		}
	}
	return false
}
