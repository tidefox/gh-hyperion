package usage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"time"
)

// ClaudeSource is the Source of a reading taken from Claude Code's status line.
const ClaudeSource = "claude-statusline"

// ClaudeStreamSource is the Source of a reading taken from a headless turn's stream.
const ClaudeStreamSource = "claude-stream"

func init() {
	RegisterSource(Source{Name: ClaudeSource, Harness: "claude", Kind: SourcePush})
	RegisterSource(Source{Name: ClaudeStreamSource, Harness: "claude", Kind: SourcePush})
}

// maxStatusLine bounds what ParseClaude reads: the status line JSON is a few kilobytes.
const maxStatusLine = 1 << 20

// claudeLimit is one entry of the status line's rate_limits object: used_percentage runs from
// 0 to 100 and resets_at is Unix epoch seconds (https://code.claude.com/docs/en/statusline).
type claudeLimit struct {
	UsedPercentage *float64 `json:"used_percentage"`
	ResetsAt       *float64 `json:"resets_at"`
}

// ParseClaude reads the JSON Claude Code gives a status line command on standard input and
// returns the quota windows it carries, seen at now. The input has no rate_limits before a
// session's first response and on plans with no subscription quota, and Claude Code drops a
// window once its reset time has passed: each missing window is simply not returned, and
// input with none returns nothing and no error. A window that is present but has no
// percentage or reset time, or a nonsense one, is an error: half a reading is not a reading.
// The gateway's spend_limit is a different pool and is not read.
func ParseClaude(r io.Reader, now time.Time) (map[string]Window, error) {
	var in struct {
		RateLimits *struct {
			FiveHour *claudeLimit `json:"five_hour"`
			SevenDay *claudeLimit `json:"seven_day"`
		} `json:"rate_limits"`
	}
	if err := json.NewDecoder(io.LimitReader(r, maxStatusLine)).Decode(&in); err != nil {
		return nil, fmt.Errorf("status line JSON: %w", err)
	}
	out := map[string]Window{}
	if in.RateLimits == nil {
		return out, nil
	}
	for name, l := range map[string]*claudeLimit{"five_hour": in.RateLimits.FiveHour, "seven_day": in.RateLimits.SevenDay} {
		if l == nil {
			continue
		}
		w, err := l.window(now)
		if err != nil {
			return nil, fmt.Errorf("rate_limits.%s: %w", name, err)
		}
		out[name] = w
	}
	return out, nil
}

func (l *claudeLimit) window(now time.Time) (Window, error) {
	if l.UsedPercentage == nil || l.ResetsAt == nil {
		return Window{}, errors.New("needs used_percentage and resets_at")
	}
	pct, at := *l.UsedPercentage, *l.ResetsAt
	if math.IsNaN(pct) || pct < 0 || at <= 0 || math.IsNaN(at) || math.IsInf(at, 0) || at > 1<<40 {
		return Window{}, fmt.Errorf("used_percentage %v and resets_at %v are not a reading", pct, at)
	}
	// Over 100 is a full window, not a bigger one.
	return Window{Used: math.Min(pct, 100) / 100, ResetsAt: time.Unix(int64(at), 0).UTC(), SeenAt: now.UTC(), Source: ClaudeSource}, nil
}
