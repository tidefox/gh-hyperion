package foreman

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

func readParkFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "park", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDetectLimitFixtures(t *testing.T) {
	now := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		fixture     string
		harness     string
		now         time.Time
		wantOK      bool
		wantHarness string
		wantReset   time.Time
	}{
		{
			name:        "claude session limit same day",
			fixture:     "claude-session-limit.txt",
			harness:     "claude",
			now:         now,
			wantOK:      true,
			wantHarness: "claude",
			wantReset:   time.Date(2026, 12, 17, 17, 0, 0, 0, time.UTC),
		},
		{
			name:        "claude session limit rolls to next day past clock time",
			fixture:     "claude-session-limit.txt",
			harness:     "claude",
			now:         time.Date(2026, 12, 17, 18, 0, 0, 0, time.UTC),
			wantOK:      true,
			wantHarness: "claude",
			wantReset:   time.Date(2026, 12, 18, 17, 0, 0, 0, time.UTC),
		},
		{
			name:        "claude weekly limit with date and IANA zone",
			fixture:     "claude-weekly-limit.txt",
			harness:     "claude",
			now:         now,
			wantOK:      true,
			wantHarness: "claude",
			wantReset:   time.Date(2026, 12, 20, 22, 30, 0, 0, time.UTC), // EST = UTC-5
		},
		{
			name:        "claude legacy limit banner",
			fixture:     "claude-legacy-limit.txt",
			harness:     "claude",
			now:         now,
			wantOK:      true,
			wantHarness: "claude",
			wantReset:   time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC),
		},
		{
			name:        "agy capacity exhausted relative duration",
			fixture:     "agy-capacity-limit.txt",
			harness:     "agy",
			now:         now,
			wantOK:      true,
			wantHarness: "agy",
			wantReset:   now.Add(2*time.Hour + 15*time.Minute + 30*time.Second),
		},
		{
			name:        "agy individual quota two-line banner",
			fixture:     "agy-individual-quota.txt",
			harness:     "agy",
			now:         now,
			wantOK:      true,
			wantHarness: "agy",
			wantReset:   now.Add(1*time.Hour + 45*time.Minute),
		},
		{
			name:        "empty harness matches agy sample",
			fixture:     "agy-capacity-limit.txt",
			harness:     "",
			now:         now,
			wantOK:      true,
			wantHarness: "agy",
			wantReset:   now.Add(2*time.Hour + 15*time.Minute + 30*time.Second),
		},
		{
			name:    "claude fixture ignored for agy harness",
			fixture: "claude-session-limit.txt",
			harness: "agy",
			now:     now,
			wantOK:  false,
		},
		{
			name:    "agy fixture ignored for claude harness",
			fixture: "agy-capacity-limit.txt",
			harness: "claude",
			now:     now,
			wantOK:  false,
		},
		{
			name:    "normal working pane quoting a limit fixture does not match",
			fixture: "normal-working.txt",
			harness: "",
			now:     now,
			wantOK:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			text := readParkFixture(t, tc.fixture)
			got, ok := DetectLimit(tc.harness, text, tc.now)
			if ok != tc.wantOK {
				t.Fatalf("DetectLimit(%q) ok = %v, want %v (got %+v)", tc.harness, ok, tc.wantOK, got)
			}
			if !ok {
				return
			}
			if got.Harness != tc.wantHarness {
				t.Errorf("harness = %q, want %q", got.Harness, tc.wantHarness)
			}
			if !got.ResetAt.Equal(tc.wantReset) {
				t.Errorf("reset_at = %s, want %s", got.ResetAt.Format(time.RFC3339), tc.wantReset.Format(time.RFC3339))
			}
			if got.Reason == "" {
				t.Error("expected non-empty reason")
			}
		})
	}
}

