package hook

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// Beat is a lane's last sign of life, written beside its journal as
// <item>.heartbeat. The foreman reads it, with a hash of the pane, to tell a lane that is
// working from one that has choked (docs/plan.md, "Agents never wait"). Only the latest is
// kept.
type Beat struct {
	Time             time.Time `json:"time"`
	Event            string    `json:"event"`                       // PostToolUse, Notification, verify_start, Stop, StopBlocked
	Session          string    `json:"session,omitempty"`           // the harness session
	Tool             string    `json:"tool,omitempty"`              // for PostToolUse
	NotificationType string    `json:"notification_type,omitempty"` // for Notification: permission_prompt needs a human
	Message          string    `json:"message,omitempty"`           // for Notification, cut short
	Failed           bool      `json:"failed,omitempty"`            // a Stop that ended as failed
}

// WriteBeat records b for the lane. The write is a rename, so a reader sees a whole beat or
// the last one, never half of one.
func WriteBeat(jr *journal.Journal, rec lanerec.Info, b Beat) error {
	p, err := jr.File(rec.Project, rec.Item, ".heartbeat")
	if err != nil {
		return err
	}
	if b.Time.IsZero() {
		b.Time = jr.Now()
	}
	b.Time = b.Time.UTC()
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".heartbeat-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil { // CreateTemp is 0600, which is what a heartbeat should be
		return err
	}
	return os.Rename(tmp.Name(), p)
}

// ReadBeat reads a lane's heartbeat. A lane that has not beaten yet is os.ErrNotExist.
func ReadBeat(jr *journal.Journal, project, item string) (Beat, error) {
	p, err := jr.File(project, item, ".heartbeat")
	if err != nil {
		return Beat{}, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return Beat{}, err
	}
	var b Beat
	if err := json.Unmarshal(data, &b); err != nil {
		return Beat{}, fmt.Errorf("%s: %w", p, err)
	}
	return b, nil
}

// IdlePrompt is the Notification a harness sends when it has sat at its prompt for a while.
const IdlePrompt = "idle_prompt"

// IsIdlePrompt says whether b is that notification: the lane waits, it does not work.
func (b Beat) IsIdlePrompt() bool {
	return b.Event == "Notification" && b.NotificationType == IdlePrompt
}

// Heartbeat records the sign of life a PostToolUse, Notification or other event is. An
// idle_prompt notification is none: it arrives after a turn has ended, and recording it would
// replace the Stop the foreman has yet to answer, with a beat that reads as work.
func Heartbeat(jr *journal.Journal, rec lanerec.Info, in Input) error {
	if in.Event == "Notification" && in.NotificationType == IdlePrompt {
		return nil
	}
	b := Beat{Event: in.Event, Session: in.SessionID, Tool: in.ToolName, NotificationType: in.NotificationType}
	if in.Message != "" {
		b.Message = clip(oneLine(in.Message), 200)
	}
	if b.Event == "" {
		b.Event = "unknown"
	}
	return WriteBeat(jr, rec, b)
}
