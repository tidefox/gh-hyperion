package foreman

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// MaxReviewRounds is the number of CHANGES_REQUESTED reviews by allowed reviewers on the
// same pull request at which the foreman stops waking the lane and asks a human instead.
const MaxReviewRounds = 3

// ThreeReviewRoundsReason is the Needs you reason when a pull request reaches its third
// CHANGES_REQUESTED review round.
const ThreeReviewRoundsReason = "three review rounds: the spec may be unclear"

// Review-related kinds reported in Step.Kind and needs-you. None of them is in wakeable:
// review wakes use their own per-review journal record and three-round cap, and never spend
// a lane's CI wake budget.
const (
	KindReviewChanges = "review_changes"
	KindReviewRounds  = "review_rounds"
	KindReviewNoReply = "review_no_reply"
)

// Bounds on review content kept in the journal and pending sidecar so a huge review cannot
// overflow the journal or the lane's brief.
const (
	maxReviewBodyBytes    = 4000
	maxReviewCommentBytes = 2000
	maxReviewHunkBytes    = 1500
	maxReviewComments     = 30
	maxReviewTotalBytes   = 12000
)

// ReviewWake is a reviewer's CHANGES_REQUESTED review that Plan chose to wake a lane with.
type ReviewWake struct {
	PR     int          `json:"pr"`
	Round  int          `json:"round"`
	Review watch.Review `json:"review"`
}

// ReviewWakeText is what a lane woken for a reviewer's requested changes is told. It is
// fixed text: the review itself is written into .hyperion/brief.md by `hyp brief`, never
// pasted into the pane.
func ReviewWakeText() string {
	return `Hyperion woke you (review_changes). .hyperion/brief.md was just rewritten with a reviewer's requested changes: read the "Review to address" section, address each point (or push back with a reason), write .hyperion/review-reply.md (one line per point), commit any changes, and end your turn. Do not wait for CI or resolve review threads; the foreman pushes, posts your reply, and requests the review again.`
}

// PushedAt returns the timestamp of the latest push entry in this run, or the zero Time if
// the lane has not pushed in this run.
func PushedAt(entries []journal.Entry) time.Time {
	es := Run(entries)
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].Kind == lanerec.KindPush {
			return es[i].Time
		}
	}
	return time.Time{}
}

// ReviewWokenIDs returns the set of review IDs already woken via review_wake in this run
// (for pull request pr, or any PR when pr == 0).
func ReviewWokenIDs(entries []journal.Entry, pr int) map[string]bool {
	out := map[string]bool{}
	for _, e := range Run(entries) {
		if e.Kind != lanerec.KindReviewWake {
			continue
		}
		if pr > 0 {
			if epr := intField(e, "pr"); epr > 0 && epr != pr {
				continue
			}
		}
		if id := str(e, "review_id"); id != "" {
			out[id] = true
		}
	}
	return out
}

// HasPendingReviewWake reports whether this run has a review_wake entry that no later push
// or Needs you has answered.
func HasPendingReviewWake(entries []journal.Entry) bool {
	es := Run(entries)
	for i := len(es) - 1; i >= 0; i-- {
		switch es[i].Kind {
		case lanerec.KindPush, lanerec.KindNeedsYou:
			return false
		case lanerec.KindReviewWake:
			return true
		}
	}
	return false
}