func TestDetectLimitEdgeCases(t *testing.T) {
	now := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)

	t.Run("ignores banner above resume prompt", func(t *testing.T) {
		screen := readParkFixture(t, "claude-session-limit.txt") + "\n> " + ResumeText() + "\nContinuing tests...\n"
		if hit, ok := DetectLimit("claude", screen, now); ok {
			t.Fatalf("expected banner above ResumePrefix to be ignored, got %+v", hit)
		}
	})

	t.Run("detects second limit hit below resume prompt", func(t *testing.T) {
		screen := readParkFixture(t, "claude-session-limit.txt") + "\n> " + ResumeText() + "\nWorking...\nYou've hit your limit · resets 9pm (UTC)\n"
		hit, ok := DetectLimit("claude", screen, now)
		if !ok {
			t.Fatal("expected second limit hit below resume prompt to match")
		}
		want := time.Date(2026, 12, 17, 21, 0, 0, 0, time.UTC)
		if !hit.ResetAt.Equal(want) {
			t.Fatalf("reset_at = %s, want %s", hit.ResetAt.Format(time.RFC3339), want.Format(time.RFC3339))
		}
	})

	t.Run("ignores explicit date already in the past", func(t *testing.T) {
		screen := "You've hit your limit · resets Dec 17, 1pm (UTC)\n"
		if hit, ok := DetectLimit("claude", screen, now); ok {
			t.Fatalf("expected past explicit reset to be ignored, got %+v", hit)
		}
	})

	t.Run("rolls December to January across year boundary", func(t *testing.T) {
		dec30 := time.Date(2026, 12, 30, 14, 0, 0, 0, time.UTC)
		screen := "You've hit your limit · resets Jan 2, 9am (UTC)\n"
		hit, ok := DetectLimit("claude", screen, dec30)
		if !ok {
			t.Fatal("expected year-boundary reset to match")
		}
		want := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
		if !hit.ResetAt.Equal(want) {
			t.Fatalf("reset_at = %s, want %s", hit.ResetAt.Format(time.RFC3339), want.Format(time.RFC3339))
		}
	})
}

