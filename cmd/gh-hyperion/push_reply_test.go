package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func writeReviewReply(t *testing.T, laneDir, text string) string {
	t.Helper()
	d := filepath.Join(laneDir, lanerec.Dir)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(d, lanerec.FileReviewReply)
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPushPostsReviewReplyAndRequestsReviewAgain(t *testing.T) {
	laneDir, jr, api := reviewLane(t, `reviewers = ["dana"]`)

	// First push opens PR #5 (no reply yet).
	pushOK(t, "-C", laneDir)
	if len(api.comments) != 0 || len(api.reviews) != 1 {
		t.Fatalf("initial push: comments=%v reviews=%v", api.comments, api.reviews)
	}

	// Lane addresses review with a commit and a point-by-point reply.
	gitIn(t, laneDir, "commit", "-q", "--allow-empty", "-m", "fix: return error on empty rows")
	passHead(t, jr, "acme-widgets", "PVTI_x", laneDir)
	reply := "- csv.go:42: now returns ErrEmpty on empty input\n- csv_test.go:18: added TestWriteCSVEmpty"
	replyPath := writeReviewReply(t, laneDir, reply)

	out, _ := pushOK(t, "-C", laneDir)
	if !strings.Contains(out, "posted review reply on #5") || !strings.Contains(out, "requested review from dana") {
		t.Fatalf("reply push: out=%q", out)
	}
	if len(api.comments) != 1 || api.comments[0] != reply {
		t.Fatalf("comments = %q, want [%q]", api.comments, reply)
	}
	if len(api.reviews) != 2 || !reflect.DeepEqual(api.reviews[1], map[string]any{"reviewers": []any{"dana"}}) {
		t.Fatalf("reviews = %v", api.reviews)
	}
	if _, err := os.Stat(replyPath); !os.IsNotExist(err) {
		t.Errorf("review-reply.md should be removed after posting, stat err=%v", err)
	}
	// PR token requested issues:write for the reply, and every token was revoked.
	if got := api.perms[len(api.perms)-1]["issues"]; got != "write" {
		t.Errorf("PR token perms = %v, want issues=write", api.perms[len(api.perms)-1])
	}
	if api.revoked != len(api.perms) {
		t.Errorf("revoked %d of %d tokens", api.revoked, len(api.perms))
	}
	es, _ := jr.Read("acme-widgets", "PVTI_x")
	es = nonVerifyEntries(es)
	if len(es) != 2 || es[1].Fields["review_reply"] != true {
		t.Errorf("journal = %+v", es)
	}
}

func TestPushPostsReviewReplyWithNoCodeChange(t *testing.T) {
	laneDir, jr, api := reviewLane(t, `reviewers = ["dana"]`)
	pushOK(t, "-C", laneDir)

	// Push back with no new commit: only .hyperion/review-reply.md is written.
	reply := "- csv.go:42: kept nil return because callers expect an empty file for zero rows"
	replyPath := writeReviewReply(t, laneDir, reply)

	out, _ := pushOK(t, "-C", laneDir)
	if !strings.Contains(out, "updated #5") || !strings.Contains(out, "posted review reply on #5") || !strings.Contains(out, "requested review from dana") {
		t.Fatalf("pushback push: out=%q", out)
	}
	if len(api.comments) != 1 || api.comments[0] != reply {
		t.Fatalf("comments = %q", api.comments)
	}
	if len(api.reviews) != 2 {
		t.Fatalf("expected review re-requested, got %v", api.reviews)
	}
	if _, err := os.Stat(replyPath); !os.IsNotExist(err) {
		t.Errorf("review-reply.md still exists after pushback")
	}
	es, _ := jr.Read("acme-widgets", "PVTI_x")
	es = nonVerifyEntries(es)
	if len(es) != 2 || es[1].Fields["review_reply"] != true {
		t.Errorf("journal = %+v", es)
	}
}

func TestPushScansReviewReplyBeforeMintingToken(t *testing.T) {
	// commands.scan rejects any comment containing "FORBIDDEN".
	laneDir, _, api := scanLane(t, `grep -q FORBIDDEN && exit 1; exit 0`)
	replyPath := writeReviewReply(t, laneDir, "Leaked FORBIDDEN word")

	var out, errb bytes.Buffer
	code := run([]string{"push", "-C", laneDir}, &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "commands.scan stopped the comment") {
		t.Fatalf("code=%d out=%q err=%q", code, &out, &errb)
	}
	if len(api.perms) != 0 || len(api.comments) != 0 {
		t.Fatalf("token minted (%v) or comment posted (%v) despite scan failure", api.perms, api.comments)
	}
	if _, err := os.Stat(replyPath); err != nil {
		t.Errorf("reply file should stay after refused push: %v", err)
	}
}

func TestPushRefusesReviewReplySymlinkBeforeToken(t *testing.T) {
	laneDir, _, api := reviewLane(t, `reviewers = ["dana"]`)
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("super-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(laneDir, lanerec.Dir)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(d, lanerec.FileReviewReply)); err != nil {
		t.Skip("symlinks unsupported:", err)
	}

	var out, errb bytes.Buffer
	code := run([]string{"push", "-C", laneDir}, &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "symlink") {
		t.Fatalf("code=%d out=%q err=%q", code, &out, &errb)
	}
	if len(api.perms) != 0 || len(api.comments) != 0 {
		t.Fatalf("token minted (%v) or comment posted (%v) for symlink", api.perms, api.comments)
	}
}

func TestPushKeepsReplyOnCommentErrorAndSkipsEmptyOrNoPR(t *testing.T) {
	laneDir, jr, api := reviewLane(t, `reviewers = ["dana"]`)
	api.failComment = true
	replyPath := writeReviewReply(t, laneDir, "- point 1: fixed")

	var out, errb bytes.Buffer
	code := run([]string{"push", "-C", laneDir}, &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "review reply was not posted") {
		t.Fatalf("code=%d out=%q err=%q", code, &out, &errb)
	}
	if _, err := os.Stat(replyPath); err != nil {
		t.Errorf("reply file must stay on disk when comment post fails: %v", err)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_x")
	es = nonVerifyEntries(es)
	if len(es) != 2 || es[0].Kind != "push" || es[0].Fields["review_reply_error"] == nil || es[1].Kind != "push_failed" {
		t.Fatalf("journal = %+v", es)
	}

	// Empty reply is ignored; --no-pr skips reply.
	laneDir2, _, api2 := reviewLane(t, `reviewers = ["dana"]`)
	writeReviewReply(t, laneDir2, "   \n\t\n")
	pushOK(t, "-C", laneDir2)
	if len(api2.comments) != 0 {
		t.Errorf("empty reply posted a comment: %v", api2.comments)
	}

	writeReviewReply(t, laneDir2, "- point 1: fixed")
	pushOK(t, "-C", laneDir2, "--no-pr")
	if len(api2.comments) != 0 {
		t.Errorf("--no-pr posted a comment: %v", api2.comments)
	}
}
