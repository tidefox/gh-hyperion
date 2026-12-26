package view

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
)

// The project's `hyp foreman run`: whether its lock is held, what it was started with and
// what its log says. It is read as `hyp foreman show` reads it.

// What ForemanRun.State says. It is empty when the lock could not be read.
const (
	ForemanRunning = "running"
	ForemanStopped = "stopped"
	ForemanEnded   = "ended_without_stop"
)

// The log is read from its end: at most this much of it, and this many lines of that.
const (
	foremanLogBytes = 64 << 10
	foremanLogLines = 200
)

// ForemanRun is the running foreman, or the last one.
type ForemanRun struct {
	State string `json:"state,omitempty"`
	// Since is when a running foreman started, when a stopped one was stopped, and when one
	// that ended without a stop had started: nothing says when it ended. Zero if none ever ran.
	Since    time.Time `json:"since,omitzero"`
	PID      int       `json:"pid,omitempty"`   // while it runs
	Model    string    `json:"model,omitempty"` // "" is the harness's default
	Effort   string    `json:"effort,omitempty"`
	MaxLanes int       `json:"max_lanes,omitempty"` // the lane width when it started
	// Log is the last lines of foreman.log, oldest first.
	Log []string `json:"log,omitempty"`
	// NoClaim is the last line of Log that says why nothing was claimed; nil if none does.
	NoClaim *NoClaim `json:"no_claim,omitempty"`
}

// NoClaim is why the foreman claimed nothing, as it logged it.
type NoClaim struct {
	Time   time.Time `json:"time,omitzero"`
	Reason string    `json:"reason"`
}

// What a log line starts with when it says nothing was claimed (internal/foreman, claiming.go).
var noClaimPrefixes = []string{"nothing claimed: ", "not claiming: ", "not claiming yet: ", "claim failed: "}

func (b builder) foremanRun(v *View) ForemanRun {
	var r ForemanRun
	info, held, err := foreman.ReadRun(b.jr, b.o.Project)
	if err != nil {
		b.problem(v, "foreman run lock: %v", err)
		return r
	}
	r.State, r.Since = ForemanStopped, info.Stopped
	r.Model, r.Effort, r.MaxLanes = info.Model, info.Effort, info.MaxLanes
	switch {
	case held:
		r.State, r.PID, r.Since = ForemanRunning, info.PID, info.Since
	case info.Stopped.IsZero() && !info.Since.IsZero():
		r.State, r.Since = ForemanEnded, info.Since
	}
	r.Log, err = tailLines(filepath.Join(b.jr.Root, b.o.Project, "foreman.log"))
	if err != nil {
		b.problem(v, "foreman log: %v", err)
	}
	r.NoClaim = lastNoClaim(r.Log)
	return r
}

// tailLines is the last lines of the file at path; none when there is no file.
func tailLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	from := max(0, st.Size()-foremanLogBytes)
	b, err := io.ReadAll(io.NewSectionReader(f, from, foremanLogBytes))
	if err != nil {
		return nil, err
	}
	s := strings.TrimRight(string(b), "\n")
	if from > 0 {
		_, s, _ = strings.Cut(s, "\n") // the first line is cut short
	}
	if s == "" {
		return nil, nil
	}
	lines := strings.Split(s, "\n")
	return lines[max(0, len(lines)-foremanLogLines):], nil
}

// lastNoClaim is the newest reason in lines since the latest run started: an earlier run's
// says nothing about this one.
func lastNoClaim(lines []string) *NoClaim {
	for i := len(lines) - 1; i >= 0; i-- {
		stamp, msg, ok := strings.Cut(lines[i], " foreman: ")
		if !ok {
			continue
		}
		at, _ := time.Parse(time.RFC3339, stamp)
		for _, p := range noClaimPrefixes {
			if strings.HasPrefix(msg, p) {
				return &NoClaim{Time: at, Reason: msg}
			}
		}
		// What held the claims before this line holds them no more.
		if strings.HasSuffix(msg, "claiming resumed") {
			return nil
		}
		// The start line says what already held the claims then; it is not logged again.
		if strings.HasPrefix(msg, "started: ") {
			return nil
		}
	}
	return nil
}
