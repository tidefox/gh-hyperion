//go:build unix

package foreman

import (
	"strconv"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// A headless turn's rejected stream parks the lane, and the foreman resumes it after the
// reset, or at once when the reset had passed before it looked. The pane still shows the
// limit's banner, which must not park the lane again.
func TestHeadlessRejectedStreamParksAndResumes(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute)
	for name, reset := range map[string]time.Time{"reset ahead": now.Add(3 * time.Hour), "reset just passed": now.Add(-time.Minute)} {
		t.Run(name, func(t *testing.T) {
			event := `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":` + strconv.FormatInt(reset.Unix(), 10) + `,"rateLimitType":"five_hour"}}`
			message := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"You've hit your 5-hour limit · resets ` + reset.Format("3:04pm") + ` (UTC)"}]},"error":"rate_limit"}`
			h := newHeadlessLane(t, "cat <<'END'\n"+event+"\n"+message+"\nEND\nexit 1")
			h.record(lanerec.KindClaim, nil)
			_, pane := h.turn("")
			entries, err := h.jr.Read(h.rec.Project, h.rec.Item)
			if err != nil {
				t.Fatal(err)
			}
			p, ok := ActivePark(entries)
			if !ok || !p.ResetAt.Equal(reset) {
				t.Fatalf("ActivePark = %+v %t, want reset %s", p, ok, reset)
			}
			for _, e := range entries {
				if e.Kind == lanerec.KindFailure || e.Kind == lanerec.KindWake {
					t.Fatalf("journaled %s: %+v", e.Kind, e.Fields)
				}
			}
			facts := func(es []journal.Entry, at time.Time) Facts {
				return claudeFacts(func(f *Facts) {
					f.Pane, f.Entries, f.Now = PaneExited, es, at
					f.Screen, f.ScreenHash = pane, HashScreen(pane)
				})
			}
			at := now.Add(time.Minute)
			if reset.After(at) {
				if s := Plan(facts(entries, at)); s.Action != ActNone {
					t.Fatalf("before the reset: %s (%s)", s.Action, s.Reason)
				}
				at = reset.Add(time.Minute)
			}
			s := Plan(facts(entries, at))
			if s.Action != ActResume || s.Kind != "" || s.Ops[0].Op != "reopen" || s.Ops[0].Fresh {
				t.Fatalf("step = %s (%s) %q", s.Action, s.Reason, ops(s))
			}
			if _, err := RecordResume(h.jr, h.rec.Project, h.rec.Item, p.Pool, p.ResetAt); err != nil {
				t.Fatal(err)
			}
			if entries, err = h.jr.Read(h.rec.Project, h.rec.Item); err != nil {
				t.Fatal(err)
			}
			if s := Plan(facts(entries, at)); s.Action == ActPark {
				t.Fatalf("the old banner parks again: %s\n%s", s.Reason, pane)
			}
		})
	}
}

func TestDetectLimitWindowWording(t *testing.T) {
	now := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	for _, line := range []string{
		"You've hit your 5-hour limit · resets 12:30am (UTC)",
		"You've hit your weekly limit · resets Dec 21, 9am (UTC)",
		"You've hit your session limit · resets 5pm (UTC)",
		"You've hit your Opus weekly limit · resets 5pm (UTC)",
	} {
		if _, ok := DetectLimit("claude", line+"\n", now); !ok {
			t.Errorf("not matched: %s", line)
		}
	}
}
