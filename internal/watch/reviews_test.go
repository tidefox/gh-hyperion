package watch

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestFetchReviews(t *testing.T) {
	revs, err := FetchReviews(context.Background(), &fake{t: t, files: []string{"reviews/changes_requested.json"}}, "acme", "widgets", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) != 1 {
		t.Fatalf("got %d reviews, want 1", len(revs))
	}
	r := revs[0]
	if r.ID != "PRR_kwDOacme001" || r.Author != "dana" || r.AuthorIsBot || r.State != ReviewChangesRequested || r.Commit != "abc123" {
		t.Fatalf("review = %+v", r)
	}
	if !r.SubmittedAt.Equal(time.Date(2026, 12, 12, 10, 5, 0, 0, time.UTC)) {
		t.Errorf("submittedAt = %v", r.SubmittedAt)
	}
	if !strings.Contains(r.Body, "tighten the validation") {
		t.Errorf("body = %q", r.Body)
	}
	if len(r.Comments) != 2 {
		t.Fatalf("comments = %+v", r.Comments)
	}
	if c := r.Comments[0]; c.Path != "internal/export/csv.go" || c.Line != 42 || !strings.Contains(c.DiffHunk, "WriteCSV") || !strings.Contains(c.Body, "Return an error") {
		t.Errorf("comment[0] = %+v", c)
	}
	// When GitHub reports line=null (outdated), originalLine is used.
	if c := r.Comments[1]; c.Path != "internal/export/csv_test.go" || c.Line != 18 {
		t.Errorf("comment[1] = %+v (want line 18 from originalLine)", c)
	}
}

func TestFetchReviewsPaginationAndTruncation(t *testing.T) {
	f := &fake{t: t, files: []string{"reviews/page1.json", "reviews/page2.json"}}
	revs, err := FetchReviews(context.Background(), f, "acme", "widgets", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) != 2 || len(f.vars) != 2 || f.vars[0]["after"] != nil || f.vars[1]["after"] != "rev_c1" {
		t.Fatalf("revs=%d vars=%v", len(revs), f.vars)
	}
	if revs[0].State != ReviewCommented || revs[1].State != ReviewChangesRequested || !revs[1].Truncated {
		t.Errorf("revs = %+v", revs)
	}

	// Missing PR returns an error.
	if _, err := FetchReviews(context.Background(), &fake{t: t, files: []string{"pr_missing.json"}}, "acme", "widgets", 7); err == nil || !strings.Contains(err.Error(), "no pull request") {
		t.Errorf("missing PR: %v", err)
	}

	// Too many pages fails closed.
	many := &fake{t: t}
	for i := 0; i < maxPages; i++ {
		many.files = append(many.files, "reviews/page1.json")
	}
	if _, err := FetchReviews(context.Background(), many, "acme", "widgets", 7); err == nil || !strings.Contains(err.Error(), "more than 500 reviews") {
		t.Errorf("too many pages: %v", err)
	}
}

func TestFetchReviewsUntrustedAndBot(t *testing.T) {
	revs, err := FetchReviews(context.Background(), &fake{t: t, files: []string{"reviews/untrusted.json"}}, "acme", "widgets", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) != 2 {
		t.Fatalf("got %d reviews", len(revs))
	}
	if revs[0].Author != "stranger" || revs[0].AuthorIsBot {
		t.Errorf("revs[0] = %+v", revs[0])
	}
	if revs[1].Author != "dana" || !revs[1].AuthorIsBot {
		t.Errorf("revs[1] = %+v", revs[1])
	}
	allowed := []string{"dana", "lee"}
	for i, r := range revs {
		if IsAllowedReviewer(r.Author, r.AuthorIsBot, allowed) {
			t.Errorf("revs[%d] (%s, bot=%v) must not be allowed", i, r.Author, r.AuthorIsBot)
		}
	}
}

func TestIsAllowedReviewer(t *testing.T) {
	reviewers := []string{"Dana", "lee"}
	for _, tc := range []struct {
		author string
		bot    bool
		list   []string
		want   bool
	}{
		{"dana", false, reviewers, true},
		{"DANA", false, reviewers, true},
		{"lee", false, reviewers, true},
		{"stranger", false, reviewers, false},
		{"dana", true, reviewers, false},
		{"dana[bot]", false, reviewers, false},
		{"", false, reviewers, false},
		{"dana", false, nil, false},
	} {
		if got := IsAllowedReviewer(tc.author, tc.bot, tc.list); got != tc.want {
			t.Errorf("IsAllowedReviewer(%q, bot=%v, %v) = %v, want %v", tc.author, tc.bot, tc.list, got, tc.want)
		}
	}
}
