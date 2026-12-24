package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
)

const (
	// maxSummaryBytes bounds the lane's summary in a pull request body; the rest is cut.
	maxSummaryBytes = 12000
	// maxSummaryCommits bounds the commit subjects listed when the lane left no summary.
	maxSummaryCommits = 20
)

// laneSummary is the lane's own account of its change, .hyperion/pr-summary.md, made safe to
// open a pull request body with, or "" outside a lane and when there is none. The file stays
// where it is, so a later turn can bring it up to date. A summary never stops a push: one that
// cannot be read (a symlink is never followed) is a warning, and the body goes without it.
func laneSummary(dir string, stderr io.Writer) string {
	jr, err := journal.New("")
	if err != nil {
		return ""
	}
	rec, err := lanerec.FindState(jr, dir)
	if err != nil || rec.Worktree == "" {
		return ""
	}
	text, err := readSummary(rec.Worktree)
	if err != nil {
		fmt.Fprintln(stderr, "push: warning: the lane's summary is left out of the pull request:", err)
		return ""
	}
	return safeSummary(text)
}

func readSummary(worktree string) (string, error) {
	hdir := filepath.Join(worktree, lanerec.Dir)
	p := filepath.Join(hdir, lanerec.FilePRSummary)
	for _, f := range []string{hdir, p} {
		st, err := os.Lstat(f)
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if want := f == hdir; st.IsDir() != want || !want && !st.Mode().IsRegular() {
			return "", fmt.Errorf("%s is a symlink or not a regular file", f)
		}
	}
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSummaryBytes+1))
	if err != nil {
		return "", err
	}
	text := string(b)
	if len(b) > maxSummaryBytes {
		text = text[:maxSummaryBytes]
		if i := strings.LastIndexByte(text, '\n'); i > 0 {
			text = text[:i]
		}
		text = strings.ToValidUTF8(text, "") + "\n\n(The lane's summary was longer and is cut here.)"
	}
	if !utf8.ValidString(text) {
		return "", fmt.Errorf("%s is not UTF-8 text", p)
	}
	return text, nil
}

var (
	// closingRef is one of GitHub's closing keywords and the issue it would close.
	closingRef = regexp.MustCompile(`(?i)\b((?:close[sd]?|fix(?:e[sd])?|resolve[sd]?):?[ \t]+)((?:[\w.-]+/[\w.-]+)?#\d+|https://github\.com/[\w.-]+/[\w.-]+/issues/\d+)`)
	mentionRef = regexp.MustCompile(`(^|[^\w/.@-])(@[A-Za-z0-9][\w/-]*)`)
	htmlOpen   = regexp.MustCompile(`<([A-Za-z/!?])`)
)

