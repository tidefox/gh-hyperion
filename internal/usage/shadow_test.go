package usage

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// shadowCfg is a one-pool host config; extra goes after the pool's required keys.
func shadowCfg(t *testing.T, extra string) Config {
	t.Helper()
	body := "[pools.claude]\nharness = \"claude\"\nweekly_share = 0.70\nwindow_reserve = 0.20\n" + extra
	cfg, err := ParseConfig([]byte(body), "pools.toml")
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// writeShadowSnap stores a reading at t0: halfway through the week the weekly pace is 0.35.
func writeShadowSnap(t *testing.T, root string, weeklyUsed float64) {
	t.Helper()
	seen := t0.Add(-2 * time.Minute)
	err := Write(root, "claude", map[string]Window{
		"seven_day": {Used: weeklyUsed, ResetsAt: t0.Add(84 * time.Hour), SeenAt: seen, Source: ClaudeSource},
		"five_hour": {Used: 0.1, ResetsAt: t0.Add(3 * time.Hour), SeenAt: seen, Source: ClaudeSource},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func paceEntries(t *testing.T, root, project, item string) []journal.Entry {
	t.Helper()
	es, err := (&journal.Journal{Root: root}).Read(project, item)
	if err != nil {
		t.Fatal(err)
	}
	return es
}

func TestParseConfigShadowKey(t *testing.T) {
	if p := shadowCfg(t, "shadow = true\n").Pools["claude"]; !p.Shadow {
		t.Fatalf("shadow = true not read: %+v", p)
	}
	if p := shadowCfg(t, "").Pools["claude"]; p.Shadow {
		t.Fatalf("shadow defaults to off: %+v", p)
	}
	if _, err := ParseConfig([]byte("[pools.claude]\nharness = \"claude\"\nweekly_share = 0.7\nwindow_reserve = 0.2\nshadow = \"yes\"\n"), "pools.toml"); err == nil {
		t.Fatal("a non-boolean shadow must be an error")
	}
}

func TestShadowAdmitsAndJournalsWouldRefuse(t *testing.T) {
	root := t.TempDir()
	writeShadowSnap(t, root, 0.40) // 0.40 + 0.07 is past the 0.35 pace
	cfg := shadowCfg(t, "shadow = true\n")

	checks, err := CheckHarnessFor(root, cfg, "claude", 0, CostTarget{Project: "acme-widgets", Item: "PVTI_1"}, t0)
	if err != nil {
		t.Fatalf("shadow pool must admit the claim, got %v", err)
	}
	if len(checks) != 1 || !checks[0].Allowed || !checks[0].Shadow || checks[0].Verdict != VerdictWouldRefuse {
		t.Fatalf("check = %+v", checks)
	}
	if checks[0].Refusal() != nil {
		t.Fatal("a shadow check has no refusal")
	}
	if checks[0].ShadowErr != nil {
		t.Fatalf("journal error: %v", checks[0].ShadowErr)
	}
	// The gate still decided: the weekly window says it would have refused.
	if w := checks[0].Windows[0]; w.Allowed || w.Gate != GateWeeklyPace {
		t.Fatalf("weekly window = %+v", w)
	}

	es := paceEntries(t, root, "acme-widgets", "PVTI_1")
	if len(es) != 1 || es[0].Kind != KindPace || !es[0].Time.Equal(t0) {
		t.Fatalf("journal = %+v", es)
	}
	f := es[0].Fields
	if f["verdict"] != "would_refuse" || f["pool"] != "claude" || f["shadow"] != true || f["mode"] != ModeGradual {
		t.Fatalf("fields = %+v", f)
	}
	if reason, _ := f["reason"].(string); !strings.Contains(reason, "weekly pace") || !strings.Contains(reason, "exceeds") {
		t.Fatalf("reason = %q", reason)
	}
}

func TestShadowJournalsWouldAllowWithReason(t *testing.T) {
	root := t.TempDir()
	writeShadowSnap(t, root, 0.10)
	cfg := shadowCfg(t, "shadow = true\n")

	checks, err := CheckHarnessFor(root, cfg, "claude", 0, CostTarget{}, t0)
	if err != nil || checks[0].Verdict != VerdictWouldAllow {
		t.Fatalf("checks = %+v, err = %v", checks, err)
	}
	// With no item named, the decision lands in the host journal.
	es := paceEntries(t, root, ShadowHostProject, ShadowHostItem)
	if len(es) != 1 || es[0].Fields["verdict"] != "would_allow" {
		t.Fatalf("journal = %+v", es)
	}
	if reason, _ := es[0].Fields["reason"].(string); !strings.Contains(reason, "pool claude") || !strings.Contains(reason, "within") {
		t.Fatalf("reason = %q", reason)
	}
}

func TestShadowAdmitsEveryKindOfRefusal(t *testing.T) {
	t.Run("missing reading", func(t *testing.T) {
		root := t.TempDir()
		checks, err := CheckHarnessFor(root, shadowCfg(t, "shadow = true\n"), "claude", 0, CostTarget{}, t0)
		if err != nil || !checks[0].Allowed || checks[0].Verdict != VerdictWouldRefuse {
			t.Fatalf("checks = %+v, err = %v", checks, err)
		}
		if !strings.Contains(checks[0].ShadowReason, "missing usage snapshot") {
			t.Fatalf("reason = %q", checks[0].ShadowReason)
		}
	})
	t.Run("off mode", func(t *testing.T) {
		root := t.TempDir()
		writeShadowSnap(t, root, 0.10)
		checks, err := CheckHarnessFor(root, shadowCfg(t, "shadow = true\nmode = \"off\"\n"), "claude", 0, CostTarget{}, t0)
		if err != nil || checks[0].Verdict != VerdictWouldRefuse || !strings.Contains(checks[0].ShadowReason, "mode off") {
			t.Fatalf("checks = %+v, err = %v", checks, err)
		}
	})
	t.Run("outside schedule", func(t *testing.T) {
		root := t.TempDir()
		writeShadowSnap(t, root, 0.10)
		extra := "shadow = true\n[pools.claude.schedule]\nstart = \"01:00\"\nend = \"02:00\"\n"
		checks, err := CheckHarnessFor(root, shadowCfg(t, extra), "claude", 0, CostTarget{}, t0)
		if err != nil || checks[0].Verdict != VerdictWouldRefuse || !strings.Contains(checks[0].ShadowReason, "outside schedule") {
			t.Fatalf("checks = %+v, err = %v", checks, err)
		}
	})
}

func TestNotShadowBehavesAsBefore(t *testing.T) {
	root := t.TempDir()
	writeShadowSnap(t, root, 0.40)
	checks, err := CheckHarnessFor(root, shadowCfg(t, ""), "claude", 0, CostTarget{Project: "acme-widgets", Item: "PVTI_1"}, t0)
	var ref *RefusalError
	if !errors.As(err, &ref) || ref.Gate != GateWeeklyPace {
		t.Fatalf("err = %v, want a weekly pace refusal", err)
	}
	if checks[0].Allowed || checks[0].Shadow || checks[0].Verdict != "" || checks[0].ShadowReason != "" {
		t.Fatalf("check = %+v", checks[0])
	}
	if es := paceEntries(t, root, "acme-widgets", "PVTI_1"); len(es) != 0 {
		t.Fatalf("a pool not in shadow mode journals nothing, got %+v", es)
	}
	if es := paceEntries(t, root, ShadowHostProject, ShadowHostItem); len(es) != 0 {
		t.Fatalf("host journal = %+v", es)
	}

	writeShadowSnap(t, root, 0.10)
	if _, err := CheckHarnessFor(root, shadowCfg(t, ""), "claude", 0, CostTarget{}, t0); err != nil {
		t.Fatalf("an allowed claim stays allowed: %v", err)
	}
}

func TestCheckHarnessAndStatusDoNotJournalShadow(t *testing.T) {
	root := t.TempDir()
	writeShadowSnap(t, root, 0.40)
	cfg := shadowCfg(t, "shadow = true\n")

	// Asking without claiming (the foreman's tick, the reviewer, status) still sees the
	// shadow decision but writes nothing.
	checks, err := CheckHarness(root, cfg, "claude", 0, t0)
	if err != nil || checks[0].Verdict != VerdictWouldRefuse {
		t.Fatalf("checks = %+v, err = %v", checks, err)
	}
	if c := CheckPool(root, cfg.Pools["claude"], 0, t0); !c.Allowed || c.Verdict != VerdictWouldRefuse {
		t.Fatalf("CheckPool = %+v", c)
	}
	if c := CheckSnapshot(Snapshot{Pool: "claude", Windows: map[string]Window{}}, cfg.Pools["claude"], 0, t0); !c.Allowed || c.Verdict != VerdictWouldRefuse {
		t.Fatalf("CheckSnapshot = %+v", c)
	}
	if es := paceEntries(t, root, ShadowHostProject, ShadowHostItem); len(es) != 0 {
		t.Fatalf("journal = %+v", es)
	}
}

func TestShadowJournalFailureNeverRefuses(t *testing.T) {
	root := t.TempDir()
	writeShadowSnap(t, root, 0.40)
	// An item name the journal rejects: the claim is still admitted and the failure is kept.
	checks, err := CheckHarnessFor(root, shadowCfg(t, "shadow = true\n"), "claude", 0, CostTarget{Project: "acme-widgets", Item: "../x"}, t0)
	if err != nil || !checks[0].Allowed {
		t.Fatalf("checks = %+v, err = %v", checks, err)
	}
	if checks[0].ShadowErr == nil {
		t.Fatal("ShadowErr should say the decision was not journaled")
	}
}
