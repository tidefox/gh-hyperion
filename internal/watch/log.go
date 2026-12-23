package watch

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// What a failing job's log contributes to a wake, so that the brief stays something a session
// reads at once. The excerpt is the end of the log, where a failure is, after the earlier lines
// that name a failure.
const (
	LogLines     = 60       // lines of one job's log
	LogBytes     = 2800     // bytes of one job's log, after cleaning
	LogJobs      = 2        // failing jobs whose logs are read, in the order the checks list them
	maxLineBytes = 400      // one line, cut here (a minified bundle or a progress bar)
	maxLogRead   = 64 << 20 // bytes read from one log before giving up on it
)

// LogSource opens the log of one Actions job. *ghapp.Client is one; so are the test fakes.
type LogSource interface {
	JobLog(ctx context.Context, owner, repo string, job int64) (io.ReadCloser, error)
}

var (
	stampPat = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z ?`)
	ansiPat  = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	// Cleaned lines that name what failed, and those that only say why.
	namePat    = regexp.MustCompile(`^(--- FAIL|FAIL +\S|panic:)`)
	messagePat = regexp.MustCompile(`^[^ :]+\.go:\d+:`)
)

const cutMark = "(earlier output cut)"

// failure is a line that names a failure, and where in the log it was first printed.
type failure struct {
	at    int // counted in cleaned lines, as skipped is
	text  string
	named bool // it matches namePat
}

// Tail reads a job's log as a stream and returns the end of it: at most LogLines lines and
// LogBytes bytes, without the timestamp GitHub puts on every line, colour codes and other
// control characters. A log runs to megabytes, so only the last lines and the first few that
// name a failure are ever held.
//
// A failed test may print far more than the excerpt holds, so the lines that name a failure
// and fall before the kept end are listed first, in log order, each once, in up to half of
// the excerpt.
//
// Steps that run after the failing one (the job's cleanup) are noise: when the log has
// "##[error]" lines, the excerpt ends at the last of them.
//
// What it returns is text the job printed, which the code under test controls: data, never
// instructions.
func Tail(r io.Reader) (string, error) {
	lim := &io.LimitedReader{R: r, N: maxLogRead + 1}
	br := bufio.NewReaderSize(lim, 64<<10)
	var (
		lines, atError []string
		skipped        int // lines pushed out of the window
		skippedAtError int
		failures       []failure
		count          = map[bool]int{} // failures held, by named
		seen           = map[string]bool{}
	)
	for {
		raw, err := readLine(br)
		if line := clean(raw); line != "" {
			lines = append(lines, line)
			if len(lines) > LogLines {
				lines = append(lines[:0], lines[1:]...)
				skipped++
			}
			named := namePat.MatchString(line)
			if (named || messagePat.MatchString(line)) && count[named] < LogLines && !seen[line] {
				count[named]++
				seen[line] = true
				failures = append(failures, failure{skipped + len(lines) - 1, line, named})
			}
			if strings.HasPrefix(line, "##[error]") {
				atError, skippedAtError = append(atError[:0], lines...), skipped
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	if lim.N <= 0 {
		return "", errors.New("the log is over 64 MiB")
	}
	if atError != nil {
		lines, skipped = atError, skippedAtError
	}
	keep := fit(lines, LogBytes, LogLines)
	var head []string
	// Making room for the failures shortens the end, which can push another one out of it,
	// so this repeats until the cut stays put.
	for {
		head = before(failures, skipped+keep, lines[keep:])
		if len(head) == 0 {
			break
		}
		size := len(cutMark) // the mark's newline is the one the end's last line does not have
		for _, l := range head {
			size += len(l) + 1
		}
		next := fit(lines, LogBytes-size, LogLines-len(head)-1)
		if next <= keep {
			break
		}
		keep = next
	}
	out := strings.Join(lines[keep:], "\n")
	if keep > 0 || skipped > 0 {
		out = cutMark + "\n" + out
	}
	if len(head) > 0 {
		out = strings.Join(head, "\n") + "\n" + out
	}
	return out, nil
}

// fit returns where the longest end of lines within maxBytes and maxLines starts.
func fit(lines []string, maxBytes, maxLines int) int {
	size, keep := 0, len(lines)
	for keep > 0 && len(lines)-keep < maxLines && size+len(lines[keep-1])+1 <= maxBytes {
		keep--
		size += len(lines[keep]) + 1
	}
	return keep
}

// before picks the failures printed ahead of line number cut and not repeated in the kept
// end, within half of the excerpt: names first, then messages, returned in log order.
func before(failures []failure, cut int, end []string) []string {
	kept := map[string]bool{}
	for _, l := range end {
		kept[l] = true
	}
	take := make([]bool, len(failures))
	size, n := 0, 0
	for _, named := range []bool{true, false} {
		for i, f := range failures {
			if f.named != named || f.at >= cut || kept[f.text] {
				continue
			}
			if n < LogLines/2 && size+len(f.text)+1 <= LogBytes/2 {
				take[i] = true
				size += len(f.text) + 1
				n++
			}
		}
	}
	var out []string
	for i, f := range failures {
		if take[i] {
			out = append(out, f.text)
		}
	}
	return out
}

// readLine returns the next line without its newline, keeping at most maxLineBytes of it and
// dropping the rest. It returns io.EOF with the last line when the stream ends.
func readLine(br *bufio.Reader) (string, error) {
	var b []byte
	for {
		part, more, err := br.ReadLine()
		if len(b) < maxLineBytes {
			b = append(b, part...)
		}
		if err != nil {
			return string(b), err
		}
		if !more {
			return string(b), nil
		}
	}
}

// clean drops a line's timestamp, colour codes and control characters, and its end.
func clean(s string) string {
	s = stampPat.ReplaceAllString(s, "")
	s = ansiPat.ReplaceAllString(s, "")
	s = strings.ToValidUTF8(s, "?")
	s = strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// FailureLog is what a red verdict's failing jobs printed at the end, for the lane's brief:
// the excerpt of each GitHub Actions job that failed in a way the lane can fix, up to LogJobs
// of them, under the check's name. A job whose log cannot be read gets a line that says why;
// that never fails the call, since a wake does not wait on a log. It returns "" when no
// failing check names a job.
func FailureLog(ctx context.Context, src LogSource, v Verdict) string {
	owner, name, ok := strings.Cut(v.Repo, "/")
	if !ok {
		return ""
	}
	var parts []string
	seen := map[int64]bool{}
	for _, f := range v.Failing {
		if f.Kind != KindCIFailed || f.JobID == 0 || seen[f.JobID] {
			continue
		}
		if seen[f.JobID] = true; len(parts) == LogJobs {
			break
		}
		parts = append(parts, "== "+oneLine(f.Name)+" ==\n"+jobExcerpt(ctx, src, owner, name, f.JobID))
	}
	return strings.Join(parts, "\n\n")
}

func jobExcerpt(ctx context.Context, src LogSource, owner, name string, job int64) string {
	rc, err := src.JobLog(ctx, owner, name, job)
	if err == nil {
		defer rc.Close()
		var text string
		if text, err = Tail(rc); err == nil {
			if text == "" {
				return "(the log is empty)"
			}
			return text
		}
	}
	return fmt.Sprintf("(log unavailable: %s)", clip(oneLine(err.Error()), 200))
}
