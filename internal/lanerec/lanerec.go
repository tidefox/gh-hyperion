// Package lanerec is the small part of a lane that its hooks share with the commands that make
// it: the record in .hyperion/lane.json, and the names of the journal entries lanes write.
// It imports nothing of the board or the GitHub App, because the hooks run inside a lane,
// which holds no credential.
package lanerec

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Dir is the directory in a lane's worktree that holds Hyperion's files for it. It ignores
// itself, so nothing in it is ever committed.
const Dir = ".hyperion"

// Info describes a lane. It is what `hyp claim` prints for lane.lua, and what a lane's hooks
// read back from .hyperion/lane.json to find their project and item.
type Info struct {
	Project  string `json:"project"` // the adapter's project.name: the journal's directory
	Item     string `json:"item"`    // the board item's ID: the journal's file
	Title    string `json:"title"`
	Ref      string `json:"ref"` // owner/name#12
	URL      string `json:"url"`
	Lane     string `json:"lane"` // the slot, "1" to max_lanes
	Branch   string `json:"branch"`
	Base     string `json:"base"`
	Worktree string `json:"worktree"` // absolute path
	Brief    string `json:"brief"`    // absolute path of .hyperion/brief.md
	Settings string `json:"settings"` // absolute path of the harness hook settings, "" for a harness with none
	Session  string `json:"session"`  // the harness session ID, a UUID
	Harness  string `json:"harness"`  // claude or agy
	Model    string `json:"model"`
	Launch   Launch `json:"launch"`
}

// Launch is how to start the harness in the worktree.
type Launch struct {
	Argv []string          `json:"argv"`
	Env  map[string]string `json:"env"`   // set for the harness
	Drop []string          `json:"unset"` // removed from its environment: a lane holds no GitHub credential
}

// RecordPath is where a worktree's lane record lives.
func RecordPath(worktree string) string { return filepath.Join(worktree, Dir, "lane.json") }

// WriteRecord writes the lane's .hyperion directory skeleton and lane.json.
func WriteRecord(i Info) error {
	d := filepath.Join(i.Worktree, Dir)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(d, ".gitignore"), []byte("*\n"), 0o644); err != nil {
		return err
	}
	b, err := json.MarshalIndent(i, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(RecordPath(i.Worktree), append(b, '\n'), 0o644)
}

// ErrNoLane means no lane record lies above the directory: it is not a lane's worktree.
var ErrNoLane = errors.New("not in a lane: no .hyperion/lane.json above this directory")

// FindRecord walks up from dir to the worktree root (the first directory holding .git) and
// reads its lane record.
func FindRecord(dir string) (Info, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return Info{}, err
	}
	for {
		b, err := os.ReadFile(RecordPath(d))
		switch {
		case err == nil:
			var i Info
			if err := json.Unmarshal(b, &i); err != nil {
				return Info{}, fmt.Errorf("%s: %w", RecordPath(d), err)
			}
			return i, nil
		case !errors.Is(err, fs.ErrNotExist):
			return Info{}, err
		}
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return Info{}, ErrNoLane
		}
		parent := filepath.Dir(d)
		if parent == d {
			return Info{}, ErrNoLane
		}
		d = parent
	}
}

// The journal entry kinds lanes write (docs/plan.md, "Memory"). The brief reads them back.
const (
	KindClaim        = "claim"         // a lane was claimed: worktree, branch, session, harness
	KindClaimAborted = "claim_aborted" // a claim failed after it began, and its worktree was taken back
	KindVerifyFailed = "verify_failed" // the Stop hook ran the verify command and it failed: try, output
	KindVerifyPassed = "verify_passed" // ...and it passed
	KindFailure      = "failure"       // a try budget ran out: reason, output
	KindWake         = "wake"          // the foreman woke the lane: reason
	KindClose        = "close"         // `lane done` finished: the lane is free

	// The foreman's own entries (docs/adapter.md, "The foreman").
	KindPush       = "push"             // hyp push put a head commit on GitHub: sha, pr, url
	KindPushFailed = "push_failed"      // hyp push failed in a lane: error
	KindCISeen     = "ci_seen"          // the foreman first saw a head commit it has no push for: sha
	KindNeedsYou   = "needs_you"        // the item went to Needs you: failure kind, reason, whether the issue got its line
	KindReview     = "review_requested" // CI is green and the item went to In review: pr
)

// MaxVerifyTries is how many times the Stop hook runs the verify command before a turn
// ends as failed.
const MaxVerifyTries = 2
