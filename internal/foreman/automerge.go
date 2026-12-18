package foreman

import (
	"strconv"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// AutoMergeAttempted reports whether the foreman has already tried to arm auto-merge for pull
// request pr in the lane's current run (whether it succeeded or failed). Trying once per PR
// keeps an arming failure from looping or blocking the lane.
func AutoMergeAttempted(entries []journal.Entry, pr int) bool {
	if pr <= 0 {
		return false
	}
	for _, e := range Run(entries) {
		if (e.Kind == lanerec.KindAutoMerge || e.Kind == lanerec.KindAutoMergeFailed) && entryPR(e) == pr {
			return true
		}
	}
	return false
}

// AutoMergeError returns the error from the latest failed auto-merge attempt for pull request
// pr in the lane's current run, or "" when auto-merge was armed after it or never failed.
func AutoMergeError(entries []journal.Entry, pr int) string {
	if pr <= 0 {
		return ""
	}
	run := Run(entries)
	for i := len(run) - 1; i >= 0; i-- {
		e := run[i]
		if entryPR(e) != pr {
			continue
		}
		switch e.Kind {
		case lanerec.KindAutoMerge:
			return ""
		case lanerec.KindAutoMergeFailed:
			if msg := str(e, "error"); msg != "" {
				return msg
			}
			if msg := str(e, "reason"); msg != "" {
				return msg
			}
			return "auto-merge failed"
		}
	}
	return ""
}

func entryPR(e journal.Entry) int {
	switch v := e.Fields["pr"].(type) {
	case float64:
		if v > 0 {
			return int(v)
		}
	case int:
		return v
	case string:
		n, _ := strconv.Atoi(v)
		return n
	}
	return 0
}
