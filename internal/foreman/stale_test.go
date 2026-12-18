package foreman

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

func TestDetectStaleLanes(t *testing.T) {
	claim := entry(0, "claim")

	for _, tc := range []struct {
		name        string
		in          ChokeInput
		wantState   string
		wantReason  string
		wantSignAge int
	}{
		{
			name: "hookless lane with no beat and old screen sample is stale",
			in: ChokeInput{
				Screen: Screen{Hash: "h1", Since: at.Add(5 * time.Minute), Seen: at.Add(10 * time.Minute)},
				Now:    at.Add(35 * time.Minute),
			},
			wantState:   StateStale,
			wantReason:  "screen last seen 25m ago",
			wantSignAge: 25 * 60,
		},
		{
			name: "hookless lane with no beat and no screen past frozen window is stale",
			in: ChokeInput{
				Now: at.Add(24 * time.Hour),
			},
			wantState:   StateStale,
			wantReason:  "24h0m",
			wantSignAge: 24 * 3600,
		},
		{
			name: "lane whose pane is missing is stale immediately",
			in: ChokeInput{
				Pane: PaneMissing,
				Now:  at.Add(5 * time.Minute),
			},
			wantState:   StateStale,
			wantReason:  "pane missing",
			wantSignAge: 5 * 60,
		},
		{
			name: "lane whose pane exited is stale with age",
			in: ChokeInput{
				Pane:   PaneExited,
				Screen: Screen{Hash: "h1", Since: at.Add(2 * time.Minute), Seen: at.Add(3 * time.Minute)},
				Now:    at.Add(8 * time.Minute),
			},
			wantState:   StateStale,
			wantReason:  "pane exited",
			wantSignAge: 5 * 60,
		},
		{
			name: "lane with old beat and old screen sample is stale",
			in: ChokeInput{
				Beat:   beat(5, "PostToolUse"),
				Screen: Screen{Hash: "h1", Since: at.Add(8 * time.Minute), Seen: at.Add(8 * time.Minute)},
				Now:    at.Add(30 * time.Minute),
			},
			wantState:   StateStale,
			wantReason:  "22m",
			wantSignAge: 22 * 60,
		},
		{
			name: "lane with Stop beat stays turn-ended even when pane is missing",
			in: ChokeInput{
				Beat: beat(3, "Stop"),
				Pane: PaneMissing,
				Now:  at.Add(2 * time.Hour),
			},
			wantState: StateTurnEnded,
		},
		{
			name: "live lane with recent beat stays working even with old screen",
			in: ChokeInput{
				Beat:   beat(28, "PostToolUse"),
				Screen: Screen{Hash: "h1", Since: at.Add(5 * time.Minute), Seen: at.Add(5 * time.Minute)},
				Pane:   PaneAlive,
				Now:    at.Add(30 * time.Minute),
			},
			wantState: StateWorking,
		},
		{
			name: "hookless live lane with fresh changing screen stays working",
			in: ChokeInput{
				Screen: Screen{Hash: "h2", Since: at.Add(28 * time.Minute), Seen: at.Add(29 * time.Minute)},
				Pane:   PaneAlive,
				Now:    at.Add(30 * time.Minute),
			},
			wantState: StateWorking,
		},
		{
			name: "hookless lane with fresh frozen screen is choked not stale",
			in: ChokeInput{
				Screen: Screen{Hash: "h1", Since: at.Add(10 * time.Minute), Seen: at.Add(29 * time.Minute)},
				Pane:   PaneAlive,
				Now:    at.Add(30 * time.Minute),
			},
			wantState: StateChoked,
		},
		{
			name: "freshly claimed hookless lane inside frozen window with live pane stays working",
			in: ChokeInput{
				Pane: PaneAlive,
				Now:  at.Add(3 * time.Minute),
			},
			wantState: StateWorking,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.Entries = []journal.Entry{claim}
			got := Detect(tc.in)
			if got.State != tc.wantState {
				t.Fatalf("Detect() = %s (%s), want %s", got.State, got.Reason, tc.wantState)
			}
			if tc.wantReason != "" && !strings.Contains(got.Reason, tc.wantReason) {
				t.Errorf("reason = %q, want substring %q", got.Reason, tc.wantReason)
			}
			if tc.wantSignAge > 0 && got.LastSignAgeSecs != tc.wantSignAge {
				t.Errorf("LastSignAgeSecs = %d, want %d", got.LastSignAgeSecs, tc.wantSignAge)
			}
		})
	}
}

