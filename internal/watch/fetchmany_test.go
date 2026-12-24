package watch

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type manyDoer struct{ query, answer string }

func (d *manyDoer) GraphQL(_ context.Context, query string, _ map[string]any, out any) error {
	d.query = query
	return json.Unmarshal([]byte(d.answer), out)
}

const manyAnswer = `{"rateLimit": {"cost": 1}, "repository": {
  "p7": {"number": 7, "state": "OPEN", "mergeable": "MERGEABLE", "headRefOid": "abc", "baseRefName": "main",
    "commits": {"nodes": [{"commit": {"oid": "abc", "statusCheckRollup": {"contexts": {"pageInfo": {"hasNextPage": false}, "nodes": [
      {"__typename": "CheckRun", "name": "test", "status": "COMPLETED", "conclusion": "SUCCESS", "isRequired": true},
      {"__typename": "StatusContext", "context": "lint", "state": "PENDING", "isRequired": true}]}}}}]}},
  "p8": {"number": 8, "state": "MERGED", "headRefOid": "def", "commits": {"nodes": []}},
  "p9": {"number": 9, "state": "OPEN", "headRefOid": "fed", "commits": {"nodes": [{"commit": {"oid": "fed",
    "statusCheckRollup": {"contexts": {"pageInfo": {"hasNextPage": true}, "nodes": []}}}}]}}}}`

func TestFetchManyReadsSeveralPullRequestsWithOneCheapQuery(t *testing.T) {
	d := &manyDoer{answer: manyAnswer}
	prs, cost, err := FetchMany(context.Background(), d, "acme", "widgets", []int{7, 8, 9, 7})
	if err != nil || cost != 1 {
		t.Fatal(cost, err)
	}
	if s := prs[7]; s.Repo != "acme/widgets" || s.State != "open" || s.Head != "abc" || len(s.Checks) != 2 ||
		!s.Checks[0].Required || s.Checks[0].Conclusion != "success" || s.Checks[1].Status != "pending" {
		t.Errorf("#7: %+v", s)
	}
	if prs[8].State != "merged" {
		t.Errorf("#8: %+v", prs[8])
	}
	if _, ok := prs[9]; ok {
		t.Error("#9 has checks that were not read, and is given all the same")
	}
	if strings.Count(d.query, "p7:") != 1 || !strings.Contains(d.query, "isRequired(pullRequestNumber: 9)") {
		t.Errorf("query: %s", d.query)
	}
	// Each would cost a request for every check run.
	for _, dear := range []string{"annotations", "steps", "reviews"} {
		if strings.Contains(d.query, dear) {
			t.Errorf("the query reads %s", dear)
		}
	}
	if _, _, err := FetchMany(context.Background(), d, "acme", "widgets", []int{7, 10}); err == nil {
		t.Error("a pull request GitHub did not answer for is no error")
	}
}
