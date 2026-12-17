package foreman

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

var testRouteModels = adapter.Models{
	Route: true,
	Claude: adapter.ModelSet{
		Small:  "claude-haiku-4-5",
		Medium: "claude-sonnet-5-5",
		Large:  "claude-opus-5-5",
	},
	Agy: adapter.ModelSet{
		Small:  "gemini-4-flash",
		Medium: "gemini-4-neon-medium",
		Large:  "gemini-4-neon-high",
	},
}

func routedFacts(class, model string, mods ...func(*Facts)) Facts {
	f := facts(func(f *Facts) {
		f.Harness = "claude"
		f.Routed = true
		f.ModelClass = class
		f.Model = model
		f.Models = testRouteModels
		f.Entries = []journal.Entry{entry(0, "claim", "harness", "claude", "model", model, "model_class", class, "routed", true)}
	})
	for _, m := range mods {
		m(&f)
	}
	return f
}

func TestPlanRoutedEscalatesOnSecondRedCI(t *testing.T) {
	t.Run("first red CI wakes without escalating", func(t *testing.T) {
		f := routedFacts("small", "claude-haiku-4-5", func(f *Facts) {
			f.PR = verdict(watch.Red, watch.KindCIFailed)
		})
		s := Plan(f)
		if s.Action != ActWake || s.Kind != watch.KindCIFailed || s.Escalation != nil {
			t.Fatalf("1st red CI = %+v, want wake without escalation", s)
		}
	})

	t.Run("second red CI escalates small to medium", func(t *testing.T) {
		f := routedFacts("small", "claude-haiku-4-5", func(f *Facts) {
			f.Entries = append(f.Entries, entry(5, "wake", "failure_kind", watch.KindCIFailed))
			f.PR = verdict(watch.Red, watch.KindCIFailed)
		})
		s := Plan(f)
		if s.Action != ActEscalate || s.Kind != watch.KindCIFailed || s.Escalation == nil {
			t.Fatalf("2nd red CI = %+v, want escalate", s)
		}
		if s.Escalation.FromClass != "small" || s.Escalation.ToClass != "medium" || s.Escalation.ToModel != "claude-sonnet-5-5" {
			t.Fatalf("escalation = %+v, want small -> medium (claude-sonnet-5-5)", s.Escalation)
		}
		if s.Record == nil || s.Record.Kind != watch.KindCIFailed {
			t.Fatalf("expected failure Record for brief on CI escalation, got %+v", s.Record)
		}
		if got := ops(s); got != "close_pane hyp:lane hyp:brief reopen" {
			t.Fatalf("ops = %q, want %q", got, "close_pane hyp:lane hyp:brief reopen")
		}
		last := s.Ops[len(s.Ops)-1]
		if !last.Fresh {
			t.Errorf("reopen op Fresh = false, want true")
		}
	})

	t.Run("after escalating to medium, wake budget resets and 2nd red CI escalates to large", func(t *testing.T) {
		f := routedFacts("medium", "claude-sonnet-5-5", func(f *Facts) {
			f.Entries = append(f.Entries,
				entry(5, "wake", "failure_kind", watch.KindCIFailed),
				entry(10, lanerec.KindEscalate, "from_class", "small", "to_class", "medium", "to_model", "claude-sonnet-5-5", "failure_kind", watch.KindCIFailed),
			)
			f.PR = verdict(watch.Red, watch.KindCIFailed)
		})
		// 1st red CI on medium: wake (not escalate yet).
		s1 := Plan(f)
		if s1.Action != ActWake || s1.Escalation != nil {
			t.Fatalf("1st red CI on medium = %+v, want wake", s1)
		}
		// 2nd red CI on medium: escalate to large.
		f.Entries = append(f.Entries, entry(15, "wake", "failure_kind", watch.KindCIFailed))
		s2 := Plan(f)
		if s2.Action != ActEscalate || s2.Escalation == nil || s2.Escalation.ToClass != "large" || s2.Escalation.ToModel != "claude-opus-5-5" {
			t.Fatalf("2nd red CI on medium = %+v, want escalate to large", s2)
		}
	})

	t.Run("at large (top class), cannot escalate and goes to Needs you after wakes", func(t *testing.T) {
		f := routedFacts("large", "claude-opus-5-5", func(f *Facts) {
			f.Entries = append(f.Entries, entry(5, "wake", "failure_kind", watch.KindCIFailed))
			f.PR = verdict(watch.Red, watch.KindCIFailed)
		})
		// 2nd red CI on large still uses normal wake 2 of 2 since no higher class exists.
		s1 := Plan(f)
		if s1.Action != ActWake || s1.Escalation != nil {
			t.Fatalf("2nd red CI on large = %+v, want normal wake 2 of 2", s1)
		}
		// 3rd red CI on large goes to Needs you.
		f.Entries = append(f.Entries, entry(10, "wake", "failure_kind", watch.KindCIFailed))
		s2 := Plan(f)
		if s2.Action != ActNeedsYou || s2.Kind != watch.KindCIFailed {
			t.Fatalf("3rd red CI on large = %+v, want needs-you", s2)
		}
	})
}