func TestDetectStaleIgnoresScreenFromPriorRun(t *testing.T) {
	// Screen observation from before the latest claim belongs to an older run.
	es := []journal.Entry{entry(0, "claim"), entry(10, "close"), entry(60, "claim")}
	oldScreen := Screen{Hash: "h1", Since: at.Add(5 * time.Minute), Seen: at.Add(8 * time.Minute)}

	// Right after the new claim: working.
	if got := Detect(ChokeInput{Entries: es, Screen: oldScreen, Now: at.Add(62 * time.Minute)}); got.State != StateWorking {
		t.Fatalf("new claim with old screen: got %+v, want working", got)
	}
	// Past the frozen window of the new claim: stale with age from the new claim (15m), not the old run.
	got := Detect(ChokeInput{Entries: es, Screen: oldScreen, Now: at.Add(75 * time.Minute)})
	if got.State != StateStale || got.LastSignAgeSecs != 15*60 {
		t.Fatalf("stale new claim: got %+v, want stale with age 900s", got)
	}
}

func TestDetectOperatorAndParkedIgnorePaneMissing(t *testing.T) {
	op := []journal.Entry{entry(0, "claim", "mode", "operator")}
	if got := Detect(ChokeInput{Entries: op, Pane: PaneMissing, Now: at.Add(24 * time.Hour)}); got.State != StateOperator {
		t.Fatalf("operator lane: got %+v, want operator", got)
	}
	parked := []journal.Entry{entry(0, "claim"), entry(5, "parked", "pool", "claude", "reset_at", at.Add(5*time.Hour).Format(time.RFC3339))}
	if got := Detect(ChokeInput{Entries: parked, Pane: PaneMissing, Now: at.Add(2 * time.Hour)}); got.State != StateParked {
		t.Fatalf("parked lane: got %+v, want parked", got)
	}
}

func TestReadScreenReadOnly(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "PVTI_x.choke")

	// Missing file returns zero screen and nil error, without creating the file.
	got, err := ReadScreen(p)
	if err != nil || got.Hash != "" {
		t.Fatalf("missing file: %+v, %v", got, err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("ReadScreen created %s", p)
	}

	// Observed screen is read back unchanged.
	want, err := ObserveScreen(p, "hash1", at.Add(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	got, err = ReadScreen(p)
	if err != nil || got.Hash != want.Hash || !got.Since.Equal(want.Since) || !got.Seen.Equal(want.Seen) {
		t.Fatalf("ReadScreen = %+v, %v; want %+v", got, err, want)
	}

	// Corrupt file returns zero screen without error.
	if err := os.WriteFile(p, []byte("not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadScreen(p); err != nil || got.Hash != "" {
		t.Fatalf("corrupt file: %+v, %v", got, err)
	}
}

func TestPlanTreatsStaleAsChokedNotTurnEnded(t *testing.T) {
	// A stale lane with unpushed commits must never fall through into turn-ended and push.
	s := Plan(facts(func(f *Facts) {
		f.Pushed = ""
		f.Ahead = 2
		f.Pane = PaneAlive
		f.Choke = Choke{State: StateStale, Reason: "no sign of life for 25m"}
	}))
	if s.Action != ActWake || s.Kind != KindChoked {
		t.Fatalf("stale lane in Plan: got %+v, want wake/choked", s)
	}
}
