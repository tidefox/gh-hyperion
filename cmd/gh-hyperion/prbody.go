package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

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