// EvaluateReviews inspects a pull request's reviews against review.reviewers (read from the
// repository's default branch), the lane's current head commit, the latest push timestamp,
// and the review IDs already woken in this run.
//
// Only non-bot logins in reviewers count. rounds is the number of distinct qualifying
// CHANGES_REQUESTED reviews on this pull request (including any already woken in wokenIDs,
// so dismissed earlier rounds still count). next is the latest unwoken CHANGES_REQUESTED
// review that applies to head or was submitted after lastPush and has not been superseded by
// a later APPROVED review from the same reviewer, or nil if none applies.
func EvaluateReviews(reviews []watch.Review, reviewers []string, head string, lastPush time.Time, wokenIDs map[string]bool) (next *watch.Review, rounds int) {
	if len(reviewers) == 0 {
		return nil, len(wokenIDs)
	}
	var trusted []watch.Review
	for _, r := range reviews {
		if watch.IsAllowedReviewer(r.Author, r.AuthorIsBot, reviewers) {
			trusted = append(trusted, r)
		}
	}
	sort.SliceStable(trusted, func(i, j int) bool {
		if trusted[i].SubmittedAt.IsZero() || trusted[j].SubmittedAt.IsZero() {
			return false
		}
		return trusted[i].SubmittedAt.Before(trusted[j].SubmittedAt)
	})

	roundSet := map[string]bool{}
	for id := range wokenIDs {
		if id != "" {
			roundSet[id] = true
		}
	}
	anonRounds := 0
	for _, r := range trusted {
		if r.State != watch.ReviewChangesRequested {
			continue
		}
		if r.ID != "" {
			roundSet[r.ID] = true
		} else {
			anonRounds++
		}
	}
	rounds = len(roundSet) + anonRounds

	approvedBy := map[string]bool{}
	for i := len(trusted) - 1; i >= 0; i-- {
		r := trusted[i]
		authorKey := strings.ToLower(r.Author)
		if r.State == watch.ReviewApproved {
			approvedBy[authorKey] = true
			continue
		}
		if r.State != watch.ReviewChangesRequested {
			continue
		}
		if approvedBy[authorKey] {
			continue
		}
		onHead := head != "" && r.Commit != "" && r.Commit == head
		afterPush := !lastPush.IsZero() && !r.SubmittedAt.IsZero() && r.SubmittedAt.After(lastPush)
		if !onHead && !afterPush {
			continue
		}
		if r.ID != "" && wokenIDs[r.ID] {
			continue
		}
		cp := r
		return &cp, rounds
	}
	return nil, rounds
}

// BoundReview returns a copy of r whose body, inline comments, and diff hunks fit within
// the brief and journal size caps.
func BoundReview(r watch.Review) watch.Review {
	out := r
	out.Body = headText(strings.TrimSpace(r.Body), maxReviewBodyBytes)
	out.Comments = nil
	budget := maxReviewTotalBytes - len(out.Body)
	if budget < 0 {
		budget = 0
	}
	for i, c := range r.Comments {
		if i >= maxReviewComments || budget <= 0 {
			out.Truncated = true
			break
		}
		bc := watch.ReviewComment{
			ID:   c.ID,
			Path: c.Path,
			Line: c.Line,
		}
		bodyMax := maxReviewCommentBytes
		if bodyMax > budget {
			bodyMax = budget
		}
		bc.Body = headText(strings.TrimSpace(c.Body), bodyMax)
		budget -= len(bc.Body)
		if c.DiffHunk != "" && budget > 0 {
			hunkMax := maxReviewHunkBytes
			if hunkMax > budget {
				hunkMax = budget
			}
			bc.DiffHunk = tailText(c.DiffHunk, hunkMax)
			budget -= len(bc.DiffHunk)
		}
		out.Comments = append(out.Comments, bc)
	}
	return out
}

