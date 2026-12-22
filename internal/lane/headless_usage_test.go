//go:build unix

package lane

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/usage"
)

func TestHeadlessTurnJournalsItsShareOfTheSessionTotals(t *testing.T) {
	r := newHeadlessRig(t)
	result := func(n int, cost float64) string {
		return fmt.Sprintf(`{"type":"result","total_cost_usd":%g,"usage":{"input_tokens":1},"modelUsage":{"a":{"inputTokens":%d,"cacheCreationInputTokens":%d,"cacheReadInputTokens":%d,"outputTokens":%d},"b":{"outputTokens":1}}}`+"\n", cost, n, 2*n, 3*n, 4*n)
	}
	// The last result of a turn holds its totals.
	r.stream(result(5, 0.1) + result(10, 0.25))
	r.run(context.Background())
	// The second turn resumes the session, whose totals carry over.
	dir := filepath.Join(r.rec.ConfigDir, "projects", notSlug.ReplaceAllString(r.rec.Worktree, "-"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	r.write(filepath.Join(dir, r.rec.Session+".jsonl"), "{}\n")
	r.stream(result(15, 0.4))
	r.run(context.Background())
	// A turn that printed no result journals no usage.
	r.stream("")
	r.run(context.Background())

	got := r.entries(usage.KindTurnUsage)
	if len(got) != 2 {
		t.Fatalf("%d usage entries, want 2: %+v", len(got), got)
	}
	all, err := r.jr.Read(r.rec.Project, r.rec.Item)
	if err != nil {
		t.Fatal(err)
	}
	total, headless := usage.RunTurnCost(all)
	want := usage.TurnCost{Turns: 3, Measured: 2, Tokens: usage.Tokens{Input: 15, CacheWrite: 30, CacheRead: 45, Output: 61}, CostUSD: 0.4}
	if !headless || total != want {
		t.Fatalf("RunTurnCost = %+v, want %+v", total, want)
	}
	if got[1].Fields["cost_usd"] != 0.15 || got[1].Fields["output"] != float64(20) {
		t.Fatalf("second turn = %+v", got[1].Fields)
	}
}
