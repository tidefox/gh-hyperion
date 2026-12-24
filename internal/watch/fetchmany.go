package watch

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// manyFields is what FetchMany reads of one pull request, %d being its number. It leaves out
// what makes the query dear: the steps and annotations of each check run, one request a run each
// in GitHub's count, so that all of a foreman's pull requests cost the least a query can, a point.
const manyFields = `
    p%[1]d: pullRequest(number: %[1]d) {
      number url state isDraft mergeable mergeStateStatus headRefOid baseRefName createdAt reviewDecision
      commits(last: 1) { nodes { commit { oid committedDate statusCheckRollup { contexts(first: 100) {
        pageInfo { hasNextPage }
        nodes {
          __typename
          ... on CheckRun { name status conclusion detailsUrl startedAt completedAt databaseId isRequired(pullRequestNumber: %[1]d) }
          ... on StatusContext { context state targetUrl createdAt isRequired(pullRequestNumber: %[1]d) }
        }
      } } } } }
    }`

// FetchMany reads several pull requests of owner/name with one query, and returns them by number
// with what the query cost in GitHub's points. It is for a look between two ticks: a failed job
// has no title, summary or reason it never started, which Fetch gives, and a pull request with
// more than 100 checks, whose verdict they could not give, is left out.
func FetchMany(ctx context.Context, d Doer, owner, name string, numbers []int) (prs map[int]Snapshot, cost int, err error) {
	var q strings.Builder
	q.WriteString("query($owner: String!, $name: String!) {\n  rateLimit { cost }\n  repository(owner: $owner, name: $name) {")
	asked := map[int]bool{}
	for _, n := range numbers {
		if !asked[n] {
			asked[n] = true
			fmt.Fprintf(&q, manyFields, n)
		}
	}
	q.WriteString("\n  }\n}")
	var data struct {
		RateLimit  struct{ Cost int }
		Repository map[string]json.RawMessage
	}
	if err := d.GraphQL(ctx, q.String(), map[string]any{"owner": owner, "name": name}, &data); err != nil {
		return nil, 0, err
	}
	prs = map[int]Snapshot{}
	for n := range asked {
		var pr *pullRequest
		if raw := data.Repository[fmt.Sprintf("p%d", n)]; raw != nil {
			if err := json.Unmarshal(raw, &pr); err != nil {
				return nil, 0, err
			}
		}
		if pr == nil {
			return nil, 0, fmt.Errorf("no pull request %s/%s#%d", owner, name, n)
		}
		s := pr.snapshot(owner + "/" + name)
		if len(pr.Commits.Nodes) > 0 && pr.Commits.Nodes[0].Commit.StatusCheckRollup != nil {
			c := pr.Commits.Nodes[0].Commit
			if c.Oid != s.Head || c.StatusCheckRollup.Contexts.PageInfo.HasNextPage {
				continue
			}
			if s.Checks, err = c.StatusCheckRollup.Contexts.checks(); err != nil {
				return nil, 0, err
			}
		}
		prs[n] = s
	}
	return prs, data.RateLimit.Cost, nil
}
