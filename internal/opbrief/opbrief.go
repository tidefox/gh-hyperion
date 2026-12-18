// Package opbrief holds the two parts of the operator's brief (`hyp brief --me`) that need
// local state: when the last brief was taken, and what the journals recorded since. Nothing
// here reads GitHub or the board; the command joins those in.
//
// Events are the facts of the journals, never an agent's account of itself. The journal has
// no "merged" entry: a lane that finished is "closed" and its pull request is named, and the
// brief reads a merge from GitHub (the lane's verdict) while the lane is still open.
package opbrief

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// stateItem names the state file beside the journals: <state>/<project>/operator-brief.json.
// It is not a .jsonl file, so no journal listing ever mistakes it for an item.
const stateItem = "operator-brief"

// State is what is kept between two briefs.
type State struct {
	// Time is when the last brief began. The next one reports what the journals gained after
	// it, so an entry written while that brief was reading GitHub shows in the next.
	Time time.Time `json:"time"`
}

// ReadState returns the last brief's state; ok is false when there has been none.
func ReadState(j *journal.Journal, project string) (st State, ok bool, err error) {
	p, err := j.File(project, stateItem, ".json")
	if err != nil {
		return State{}, false, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, fmt.Errorf("opbrief: %w", err)
	}
	if err := json.Unmarshal(b, &st); err != nil || st.Time.IsZero() {
		// A state that cannot be read is no state: the next brief is a first one and
		// writes a good file.
		return State{}, false, nil
	}
	return st, true, nil
}

// WriteState replaces the state atomically: a brief that is cut off leaves the old one.
func WriteState(j *journal.Journal, project string, st State) error {
	p, err := j.File(project, stateItem, ".json")
	if err != nil {
		return err
	}
	b, err := json.Marshal(State{Time: st.Time.UTC()})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".operator-brief-*.tmp")
	if err != nil {
		return fmt.Errorf("opbrief: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return fmt.Errorf("opbrief: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("opbrief: %w", err)
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return fmt.Errorf("opbrief: %w", err)
	}
	return nil
}

// What an event is, as the brief names it.
const (
	Claimed  = "claimed"   // a lane was claimed
	InReview = "in-review" // CI went green and the item went to In review
	Closed   = "closed"    // the lane was closed (`lane done`), after a merge or forced
	Failed   = "failed"    // a try budget ran out, a claim was taken back, or a push or rebase did not finish
	NeedsYou = "needs-you" // the item went to Needs you
)

// Event is one thing the journals recorded that the operator may not have seen.
type Event struct {
	Time   time.Time `json:"time"`
	Item   string    `json:"item"`
	Kind   string    `json:"kind"`
	PR     int       `json:"pr,omitempty"`
	Detail string    `json:"detail,omitempty"`
}

// Events reads every journal of the project and returns the entries after since and up to
// and including until, oldest first. Journal kinds map to events as the constants above say;
// the rest (wakes, heartbeats, verify tries) are the lane's own business and are left out.
func Events(j *journal.Journal, project string, since, until time.Time) ([]Event, error) {
	items, err := j.Items(project)
	if err != nil {
		return nil, err
	}
	var out []Event
	for _, item := range items {
		entries, err := j.Read(project, item)
		if err != nil {
			return nil, err
		}
		pr := 0
		for _, e := range entries {
			if n := intField(e, "pr"); n > 0 {
				pr = n // the lane's pull request, as far as this entry knows
			}
			if !e.Time.After(since) || e.Time.After(until) {
				continue
			}
			ev, ok := eventOf(e, pr)
			if !ok {
				continue
			}
			ev.Item = item
			out = append(out, ev)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Time.Before(out[b].Time) })
	return out, nil
}

func eventOf(e journal.Entry, pr int) (Event, bool) {
	ev := Event{Time: e.Time, PR: pr}
	switch e.Kind {
	case lanerec.KindClaim:
		ev.Kind = Claimed
		if e.Fields["mode"] == lanerec.ModeOperator {
			ev.Detail = "operator-run"
		}
	case lanerec.KindReview:
		ev.Kind = InReview
	case lanerec.KindClose:
		ev.Kind = Closed
		if forced, _ := e.Fields["forced"].(bool); forced {
			ev.Detail = "forced"
		}
	case lanerec.KindNeedsYou:
		ev.Kind = NeedsYou
		ev.Detail = firstText(e, "reason", "kind")
	case lanerec.KindFailure:
		ev.Kind = Failed
		ev.Detail = firstText(e, "reason", "kind")
	case lanerec.KindClaimAborted:
		ev.Kind = Failed
		ev.Detail = "claim taken back: " + firstText(e, "reason", "error")
	case lanerec.KindPushFailed:
		ev.Kind = Failed
		ev.Detail = "push: " + firstText(e, "error")
	case lanerec.KindPrePRFailed:
		ev.Kind = Failed
		ev.Detail = "pre_pr: " + firstText(e, "reason")
	case lanerec.KindRebaseFailed:
		ev.Kind = Failed
		ev.Detail = "rebase: " + firstText(e, "reason")
	case lanerec.KindAutoMergeFailed:
		ev.Kind = Failed
		ev.Detail = "automerge: " + firstText(e, "error", "reason")
	default:
		return Event{}, false
	}
	return ev, true
}

func firstText(e journal.Entry, keys ...string) string {
	for _, k := range keys {
		if s, _ := e.Fields[k].(string); s != "" {
			return s
		}
	}
	return ""
}

func intField(e journal.Entry, key string) int {
	switch v := e.Fields[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}
