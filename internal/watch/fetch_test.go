package watch

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fake answers each query with the next canned response, and keeps what it was asked.
type fake struct {
	t     *testing.T
	files []string
	vars  []map[string]any
}

func (f *fake) GraphQL(_ context.Context, _ string, vars map[string]any, out any) error {
	f.vars = append(f.vars, vars)
	if len(f.files) == 0 {
		f.t.Fatal("more queries than canned responses")
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "watch", f.files[0]))
	if err != nil {
		f.t.Fatal(err)
	}
	f.files = f.files[1:]
	var env struct{ Data json.RawMessage }
	if err := json.Unmarshal(b, &env); err != nil {
		f.t.Fatal(err)
	}
	return json.Unmarshal(env.Data, out)
}

func TestFetchMixed(t *testing.T) {
	s, err := Fetch(context.Background(), &fake{t: t, files: []string{"pr_mixed.json"}}, "acme", "widgets", 7)
	if err != nil {
		t.Fatal(err)
	}
	if s.Repo != "acme/widgets" || s.Number != 7 || s.State != "open" || s.Head != "abc123" || s.Base != "main" || s.Mergeable != "mergeable" {
		t.Fatalf("snapshot %+v", s)
	}
	if !s.HeadCommitted.Equal(time.Date(2026, 12, 12, 9, 30, 0, 0, time.UTC)) {
		t.Errorf("head committed %v", s.HeadCommitted)
	}
	byName := map[string]Check{}
	for _, c := range s.Checks {
		byName[c.Name] = c
	}
	if len(byName) != 6 {
		t.Fatalf("checks %v", byName)
	}
	b := byName["build"]
	if b.Status != "completed" || b.Conclusion != "failure" || b.JobID != 9001 || b.Title != "3 tests failed" || !b.Required {
		t.Errorf("build %+v", b)
	}
	if e := byName["e2e"]; e.Status != "queued" || e.JobID != 0 {
		t.Errorf("a check of another app has no Actions job: %+v", e)
	}
	if l := byName["legacy-ci"]; l.Source != "status" || l.Status != "completed" || l.Conclusion != "success" {
		t.Errorf("legacy-ci %+v", l)
	}
	if o := byName["other-ci"]; o.Status != "pending" || o.Conclusion != "" {
		t.Errorf("an expected status is pending: %+v", o)
	}

	// The verdict over it: red, naming the one failing run, with a way to read its log.
	v := Evaluate(s, limits, Since{Time: t0, Source: "push"}, t0.Add(15*time.Minute))
	if v.Verdict != Red || v.Kind != KindCIFailed || len(v.Failing) != 1 || v.Failing[0].Log != "gh run view --job 9001 --log-failed -R acme/widgets" {
		t.Errorf("verdict %+v", v)
	}
}

func TestFetchStates(t *testing.T) {
	ctx := context.Background()
	s, err := Fetch(ctx, &fake{t: t, files: []string{"pr_merged.json"}}, "acme", "widgets", 7)
	if err != nil || s.State != "merged" {
		t.Fatalf("merged: %+v, %v", s, err)
	}
	// Nothing has reported on the head commit: no checks, and a draft, still a snapshot.
	s, err = Fetch(ctx, &fake{t: t, files: []string{"pr_no_rollup.json"}}, "acme", "widgets", 7)
	if err != nil || len(s.Checks) != 0 || !s.Draft || s.Mergeable != "unknown" || s.Review != "review_required" {
		t.Fatalf("no rollup: %+v, %v", s, err)
	}
	if _, err := Fetch(ctx, &fake{t: t, files: []string{"pr_missing.json"}}, "acme", "widgets", 7); err == nil || !strings.Contains(err.Error(), "no pull request acme/widgets#7") {
		t.Fatalf("missing: %v", err)
	}
	s, err = Fetch(ctx, &fake{t: t, files: []string{"pr_behind.json"}}, "acme", "widgets", 7)
	if err != nil || s.MergeState != "behind" || s.DefaultBranch != "main" || s.Base != "main" {
		t.Fatalf("behind: %+v, %v", s, err)
	}
	if v := Evaluate(s, limits, Since{Time: t0, Source: "push"}, t0.Add(5*time.Minute)); v.Verdict != Green || !v.OutOfDate() {
		t.Fatalf("behind verdict: %+v", v)
	}
}

func TestFetchReadsEveryPage(t *testing.T) {
	f := &fake{t: t, files: []string{"pr_page1.json", "pr_page2.json"}}
	s, err := Fetch(context.Background(), f, "acme", "widgets", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Checks) != 2 || len(f.vars) != 2 || f.vars[0]["after"] != nil || f.vars[1]["after"] != "c1" {
		t.Fatalf("checks %d, vars %v", len(s.Checks), f.vars)
	}
	// A failure on the second page still makes it red.
	if v := Evaluate(s, limits, Since{Time: t0}, t0); v.Verdict != Red {
		t.Errorf("a failure on page two: %s", v.Verdict)
	}
}

// A pull request with more checks than a pass reads is an error, never a partial green.
func TestFetchRefusesTooManyChecks(t *testing.T) {
	f := &fake{t: t}
	for i := 0; i < maxPages; i++ {
		f.files = append(f.files, "pr_page1.json")
	}
	if _, err := Fetch(context.Background(), f, "acme", "widgets", 7); err == nil || !strings.Contains(err.Error(), "more than 500 checks") {
		t.Fatalf("error %v", err)
	}
}

func TestForBranch(t *testing.T) {
	n, err := ForBranch(context.Background(), &fake{t: t, files: []string{"branch_prs.json"}}, "acme", "widgets", "feat/x")
	if n != 9 || err != nil {
		t.Fatalf("got %d, %v", n, err)
	}
	if n, err = ForBranch(context.Background(), &fake{t: t, files: []string{"branch_none.json"}}, "acme", "widgets", "feat/x"); n != 0 || err != nil {
		t.Fatalf("none: %d, %v", n, err)
	}
}

func TestParseRef(t *testing.T) {
	for in, want := range map[string]string{
		"12": "//12", "#12": "//12", "acme/widgets#12": "acme/widgets/12",
		"https://github.com/acme/widgets/pull/12": "acme/widgets/12", " 12 ": "//12",
	} {
		o, n, num, err := ParseRef(in)
		if got := o + "/" + n + "/" + itoa(num); err != nil || got != want {
			t.Errorf("ParseRef(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0", "-1", "abc", "acme/widgets", "https://example.com/acme/widgets/pull/1", "acme/widgets#0", "a/b#1x"} {
		if _, _, _, err := ParseRef(in); err == nil {
			t.Errorf("ParseRef(%q) should fail", in)
		}
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }
