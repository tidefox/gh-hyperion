package foreman

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
)

func beat(min int, event string) *hook.Beat {
	return &hook.Beat{Time: at.Add(time.Duration(min) * time.Minute), Event: event}
}

func screen(sinceMin int) Screen {
	return Screen{Hash: "h", Since: at.Add(time.Duration(sinceMin) * time.Minute)}
}

func TestDetect(t *testing.T) {
	claim := entry(0, "claim")
	for _, tc := range []struct {
		name string
		in   ChokeInput
		want string
	}{
		{"fresh heartbeat", ChokeInput{Beat: beat(14, "PostToolUse"), Screen: screen(1), Now: at.Add(15 * time.Minute)}, StateWorking},
		{"heartbeat silent but the screen is changing", ChokeInput{Beat: beat(1, "PostToolUse"), Screen: screen(14), Now: at.Add(15 * time.Minute)}, StateWorking},
		{"screen still but the heartbeat is fresh", ChokeInput{Beat: beat(14, "PostToolUse"), Screen: screen(0), Now: at.Add(15 * time.Minute)}, StateWorking},
		{"both frozen past the window", ChokeInput{Beat: beat(1, "PostToolUse"), Screen: screen(2), Now: at.Add(15 * time.Minute)}, StateChoked},
		{"both frozen just inside the window", ChokeInput{Beat: beat(5, "PostToolUse"), Screen: screen(5), Now: at.Add(15*time.Minute - time.Second)}, StateWorking},
		{"frozen, with a custom window", ChokeInput{Beat: beat(1, "PostToolUse"), Screen: screen(1), Frozen: 3 * time.Minute, Now: at.Add(5 * time.Minute)}, StateChoked},
		{"turn ended", ChokeInput{Beat: beat(3, "Stop"), Screen: screen(3), Now: at.Add(4 * time.Minute)}, StateTurnEnded},
		{"a stopped turn is a stopped turn however long ago", ChokeInput{Beat: beat(3, "Stop"), Screen: screen(3), Now: at.Add(5 * time.Hour)}, StateTurnEnded},
		{"stop blocked: the agent goes on", ChokeInput{Beat: beat(3, "StopBlocked"), Screen: screen(3), Now: at.Add(4 * time.Minute)}, StateWorking},
		{"permission prompt", ChokeInput{Beat: &hook.Beat{Time: at.Add(2 * time.Minute), Event: "Notification", NotificationType: "permission_prompt"}, Screen: screen(2), Now: at.Add(2 * time.Minute)}, StatePermissionPrompt},
		{"another notification is not a prompt", ChokeInput{Beat: &hook.Beat{Time: at.Add(2 * time.Minute), Event: "Notification", NotificationType: "idle_prompt"}, Screen: screen(2), Now: at.Add(3 * time.Minute)}, StateWorking},
		{"an idle prompt is no sign of life", ChokeInput{Beat: &hook.Beat{Time: at.Add(9 * time.Minute), Event: "Notification", NotificationType: "idle_prompt"}, Screen: screen(1), Now: at.Add(12 * time.Minute)}, StateChoked},
		{"verify running", ChokeInput{Beat: beat(2, "verify_start"), TurnLimit: 32 * time.Minute, Screen: screen(2), Now: at.Add(20 * time.Minute)}, StateWorking},
		{"verify past its limit", ChokeInput{Beat: beat(2, "verify_start"), TurnLimit: 32 * time.Minute, Screen: screen(30), Now: at.Add(40 * time.Minute)}, StateChoked},
		{"no heartbeat ever, screen frozen since the claim", ChokeInput{Screen: screen(0), Now: at.Add(12 * time.Minute)}, StateChoked},
		{"no heartbeat ever, screen moving", ChokeInput{Screen: screen(11), Now: at.Add(12 * time.Minute)}, StateWorking},
		{"no heartbeat, no screen read, past frozen window", ChokeInput{Now: at.Add(12 * time.Minute)}, StateStale},
		{"prompt words on a still screen", ChokeInput{Beat: beat(1, "PostToolUse"), Screen: screen(1), Text: "Edit file\n Do you want to proceed?\n 1. Yes\n 2. No", Now: at.Add(2 * time.Minute)}, StatePermissionPrompt},
		{"prompt words on a screen that just changed", ChokeInput{Beat: beat(1, "PostToolUse"), Screen: Screen{Hash: "h", Since: at.Add(2*time.Minute - 5*time.Second)}, Text: "Do you want to proceed?", Now: at.Add(2 * time.Minute)}, StateWorking},
		{"prompt words far up the screen", ChokeInput{Beat: beat(1, "PostToolUse"), Screen: screen(1), Text: "Do you want to proceed?\n" + "x\n" + "x\nx\nx\nx\nx\nx\nx\nx\nx\nx\nx\n", Now: at.Add(2 * time.Minute)}, StateWorking},
		{"hookless idle prompt, still, clean worktree", ChokeInput{Screen: screen(1), Text: "Done.\n> \n  ? for shortcuts   auto\n\n", IdleMarker: "? for shortcuts", CleanWorktree: true, Now: at.Add(2 * time.Minute)}, StateTurnEnded},
		{"hookless idle prompt stays turn-ended past frozen window", ChokeInput{Screen: screen(1), Text: "Done.\n? for shortcuts\n", IdleMarker: "? for shortcuts", CleanWorktree: true, Now: at.Add(5 * time.Hour)}, StateTurnEnded},
		{"hookless idle prompt on a screen that just changed", ChokeInput{Screen: Screen{Hash: "h", Since: at.Add(2*time.Minute - 5*time.Second)}, Text: "Done.\n? for shortcuts\n", IdleMarker: "? for shortcuts", CleanWorktree: true, Now: at.Add(2 * time.Minute)}, StateWorking},
		{"hookless idle prompt with dirty worktree is still working inside window", ChokeInput{Screen: screen(1), Text: "Done.\n? for shortcuts\n", IdleMarker: "? for shortcuts", CleanWorktree: false, Now: at.Add(2 * time.Minute)}, StateWorking},
		{"hookless idle prompt with dirty worktree is choked past window", ChokeInput{Screen: screen(1), Text: "Done.\n? for shortcuts\n", IdleMarker: "? for shortcuts", CleanWorktree: false, Now: at.Add(15 * time.Minute)}, StateChoked},
		{"hookless pane still but not at idle prompt is choked", ChokeInput{Screen: screen(1), Text: "Working...\nesc to cancel\n", IdleMarker: "? for shortcuts", CleanWorktree: true, Now: at.Add(15 * time.Minute)}, StateChoked},
		{"hookless idle marker above bottom line does not count", ChokeInput{Screen: screen(1), Text: "printed ? for shortcuts\nstill working\nesc to cancel\n", IdleMarker: "? for shortcuts", CleanWorktree: true, Now: at.Add(15 * time.Minute)}, StateChoked},
		{"harness with Stop hook ignores idle prompt", ChokeInput{Screen: screen(1), Text: "Done.\n? for shortcuts\n", IdleMarker: "", CleanWorktree: true, Now: at.Add(15 * time.Minute)}, StateChoked},
		{"permission prompt wins over idle prompt footer", ChokeInput{Screen: screen(1), Text: "Do you want to proceed?\n? for shortcuts\n", IdleMarker: "? for shortcuts", CleanWorktree: true, Now: at.Add(2 * time.Minute)}, StatePermissionPrompt},
	} {
		tc.in.Entries = []journal.Entry{claim}
		if got := Detect(tc.in); got.State != tc.want {
			t.Errorf("%s: %s (%s), want %s", tc.name, got.State, got.Reason, tc.want)
		}
	}
}

// A Stop the foreman has answered with a wake is not a turn that just ended.
func TestDetectIgnoresWhatAWakeAnswered(t *testing.T) {
	es := []journal.Entry{entry(0, "claim"), entry(10, "wake", "failure_kind", "ci_failed")}
	stop := beat(8, "Stop")
	in := ChokeInput{Beat: stop, Entries: es, Screen: screen(10), Now: at.Add(11 * time.Minute)}
	got := Detect(in)
	if got.State != StateWorking || got.BeatEvent != "" || got.BeatAgeSecs != 60 {
		t.Fatalf("after the wake: %+v", got)
	}
	// The wake is the last sign of life: if nothing follows it, the lane is choked in time.
	in.Now = at.Add(25 * time.Minute)
	in.Screen = screen(10)
	if got := Detect(in); got.State != StateChoked {
		t.Fatalf("a wake nobody answered: %+v", got)
	}
	// A new Stop after the wake is a new turn end.
	in.Beat = beat(20, "Stop")
	if got := Detect(in); got.State != StateTurnEnded {
		t.Fatalf("a new stop: %+v", got)
	}
	// The same for a claim: a Stop from the lane's earlier run says nothing about this one.
	in = ChokeInput{Beat: beat(1, "Stop"), Entries: []journal.Entry{entry(5, "claim")}, Screen: screen(5), Now: at.Add(6 * time.Minute)}
	if got := Detect(in); got.State != StateWorking {
		t.Fatalf("a stop before the claim: %+v", got)
	}
}

func TestDetectReportsTheFailedTurn(t *testing.T) {
	b := beat(3, "Stop")
	b.Failed = true
	got := Detect(ChokeInput{Beat: b, Entries: []journal.Entry{entry(0, "claim")}, Now: at.Add(4 * time.Minute)})
	if got.State != StateTurnEnded || !got.TurnFailed {
		t.Fatalf("%+v", got)
	}
}

func TestDetectIdlePromptRespectsWakeAndClaim(t *testing.T) {
	es := []journal.Entry{entry(0, "claim"), entry(10, "wake", "failure_kind", "ci_failed")}
	in := ChokeInput{
		Entries:       es,
		Screen:        screen(5), // unchanged since before the wake
		Text:          "Done.\n? for shortcuts\n",
		IdleMarker:    "? for shortcuts",
		CleanWorktree: true,
		Now:           at.Add(11 * time.Minute),
	}
	if got := Detect(in); got.State != StateWorking {
		t.Fatalf("idle prompt from before the wake: %+v, want working", got)
	}
	// If the harness never responds to the wake, it becomes choked past the window.
	in.Now = at.Add(25 * time.Minute)
	if got := Detect(in); got.State != StateChoked {
		t.Fatalf("unanswered wake on idle screen: %+v, want choked", got)
	}
	// Once the screen changes after the wake and settles at the idle prompt, the new turn ended.
	in.Screen = screen(20)
	if got := Detect(in); got.State != StateTurnEnded {
		t.Fatalf("new idle screen after wake: %+v, want turn-ended", got)
	}
	// Without any claim in the journal, an idle screen does not count as turn-ended.
	in.Entries = nil
	if got := Detect(in); got.State != StateWorking {
		t.Fatalf("no claim in journal: %+v, want working", got)
	}
}

func TestObserveScreen(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.choke")
	a, err := ObserveScreen(p, "h1", at)
	if err != nil || !a.Since.Equal(at) {
		t.Fatalf("first: %+v, %v", a, err)
	}
	b, _ := ObserveScreen(p, "h1", at.Add(5*time.Minute))
	if !b.Since.Equal(at) || !b.Seen.Equal(at.Add(5*time.Minute)) {
		t.Fatalf("same screen keeps its start: %+v", b)
	}
	c, _ := ObserveScreen(p, "h2", at.Add(6*time.Minute))
	if !c.Since.Equal(at.Add(6 * time.Minute)) {
		t.Fatalf("a changed screen starts again: %+v", c)
	}
	// Going back to an earlier screen is a change too.
	d, _ := ObserveScreen(p, "h1", at.Add(7*time.Minute))
	if !d.Since.Equal(at.Add(7 * time.Minute)) {
		t.Fatalf("%+v", d)
	}
	// A damaged file is replaced, not trusted.
	os.WriteFile(p, []byte("junk"), 0o600)
	if e, err := ObserveScreen(p, "h1", at.Add(8*time.Minute)); err != nil || !e.Since.Equal(at.Add(8*time.Minute)) {
		t.Fatalf("damaged: %+v, %v", e, err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
	if _, err := ObserveScreen(p, "", at); err == nil {
		t.Error("an empty hash is not an observation")
	}
}

func TestHashScreen(t *testing.T) {
	if HashScreen("a  \nb\n\n\n") != HashScreen("a\nb") {
		t.Error("trailing blanks matter")
	}
	if HashScreen("a\nb") == HashScreen("a\nc") {
		t.Error("different text, same hash")
	}
}

func TestAtIdlePrompt(t *testing.T) {
	for _, tc := range []struct {
		name, text, marker string
		want               bool
	}{
		{"empty text", "", "? for shortcuts", false},
		{"blank lines only", "\n  \t\r\n", "? for shortcuts", false},
		{"empty marker", "? for shortcuts\n", "", false},
		{"exact bottom line", "done\n? for shortcuts\n", "? for shortcuts", true},
		{"trailing blank lines and status", "done\n  ? for shortcuts   auto · model  \r\n\n\n", "? for shortcuts", true},
		{"working footer", "done\nesc to cancel\n", "? for shortcuts", false},
		{"marker above bottom line", "diff: ? for shortcuts\nworking\nesc to cancel\n", "? for shortcuts", false},
	} {
		if got := AtIdlePrompt(tc.text, tc.marker); got != tc.want {
			t.Errorf("%s: AtIdlePrompt = %v, want %v", tc.name, got, tc.want)
		}
	}
}