// WritePendingReview stores a bounded pending review beside the item's journal (mode 0600)
// so `hyp lane review-wake` can record it without passing multi-line review text on the
// command line.
func WritePendingReview(jr *journal.Journal, project, item string, rw ReviewWake) error {
	p, err := jr.File(project, item, lanerec.ReviewExt)
	if err != nil {
		return err
	}
	rw.Review = BoundReview(rw.Review)
	data, err := json.Marshal(rw)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".review-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

// ReadPendingReview reads the pending review sidecar beside the item's journal. A missing
// file returns (zero, false, nil).
func ReadPendingReview(jr *journal.Journal, project, item string) (ReviewWake, bool, error) {
	p, err := jr.File(project, item, lanerec.ReviewExt)
	if err != nil {
		return ReviewWake{}, false, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return ReviewWake{}, false, nil
	}
	if err != nil {
		return ReviewWake{}, false, err
	}
	var rw ReviewWake
	if err := json.Unmarshal(data, &rw); err != nil {
		return ReviewWake{}, false, fmt.Errorf("%s: %w", p, err)
	}
	return rw, true, nil
}

// RecordReviewWake appends a review_wake entry for (project, item) once per review ID in
// the current run. If a pending review sidecar matches the review ID, its bounded body and
// inline comments are stored in the journal entry so `hyp brief` can render "Review to
// address" purely from the journal. Repeating it for the same review ID is a no-op and
// returns recorded=false.
func RecordReviewWake(jr *journal.Journal, project, item string, rw ReviewWake) (bool, error) {
	if strings.TrimSpace(rw.Review.ID) == "" {
		return false, errors.New("review-wake: review ID is required")
	}
	entries, err := jr.Read(project, item)
	if err != nil {
		return false, err
	}
	if woken := ReviewWokenIDs(entries, rw.PR); woken[rw.Review.ID] {
		return false, nil
	}
	if pending, ok, err := ReadPendingReview(jr, project, item); err == nil && ok && pending.Review.ID == rw.Review.ID {
		if rw.PR == 0 {
			rw.PR = pending.PR
		}
		if rw.Round == 0 {
			rw.Round = pending.Round
		}
		if rw.Review.Author == "" {
			rw.Review.Author = pending.Review.Author
		}
		if rw.Review.Commit == "" {
			rw.Review.Commit = pending.Review.Commit
		}
		if rw.Review.SubmittedAt.IsZero() {
			rw.Review.SubmittedAt = pending.Review.SubmittedAt
		}
		if rw.Review.Body == "" {
			rw.Review.Body = pending.Review.Body
		}
		if len(rw.Review.Comments) == 0 {
			rw.Review.Comments = pending.Review.Comments
			rw.Review.Truncated = pending.Review.Truncated
		}
	}
	bounded := BoundReview(rw.Review)
	fields := map[string]any{
		"review_id": bounded.ID,
	}
	if rw.PR > 0 {
		fields["pr"] = rw.PR
	}
	if bounded.Author != "" {
		fields["author"] = bounded.Author
	}
	if bounded.Commit != "" {
		fields["head"] = bounded.Commit
	}
	if rw.Round > 0 {
		fields["round"] = rw.Round
	}
	if !bounded.SubmittedAt.IsZero() {
		fields["submitted_at"] = bounded.SubmittedAt.UTC().Format(time.RFC3339)
	}
	if bounded.Body != "" {
		fields["body"] = bounded.Body
	}
	if len(bounded.Comments) > 0 {
		cs := make([]map[string]any, 0, len(bounded.Comments))
		for _, c := range bounded.Comments {
			cm := map[string]any{"path": c.Path, "body": c.Body}
			if c.Line > 0 {
				cm["line"] = c.Line
			}
			if c.DiffHunk != "" {
				cm["diff_hunk"] = c.DiffHunk
			}
			cs = append(cs, cm)
		}
		fields["comments"] = cs
	}
	if bounded.Truncated {
		fields["truncated"] = true
	}
	if _, err := jr.Append(project, item, lanerec.KindReviewWake, fields); err != nil {
		return false, err
	}
	if p, err := jr.File(project, item, lanerec.ReviewExt); err == nil {
		_ = os.Remove(p)
	}
	return true, nil
}

func intField(e journal.Entry, key string) int {
	switch v := e.Fields[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		n, _ := strconv.Atoi(v)
		return n
	}
	return 0
}

// headText keeps the first n bytes of s at a UTF-8 rune boundary, marking truncation.
func headText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 0 {
		return "(cut)"
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.TrimRight(s[:n], " \t\n") + "\n(cut)"
}

// tailText keeps the last n bytes of s at a UTF-8 rune boundary, marking truncation.
func tailText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 0 {
		return "(cut)"
	}
	s = s[len(s)-n:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return "(cut)\n" + s
}