func TestParkIsNeverFailureKindAndWakeBudgetIgnoresPark(t *testing.T) {
	if err := ValidKind(lanerec.KindParked); err == nil {
		t.Fatal("ValidKind(parked) succeeded, want error")
	}
	if IsWakeable(lanerec.KindParked) {
		t.Fatal("IsWakeable(parked) = true, want false")
	}

	// Read the fixture journal with 1 ci_failed wake and 1 parked entry.
	root := t.TempDir()
	dst := filepath.Join(root, "acme-widgets")
	if err := os.MkdirAll(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := readParkFixture(t, "journal-parked.jsonl")
	if err := os.WriteFile(filepath.Join(dst, "PVTI_park1.jsonl"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	jr := &journal.Journal{Root: root, Now: time.Now}
	entries, err := jr.Read("acme-widgets", "PVTI_park1")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := Decide(entries, lanerec.KindParked); err == nil {
		t.Fatal("Decide(entries, parked) succeeded, want error")
	}
	d, err := Decide(entries, watch.KindCIFailed)
	if err != nil || d.Action != Wake || d.Wakes != 1 {
		t.Fatalf("Decide(ci_failed) = %+v, err=%v; want wake with 1 wake used", d, err)
	}
	dChoked, err := Decide(entries, KindChoked)
	if err != nil || dChoked.Action != Wake || dChoked.Wakes != 0 {
		t.Fatalf("Decide(choked) = %+v, err=%v; want wake with 0 wakes used", dChoked, err)
	}

	// ActivePark reads the fixture journal accurately.
	p, ok := ActivePark(entries)
	if !ok {
		t.Fatal("ActivePark = false, want true")
	}
	wantReset := time.Date(2026, 12, 17, 17, 0, 0, 0, time.UTC)
	if p.Pool != "claude" || p.Harness != "claude" || !p.ResetAt.Equal(wantReset) {
		t.Fatalf("ActivePark = %+v, want pool=claude reset=%s", p, wantReset.Format(time.RFC3339))
	}
}

func TestPlanParkWaitResumeLifecycle(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	resetAt := time.Date(2026, 12, 17, 17, 0, 0, 0, time.UTC)
	screen := readParkFixture(t, "claude-session-limit.txt")
	screenHash := HashScreen(screen)

	baseFacts := func(entries []journal.Entry, now time.Time) Facts {
		return Facts{
			Item:       board.Item{ID: "PVTI_park", Repo: "acme/widgets", Number: 42, Status: board.InProgress, Lane: "1"},
			Local:      true,
			Dir:        "/repo",
			Worktree:   "/repo-wt",
			Branch:     "feat/widget",
			Entries:    entries,
			Pane:       PaneAlive,
			Harness:    "claude",
			Pool:       "claude",
			Screen:     screen,
			ScreenHash: screenHash,
			Choke:      Choke{State: StateChoked, Reason: "no heartbeat for 12m"},
			Now:        now,
		}
	}

	claim := []journal.Entry{
		{Time: t0.Add(-30 * time.Minute), Kind: lanerec.KindClaim, Fields: map[string]any{"harness": "claude"}},
	}

	// 1. Limit message in pane: parks instead of treating as choked, spends no wake, posts nothing.
	step := Plan(baseFacts(claim, t0))
	if step.Action != ActPark || step.Kind != "" || step.Record != nil {
		t.Fatalf("park step = %+v, want action=park kind=\"\" record=nil", step)
	}
	if step.Park == nil || step.Park.Pool != "claude" || !step.Park.ResetAt.Equal(resetAt) {
		t.Fatalf("step.Park = %+v, want pool=claude reset=%s", step.Park, resetAt)
	}
	if len(step.Ops) != 1 || step.Ops[0].Op != "hyp" || len(step.Ops[0].Argv) < 2 || step.Ops[0].Argv[0] != "lane" || step.Ops[0].Argv[1] != "park" {
		t.Fatalf("park ops = %+v, want single hyp lane park op", step.Ops)
	}
	for _, op := range step.Ops {
		if op.Op == "hyp" && len(op.Argv) > 0 && (op.Argv[0] == "wake-decision" || op.Argv[0] == "needs-you") {
			t.Fatalf("park must never wake or post needs-you: %+v", step.Ops)
		}
	}

	// Also parks when the harness printed the limit message and exited.
	exited := baseFacts(claim, t0)
	exited.Pane = PaneExited
	if s := Plan(exited); s.Action != ActPark {
		t.Fatalf("exited pane with limit banner: action = %q, want park", s.Action)
	}

	// 2. After journaling parked, ticks before reset do nothing (even with choked/exited/red PR).
	parkedEntries := append(append([]journal.Entry{}, claim...), journal.Entry{
		Time: t0,
		Kind: lanerec.KindParked,
		Fields: map[string]any{
			"pool":        "claude",
			"harness":     "claude",
			"reset_at":    resetAt.Format(time.RFC3339),
			"reason":      step.Park.Reason,
			"screen_hash": screenHash,
		},
	})
	waiting := baseFacts(parkedEntries, t0.Add(time.Hour))
	waiting.Pane = PaneExited
	waiting.PR = &watch.Verdict{PR: 7, Verdict: watch.Red, Kind: watch.KindCIFailed, Reason: "tests red"}
	if s := Plan(waiting); s.Action != ActNone || len(s.Ops) != 0 || !strings.Contains(s.Reason, "parked until") {
		t.Fatalf("while parked before reset: got %+v, want action=none waiting for reset", s)
	}

	// A merged PR still closes a parked lane immediately.
	merged := baseFacts(parkedEntries, t0.Add(time.Hour))
	merged.PR = &watch.Verdict{PR: 7, Verdict: watch.Merged, Reason: "merged"}
	if s := Plan(merged); s.Action != ActClose {
		t.Fatalf("merged PR while parked: got %+v, want close", s)
	}

	// 3. At/after reset with alive pane: resumes with send + enter + hyp lane resume, spending no wake.
	atReset := baseFacts(parkedEntries, resetAt)
	sResume := Plan(atReset)
	if sResume.Action != ActResume || sResume.Kind != "" {
		t.Fatalf("resume alive step = %+v, want action=resume kind=\"\"", sResume)
	}
	if got := parkOpSummary(sResume.Ops); got != "send key:enter hyp:lane:resume" {
		t.Fatalf("resume alive ops = %q, want %q", got, "send key:enter hyp:lane:resume")
	}

	// 4. At/after reset with exited pane: resumes with reopen + hyp lane resume.
	atResetExited := baseFacts(parkedEntries, resetAt.Add(time.Minute))
	atResetExited.Pane = PaneExited
	sReopen := Plan(atResetExited)
	if sReopen.Action != ActResume {
		t.Fatalf("resume exited step = %+v, want action=resume", sReopen)
	}
	if got := parkOpSummary(sReopen.Ops); got != "reopen hyp:lane:resume" {
		t.Fatalf("resume exited ops = %q, want %q", got, "reopen hyp:lane:resume")
	}

	// 5. After journaling resumed: the unchanged screen does not immediately re-park, and
	// choke.Detect uses resumed as the fresh baseline so the lane reads as working.
	resumedEntries := append(append([]journal.Entry{}, parkedEntries...), journal.Entry{
		Time:   resetAt,
		Kind:   lanerec.KindResumed,
		Fields: map[string]any{"pool": "claude", "reset_at": resetAt.Format(time.RFC3339)},
	})
	afterResume := baseFacts(resumedEntries, resetAt.Add(time.Minute))
	afterResume.Choke = Detect(ChokeInput{
		Beat:    &hook.Beat{Event: "PostToolUse", Time: t0.Add(-5 * time.Minute)},
		Entries: resumedEntries,
		Screen:  Screen{Hash: screenHash, Since: t0, Seen: resetAt.Add(time.Minute)},
		Now:     resetAt.Add(time.Minute),
	})
	if afterResume.Choke.State != StateWorking {
		t.Fatalf("choke state right after resume = %+v, want working", afterResume.Choke)
	}
	if s := Plan(afterResume); s.Action != ActNone {
		t.Fatalf("plan right after resume with unchanged screen = %+v, want none", s)
	}

	// Detect reports StateParked while actively parked.
	if got := Detect(ChokeInput{Entries: parkedEntries, Now: t0.Add(time.Hour)}); got.State != StateParked {
		t.Fatalf("Detect while parked = %+v, want state=%q", got, StateParked)
	}
}

func TestRecordParkResumeAndPoolWait(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	resetAt := time.Date(2026, 12, 17, 17, 0, 0, 0, time.UTC)
	now := t0
	jr := &journal.Journal{Root: t.TempDir(), Now: func() time.Time { return now }}

	if _, err := jr.Append("proj-a", "PVTI_1", lanerec.KindClaim, map[string]any{"harness": "claude"}); err != nil {
		t.Fatal(err)
	}
	// RecordPark writes once and is idempotent for the same reset.
	recorded, err := RecordPark(jr, "proj-a", "PVTI_1", Park{
		Pool:       "claude",
		Harness:    "claude",
		ResetAt:    resetAt,
		Reason:     "You've hit your limit · resets 5pm (UTC)",
		ScreenHash: "h1",
	})
	if err != nil || !recorded {
		t.Fatalf("first RecordPark = (%v, %v), want (true, nil)", recorded, err)
	}
	recorded, err = RecordPark(jr, "proj-a", "PVTI_1", Park{
		Pool:    "claude",
		Harness: "claude",
		ResetAt: resetAt,
	})
	if err != nil || recorded {
		t.Fatalf("duplicate RecordPark = (%v, %v), want (false, nil)", recorded, err)
	}

	// Claims on pool claude wait before reset; pool agy is unaffected.
	p, parked, err := PoolParked(jr, "claude", t0.Add(time.Hour))
	if err != nil || !parked || !p.ResetAt.Equal(resetAt) {
		t.Fatalf("PoolParked(claude, before reset) = (%+v, %v, %v), want parked until %s", p, parked, err, resetAt)
	}
	if _, other, err := PoolParked(jr, "agy", t0.Add(time.Hour)); err != nil || other {
		t.Fatalf("PoolParked(agy) = (%v, %v), want (false, nil)", other, err)
	}

	// Another lane in another project with a later reset extends the pool wait.
	laterReset := resetAt.Add(2 * time.Hour)
	if _, err := jr.Append("proj-b", "PVTI_2", lanerec.KindClaim, map[string]any{"harness": "claude"}); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordPark(jr, "proj-b", "PVTI_2", Park{Pool: "claude", Harness: "claude", ResetAt: laterReset}); err != nil {
		t.Fatal(err)
	}
	// Even if proj-b's lane is closed, the provider quota still waits until laterReset.
	if _, err := jr.Append("proj-b", "PVTI_2", lanerec.KindClose, nil); err != nil {
		t.Fatal(err)
	}
	p, parked, err = PoolParked(jr, "claude", resetAt.Add(30*time.Minute))
	if err != nil || !parked || !p.ResetAt.Equal(laterReset) {
		t.Fatalf("PoolParked(claude, between resets) = (%+v, %v, %v), want %s", p, parked, err, laterReset)
	}

	// Past all resets, claims on pool claude are unblocked.
	if _, parked, err := PoolParked(jr, "claude", laterReset); err != nil || parked {
		t.Fatalf("PoolParked(claude, at laterReset) = (%v, %v), want (false, nil)", parked, err)
	}

	// RecordResume writes once and is idempotent.
	now = resetAt
	recorded, err = RecordResume(jr, "proj-a", "PVTI_1", "claude", resetAt)
	if err != nil || !recorded {
		t.Fatalf("first RecordResume = (%v, %v), want (true, nil)", recorded, err)
	}
	recorded, err = RecordResume(jr, "proj-a", "PVTI_1", "claude", resetAt)
	if err != nil || recorded {
		t.Fatalf("duplicate RecordResume = (%v, %v), want (false, nil)", recorded, err)
	}

	// Verify journal contents: claim, parked, resumed — and 0 wake entries.
	entries, err := jr.Read("proj-a", "PVTI_1")
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range entries {
		kinds = append(kinds, e.Kind)
	}
	if strings.Join(kinds, ",") != "claim,parked,resumed" {
		t.Fatalf("journal kinds = %v, want [claim parked resumed]", kinds)
	}
}

func parkOpSummary(ops []Op) string {
	var out []string
	for _, o := range ops {
		switch o.Op {
		case "hyp":
			if len(o.Argv) >= 2 && (o.Argv[0] == "lane" || o.Argv[0] == "board") {
				out = append(out, "hyp:"+o.Argv[0]+":"+o.Argv[1])
			} else if len(o.Argv) >= 1 {
				out = append(out, "hyp:"+o.Argv[0])
			}
		case "key":
			out = append(out, "key:"+o.Key)
		default:
			out = append(out, o.Op)
		}
	}
	return strings.Join(out, " ")
}