// safeSummary makes a lane's markdown safe to post as the App. A model wrote it, perhaps after
// reading text by others, so outside code it can close no issue, mention nobody and hold no
// HTML (which could hide text from the reviewer), and no line of it can pass for Hyperion's
// proof line. A code fence it leaves open is closed, so what follows is still markdown.
func safeSummary(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	var out []string
	fence := ""
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.ToLower(strings.TrimLeft(line, " \t>*_-`")), strings.TrimSpace(proofPrefix)) {
			continue
		}
		mark := fenceMark(line)
		switch {
		case fence == "" && mark != "":
			fence = mark
		case fence != "":
			if strings.HasPrefix(mark, fence) && strings.Trim(line, " \t"+fence[:1]) == "" {
				fence = ""
			}
		default:
			line = outsideCode(line, safeText)
		}
		out = append(out, line)
	}
	if fence != "" {
		out = append(out, fence)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func safeText(s string) string {
	s = htmlOpen.ReplaceAllString(s, "&lt;$1")
	s = closingRef.ReplaceAllString(s, "$1`$2`")
	return outsideCode(s, func(s string) string { return mentionRef.ReplaceAllString(s, "$1`$2`") })
}

// fenceMark is the run of backticks or tildes that opens or closes a code fence on line, or "".
func fenceMark(line string) string {
	s := strings.TrimSpace(line)
	for _, c := range []string{"`", "~"} {
		n := len(s) - len(strings.TrimLeft(s, c))
		if n >= 3 && (c == "~" || !strings.Contains(s[n:], "`")) {
			return s[:n]
		}
	}
	return ""
}

// outsideCode applies f to the parts of line that are not in a code span. A run of backticks
// with no run of the same length after it opens no span.
func outsideCode(line string, f func(string) string) string {
	var out, plain strings.Builder
	for i := 0; i < len(line); {
		if line[i] != '`' {
			plain.WriteByte(line[i])
			i++
			continue
		}
		n := backticks(line[i:])
		end := -1
		for j := i + n; j < len(line); {
			if m := backticks(line[j:]); m == 0 {
				j++
			} else if j += m; m == n {
				end = j
				break
			}
		}
		if end < 0 {
			plain.WriteString(line[i : i+n])
			i += n
			continue
		}
		out.WriteString(f(plain.String()))
		plain.Reset()
		out.WriteString(line[i:end])
		i = end
	}
	out.WriteString(f(plain.String()))
	return out.String()
}

func backticks(s string) int { return len(s) - len(strings.TrimLeft(s, "`")) }

// withCommits adds the subjects of the lane's commits to the body of a lane that left no
// summary, so the pull request still says something about the change.
func withCommits(ctx context.Context, dir, body string) string {
	jr, err := journal.New("")
	if err != nil {
		return body
	}
	rec, err := lanerec.FindState(jr, dir)
	if err != nil {
		return body
	}
	base := rec.Base
	if base == "" {
		base = "origin/main"
	}
	env := push.Env(os.Environ(), [2]string{"core.hooksPath", "/dev/null"}, [2]string{"core.fsmonitor", "false"})
	log, err := push.Git(ctx, dir, env, "log", "--no-show-signature", "--no-merges", "--reverse", "--format=%s", base+"..HEAD")
	if err != nil || strings.TrimSpace(log) == "" {
		return body
	}
	subjects := strings.Split(strings.TrimSpace(log), "\n")
	var b strings.Builder
	b.WriteString("The lane left no summary. Its commits:\n\n")
	for i, s := range subjects {
		if i == maxSummaryCommits {
			fmt.Fprintf(&b, "- and %d more\n", len(subjects)-i)
			break
		}
		fmt.Fprintf(&b, "- %s\n", outsideCode(s, safeText))
	}
	return b.String() + "\n" + body
}

// bodyHash names a pull request body, whatever line ends or outer space GitHub gives it back with.
func bodyHash(body string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))))
	return hex.EncodeToString(sum[:])
}

// lastBodyHash is the hash of the body Hyperion last wrote to pull request number of the lane
// of dir, from its journal, or "".
func lastBodyHash(dir string, number int) string {
	jr, err := journal.New("")
	if err != nil {
		return ""
	}
	rec, err := lanerec.FindState(jr, dir)
	if err != nil {
		return ""
	}
	entries, err := jr.Read(rec.Project, rec.Item)
	if err != nil {
		return ""
	}
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		hash, _ := e.Fields["body_hash"].(string)
		if e.Kind == lanerec.KindPush && hash != "" && fmt.Sprint(e.Fields["pr"]) == fmt.Sprint(number) {
			return hash
		}
	}
	return ""
}

// refreshBody brings the open pull request's body up to date with what this push would open
// one with. A body that is not the one Hyperion last wrote was edited by a person, and is left
// alone. A failure is a warning: the commits are up.
func refreshBody(ctx context.Context, pr *ghapp.Client, dir string, remote push.Remote, open *ghapp.PR, body string, pushed *pushRecord, stdout, stderr io.Writer) {
	now := bodyHash(open.Body)
	switch last := lastBodyHash(dir, open.Number); {
	case last == "" || now == bodyHash(body):
		return
	case last != now:
		fmt.Fprintf(stdout, "push: #%d's description was edited on GitHub, so it is left as it is\n", open.Number)
		return
	}
	if err := pr.EditPRBody(ctx, remote.Owner, remote.Repo, open.Number, body); err != nil {
		fmt.Fprintf(stderr, "push: warning: the description of #%d was not updated: %v\n", open.Number, err)
		return
	}
	pushed.bodyHash = bodyHash(body)
	fmt.Fprintf(stdout, "push: updated the description of #%d\n", open.Number)
}
