package main

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
)

// laneBody is the body for the pull request a push of dir opens. Outside a lane it is what
// was given. In one, it names the lane's issue with a closing keyword, so that merging the
// pull request closes the issue: GitHub does that as the merger, so the App needs no
// permission on issues (ADR 0003). The record is the state directory's, not the worktree's
// copy, which the agent can edit.
func laneBody(dir string, remote push.Remote, given string) (string, error) {
	jr, err := journal.New("")
	if err != nil {
		return "", err
	}
	rec, err := lanerec.FindState(jr, dir)
	if errors.Is(err, lanerec.ErrNoLane) {
		return given, nil
	}
	if err != nil {
		return "", err
	}
	return composeBody(rec, remote, given), nil
}

// composeBody is the body a lane's pull request gets. With none given it is the closing
// keyword (only for an issue in the repository the pull request goes to: GitHub closes
// nothing across repositories from here, and a draft has no issue) and a line saying the
// lane and the item. A given body is kept, with the keyword added only if it does not
// already close this issue. The item's title is left out: it is the issue's text, which
// anyone may have written, and a keyword in it would close another issue.
func composeBody(rec lanerec.Info, remote push.Remote, given string) string {
	ref, number := sameRepoIssue(rec.Ref, remote)
	closes := ""
	if ref != "" {
		closes = "Closes " + ref
	}
	if strings.TrimSpace(given) != "" {
		if closes == "" || closesIssue(given, remote, number) {
			return given
		}
		return strings.TrimRight(given, "\n") + "\n\n" + closes + "\n"
	}
	line := fmt.Sprintf("Lane %s of %s", rec.Lane, rec.Project)
	if rec.Ref != "" {
		line += ", for " + rec.Ref
	}
	line += ".\n"
	if closes == "" {
		return line
	}
	return closes + "\n\n" + line
}

// sameRepoIssue splits a lane's ref, "owner/name#12", and returns it with its number when it
// names an issue in the repository of remote, else "".
func sameRepoIssue(ref string, remote push.Remote) (string, int) {
	i := strings.LastIndex(ref, "#")
	if i < 0 || !strings.EqualFold(ref[:i], remote.Owner+"/"+remote.Repo) {
		return "", 0
	}
	n, err := strconv.Atoi(ref[i+1:])
	if err != nil || n <= 0 {
		return "", 0
	}
	return ref, n
}

// closesIssue reports whether body has one of GitHub's closing keywords (close, fix and
// resolve, in their three forms, with an optional colon) followed by issue number of
// remote's repository, as #12, owner/name#12 or the issue's URL.
func closesIssue(body string, remote push.Remote, number int) bool {
	repo := regexp.QuoteMeta(remote.Owner + "/" + remote.Repo)
	n := strconv.Itoa(number)
	re := regexp.MustCompile(`(?i)(?:^|[^\w])(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?):?[ \t]+(?:#|` + repo + `#|https://github\.com/` + repo + `/issues/)` + n + `\b`)
	return re.MatchString(body)
}

const (
	// proofPrefix starts Hyperion's one-line deterministic proof summary in a lane's pull
	// request body and in the foreman's App comment (docs/adr/0023-prove-a-lane-by-tier.md).
	proofPrefix = "hyperion: proof: "
	// maxProofStrays bounds the stray file names listed on the single proof line.
	maxProofStrays = 10
)

// proofData holds the facts code gathers from the journal and board to build one proof
// line. No model text enters it.
type proofData struct {
	Tier    string   // "S", "M", or "L"
	Verdict string   // verify verdict at SHA (e.g. "pass")
	SHA     string   // commit SHA (shortened to 12 characters)
	Strays  []string // files outside the item's predicted paths; empty means paths in scope
	CIGreen bool     // true when CI is green at SHA (the foreman's App comment)
}

// validTier returns s normalized as one of the ADR 0023 tier values ("S", "M", "L"), or ""
// for anything else.
func validTier(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case board.TierS:
		return board.TierS
	case board.TierM:
		return board.TierM
	case board.TierL:
		return board.TierL
	}
	return ""
}

// shortProofSHA shortens a commit SHA to 12 characters and strips whitespace or characters
// that could break the single proof line.
func shortProofSHA(sha string) string {
	s := strings.Join(strings.Fields(sha), "")
	if len(s) > 12 {
		s = s[:12]
	}
	return strings.NewReplacer("@", "", "`", "'", "\n", "", "\r", "").Replace(s)
}

// safeProofPath formats one repository-relative path for the single proof line so it stays
// inside its code span on one line and never mentions a user.
func safeProofPath(p string) string {
	q := strings.NewReplacer("`", "'", "@", "").Replace(strconv.QuoteToGraphic(p))
	return "`" + q + "`"
}

// formatProofLine builds the one fixed proof line from journal and board facts alone.
func formatProofLine(p proofData) string {
	tier := validTier(p.Tier)
	if tier == "" {
		tier = "unknown"
	}
	verdict := strings.TrimSpace(p.Verdict)
	switch verdict {
	case lanerec.VerdictPass, lanerec.VerdictFail, lanerec.VerdictBlocked, lanerec.VerdictNotVerified:
	default:
		verdict = lanerec.VerdictNotVerified
	}
	sha := shortProofSHA(p.SHA)
	paths := "paths in scope"
	if len(p.Strays) > 0 {
		sorted := append([]string(nil), p.Strays...)
		sort.Strings(sorted)
		shown := sorted
		more := 0
		if len(shown) > maxProofStrays {
			more = len(shown) - maxProofStrays
			shown = shown[:maxProofStrays]
		}
		parts := make([]string, len(shown))
		for i, f := range shown {
			parts[i] = safeProofPath(f)
		}
		paths = "outside paths: " + strings.Join(parts, ", ")
		if more > 0 {
			paths += fmt.Sprintf(" (+%d more)", more)
		}
	}
	line := fmt.Sprintf("%stier %s, verify %s at %s, %s", proofPrefix, tier, verdict, sha, paths)
	if p.CIGreen {
		line += ", CI green at " + sha
	}
	return line
}

// withProofLine appends one fixed proof line to a pull request body.
func withProofLine(body, line string) string {
	if line == "" {
		return body
	}
	if strings.TrimSpace(body) == "" {
		return line + "\n"
	}
	return strings.TrimRight(body, "\n") + "\n\n" + line + "\n"
}

// proofLineHasSHA reports whether a single line of the App's proof comment already records
// CI green at sha.
func proofLineHasSHA(line, sha string) bool {
	short := shortProofSHA(sha)
	if short == "" {
		return false
	}
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, proofPrefix) {
		return false
	}
	return strings.HasSuffix(trimmed, ", CI green at "+short)
}

// mergeProofComment adds line to existing (the body of the pull request's one App proof
// comment, or "" when none exists yet). If existing already carries a proof line for sha,
// it returns (existing, false) so one SHA is never duplicated. Otherwise it appends line on
// a new line and returns (updated, true).
func mergeProofComment(existing, sha, line string) (string, bool) {
	if strings.TrimSpace(existing) == "" {
		return line, true
	}
	for _, l := range strings.Split(existing, "\n") {
		if proofLineHasSHA(l, sha) {
			return existing, false
		}
	}
	return strings.TrimRight(existing, "\n") + "\n" + line, true
}
