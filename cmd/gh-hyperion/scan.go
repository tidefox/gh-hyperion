package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/cmdenv"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// The kinds of outgoing text, as commands.scan sees them in HYPERION_SCAN_KIND.
const (
	scanPRTitle    = "pr_title"
	scanPRBody     = "pr_body"
	scanIssueTitle = "issue_title"
	scanIssueBody  = "issue_body"
	scanComment    = "comment"
)

var scanKinds = map[string]bool{scanPRTitle: true, scanPRBody: true, scanIssueTitle: true, scanIssueBody: true, scanComment: true}

// scanTimeout is how long commands.scan may run; a test shortens it.
var scanTimeout = 60 * time.Second

const scanErrorOutput = 4000

// scanText runs the project's commands.scan on one text that is about to be sent to GitHub
// as the App, and returns an error when the text must not be sent: the command exited
// non-zero or did not finish in time. The text is the command's standard input and
// HYPERION_SCAN_KIND says what it is. The command is the adapter's, read at root (the
// project's main checkout, never a lane's worktree: the lane could rewrite it), and runs
// there with the lane's environment, which holds no GitHub credential, and without the
// lane's HYPERION_ variables: of those only HYPERION_SCAN_KIND is set (cmdenv.Adapter). With no adapter, or
// no scan key, every text passes. Callers scan before they mint a token, so a text that
// fails reaches GitHub with nothing.
func scanText(ctx context.Context, root string, a *adapter.Adapter, kind, text string) error {
	if !scanKinds[kind] {
		return fmt.Errorf("commands.scan: unknown kind %q", kind)
	}
	if a == nil || a.Commands.Scan == "" {
		return nil
	}
	env := cmdenv.Adapter(lane.LaneEnv(os.Environ()), "HYPERION_SCAN_KIND="+kind)
	out, code, timedOut := hook.ShellIn(ctx, root, a.Commands.Scan, env, scanTimeout, strings.NewReader(text))
	if code == 0 && !timedOut {
		return nil
	}
	why := fmt.Sprintf("exit code %d", code)
	if timedOut {
		why = "it did not finish within " + scanTimeout.String()
	}
	return fmt.Errorf("commands.scan stopped the %s, so it was not posted (%s); change the text and try again\nthe end of its output:\n%s",
		kind, why, tailText(strings.TrimRight(out, "\n"), scanErrorOutput))
}

// governingAdapter finds the adapter that governs an act done from dir, and the root its
// commands run in. In a lane, it is the adapter at the lane record's project root, as
// runPrePR reads it, and never the worktree's copy, which the agent can edit. Elsewhere it
// is the adapter of the repository at dir, which the caller chose with -C: outside a lane
// the adapter is the caller's own, not a boundary against the caller. No adapter at all is
// not an error: the adapter returned is nil. An adapter that cannot be read is, because
// what it allows is then unknown.
func governingAdapter(dir string) (*adapter.Adapter, string, error) {
	jr, err := journal.New("")
	if err != nil {
		return nil, "", err
	}
	rec, err := lanerec.FindState(jr, dir)
	switch {
	case err == nil:
		if rec.Root == "" {
			return nil, "", errors.New("the lane record has no project root, so the adapter cannot be read; claim the lane again")
		}
		a, _, err := loadProject(rec.Root)
		if err != nil {
			return nil, "", err
		}
		return a, rec.Root, nil
	case !errors.Is(err, lanerec.ErrNoLane):
		return nil, "", err
	}
	a, path, err := loadProject(dir)
	var none *adapter.NotFoundError
	if errors.As(err, &none) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return a, filepath.Dir(path), nil
}

// scanTexts scans each text in turn for the adapter that governs dir: kinds[i] is the kind
// of texts[i]. It stops at the first that fails.
func scanTexts(ctx context.Context, dir string, kinds, texts []string) error {
	a, root, err := governingAdapter(dir)
	if err != nil {
		return fmt.Errorf("commands.scan cannot be read: %w", err)
	}
	for i, text := range texts {
		if err := scanText(ctx, root, a, kinds[i], text); err != nil {
			return err
		}
	}
	return nil
}