func TestPlanRoutedEscalatesWhenOutOfChokeWakes(t *testing.T) {
	f := routedFacts("small", "claude-haiku-4-5", func(f *Facts) {
		f.Choke = Choke{State: StateChoked, Reason: "frozen"}
	})
	// 1st and 2nd chokes use normal choke wakes.
	if s := Plan(f); s.Action != ActWake || s.Kind != KindChoked {
		t.Fatalf("1st choke = %+v, want wake", s)
	}
	f.Entries = append(f.Entries, entry(5, "wake", "failure_kind", KindChoked))
	if s := Plan(f); s.Action != ActWake || s.Kind != KindChoked {
		t.Fatalf("2nd choke = %+v, want wake", s)
	}
	// Out of choke wakes -> escalates small -> medium!
	f.Entries = append(f.Entries, entry(10, "wake", "failure_kind", KindChoked))
	s := Plan(f)
	if s.Action != ActEscalate || s.Kind != KindChoked || s.Escalation == nil {
		t.Fatalf("out of choke wakes = %+v, want escalate", s)
	}
	if s.Escalation.FromClass != "small" || s.Escalation.ToClass != "medium" || s.Escalation.ToModel != "claude-sonnet-5-5" {
		t.Fatalf("escalation = %+v", s.Escalation)
	}
	if !strings.Contains(s.Escalation.Reason, "out of choke wakes") {
		t.Errorf("reason = %q, want out of choke wakes", s.Escalation.Reason)
	}

	// On large (no higher class), out of choke wakes goes to Needs you.
	fLarge := routedFacts("large", "claude-opus-5-5", func(f *Facts) {
		f.Choke = Choke{State: StateChoked, Reason: "frozen"}
		f.Entries = append(f.Entries,
			entry(5, "wake", "failure_kind", KindChoked),
			entry(10, "wake", "failure_kind", KindChoked),
		)
	})
	if sl := Plan(fLarge); sl.Action != ActNeedsYou || sl.Kind != KindChoked {
		t.Fatalf("large out of choke wakes = %+v, want needs-you", sl)
	}
}

func TestPlanPinnedLaneNeverEscalates(t *testing.T) {
	pinned := func(mods ...func(*Facts)) Facts {
		f := facts(func(f *Facts) {
			f.Harness = "claude"
			f.Routed = false
			f.Model = "claude-haiku-4-5"
			f.ModelClass = lanerec.ModelClassPinned
			f.Models = testRouteModels
			f.Entries = []journal.Entry{entry(0, "claim", "harness", "claude", "model", "claude-haiku-4-5", "model_class", lanerec.ModelClassPinned)}
		})
		for _, m := range mods {
			m(&f)
		}
		return f
	}

	// Pinned lane on 2nd red CI takes normal wake 2 of 2, never escalates.
	f1 := pinned(func(f *Facts) {
		f.Entries = append(f.Entries, entry(5, "wake", "failure_kind", watch.KindCIFailed))
		f.PR = verdict(watch.Red, watch.KindCIFailed)
	})
	if s := Plan(f1); s.Action != ActWake || s.Escalation != nil {
		t.Fatalf("pinned 2nd red CI = %+v, want normal wake", s)
	}
	// Pinned lane on 3rd red CI goes to Needs you.
	f1.Entries = append(f1.Entries, entry(10, "wake", "failure_kind", watch.KindCIFailed))
	if s := Plan(f1); s.Action != ActNeedsYou || s.Escalation != nil {
		t.Fatalf("pinned 3rd red CI = %+v, want needs-you", s)
	}

	// Pinned lane out of choke wakes goes to Needs you.
	f2 := pinned(func(f *Facts) {
		f.Choke = Choke{State: StateChoked, Reason: "frozen"}
		f.Entries = append(f.Entries,
			entry(5, "wake", "failure_kind", KindChoked),
			entry(10, "wake", "failure_kind", KindChoked),
		)
	})
	if s := Plan(f2); s.Action != ActNeedsYou || s.Escalation != nil {
		t.Fatalf("pinned out of choke wakes = %+v, want needs-you", s)
	}

	// Even a label-pinned class ("small", Routed=false) never escalates.
	fLabelClass := facts(func(f *Facts) {
		f.Harness = "claude"
		f.Routed = false
		f.Model = "claude-haiku-4-5"
		f.ModelClass = "small"
		f.Models = testRouteModels
		f.Entries = []journal.Entry{
			entry(0, "claim", "harness", "claude", "model", "claude-haiku-4-5", "model_class", "small"),
			entry(5, "wake", "failure_kind", watch.KindCIFailed),
			entry(10, "wake", "failure_kind", watch.KindCIFailed),
		}
		f.PR = verdict(watch.Red, watch.KindCIFailed)
	})
	if s := Plan(fLabelClass); s.Action != ActNeedsYou || s.Escalation != nil {
		t.Fatalf("label-pinned class = %+v, want needs-you (never escalate)", s)
	}
}

func TestPlanRoutedContextFilesStillGoToNeedsYou(t *testing.T) {
	f := routedFacts("small", "claude-haiku-4-5", func(f *Facts) {
		f.Entries = append(f.Entries, entry(5, "wake", "failure_kind", watch.KindCIFailed))
		f.PR = verdict(watch.Red, watch.KindCIFailed)
		f.ContextFiles = []string{"AGENTS.md"}
	})
	s := Plan(f)
	if s.Action != ActNeedsYou || s.Escalation != nil {
		t.Fatalf("agent-context diff on routed lane = %+v, want needs-you", s)
	}
}

func TestRecordEscalateAndChokeBaseline(t *testing.T) {
	tmp := t.TempDir()
	wt := filepath.Join(tmp, "wt")
	jr := &journal.Journal{Root: filepath.Join(tmp, "state")}
	base := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	jr.Now = func() time.Time { return base }

	rec := lanerec.Info{
		Project:    "acme-widgets",
		Item:       "PVTI_esc1",
		Lane:       "1",
		Worktree:   wt,
		Session:    "11111111-1111-4111-8111-111111111111",
		Harness:    "claude",
		Model:      "claude-haiku-4-5",
		ModelClass: "small",
		Routed:     true,
		Launch: lanerec.Launch{
			Argv: []string{"claude", "--session-id", "11111111-1111-4111-8111-111111111111", "--model", "claude-haiku-4-5", "--settings", "/tmp/s.json", "prompt"},
			Env:  map[string]string{"HYPERION_HARNESS": "claude-code", "HYPERION_MODEL": "claude-haiku-4-5"},
		},
	}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	if _, err := jr.Append("acme-widgets", "PVTI_esc1", lanerec.KindClaim, map[string]any{
		"harness": "claude", "model": "claude-haiku-4-5", "model_class": "small", "routed": true,
	}); err != nil {
		t.Fatal(err)
	}

	escTime := base.Add(10 * time.Minute)
	jr.Now = func() time.Time { return escTime }
	esc, recorded, err := RecordEscalate(jr, "acme-widgets", "PVTI_esc1", "medium", "claude-sonnet-5-5", watch.KindCIFailed, "red in CI twice")
	if err != nil || !recorded {
		t.Fatalf("RecordEscalate = (%+v, %v, %v)", esc, recorded, err)
	}
	if esc.FromClass != "small" || esc.ToClass != "medium" || esc.FromModel != "claude-haiku-4-5" || esc.ToModel != "claude-sonnet-5-5" {
		t.Fatalf("esc = %+v", esc)
	}

	// Repeating the same escalation is a no-op.
	_, recorded2, err := RecordEscalate(jr, "acme-widgets", "PVTI_esc1", "medium", "claude-sonnet-5-5", watch.KindCIFailed, "red in CI twice")
	if err != nil || recorded2 {
		t.Fatalf("repeat RecordEscalate = (%v, %v), want (false, nil)", recorded2, err)
	}

	updated, err := lanerec.ReadState(jr, "acme-widgets", "PVTI_esc1")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Model != "claude-sonnet-5-5" || updated.ModelClass != "medium" || !updated.Routed {
		t.Fatalf("updated record = %+v", updated)
	}
	if updated.Launch.Env["HYPERION_MODEL"] != "claude-sonnet-5-5" {
		t.Errorf("launch env = %v", updated.Launch.Env)
	}
	if updated.Session == rec.Session {
		t.Error("claude session ID was not rotated on escalation")
	}

	// Old Stop beat before escalation does not read as turn-ended after escalation.
	entries, err := jr.Read("acme-widgets", "PVTI_esc1")
	if err != nil {
		t.Fatal(err)
	}
	ch := Detect(ChokeInput{
		Beat:    &hook.Beat{Event: "Stop", Time: base.Add(5 * time.Minute)},
		Entries: entries,
		Now:     escTime.Add(time.Minute),
	})
	if ch.State != StateWorking {
		t.Errorf("Detect after escalation with old Stop beat = %+v, want working", ch)
	}

	// SummarizeRun reflects the escalated model/class and turn count.
	sum := lanerec.SummarizeRun(entries)
	if sum.Model != "claude-sonnet-5-5" || sum.ModelClass != "medium" || sum.Turns != 2 {
		t.Errorf("SummarizeRun = %+v, want model=claude-sonnet-5-5 class=medium turns=2", sum)
	}

	// Pinned lane is refused by RecordEscalate.
	pinnedRec := rec
	pinnedRec.Item = "PVTI_pin1"
	pinnedRec.Routed = false
	pinnedRec.ModelClass = lanerec.ModelClassPinned
	if err := lanerec.Save(jr, pinnedRec); err != nil {
		t.Fatal(err)
	}
	if _, err := jr.Append("acme-widgets", "PVTI_pin1", lanerec.KindClaim, map[string]any{
		"harness": "claude", "model": "claude-haiku-4-5", "model_class": lanerec.ModelClassPinned,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := RecordEscalate(jr, "acme-widgets", "PVTI_pin1", "medium", "claude-sonnet-5-5", watch.KindCIFailed, "test"); err == nil || !strings.Contains(err.Error(), "pinned") {
		t.Fatalf("RecordEscalate on pinned lane = %v, want pinned refusal", err)
	}
}
