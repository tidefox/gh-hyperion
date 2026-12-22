package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/lane"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

func TestForemanCanClaimQuotaGates(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	poolsBody, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	// newLaneEnv claims 1 local claude lane (PVTI_claim0102), so can-claim counts running = 1
	// and cost = 0.07 * (1+1) = 0.14.
	// Halfway through the 168h week (84h until reset): pace = 0.70 * 0.5 = 0.35.
	// Window reserve limit = 1 - 0.20 = 0.80.
	weeklyReset := now.Add(84 * time.Hour)
	shortReset := now.Add(2 * time.Hour)
	fresh := now.Add(-2 * time.Minute)
	stale := now.Add(-15 * time.Minute)

	t.Run("unpaced without pools.toml", func(t *testing.T) {
		setClaimClock(t, now)
		e := newLaneEnv(t)
		code, out, errb := hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("code %d, err %q", code, errb)
		}
		var d claimGateDecision
		if err := json.Unmarshal([]byte(out), &d); err != nil || !d.Allow || d.Quota != nil {
			t.Fatalf("got %+v (err=%v) in %q", d, err, out)
		}
	})

	t.Run("weekly pace closed formats pool window use pace and reset", func(t *testing.T) {
		e := newLaneEnv(t)
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.22, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource}, // 0.22 + 0.14 = 0.36 > 0.35
			"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}

		wantReason := "claude seven_day 22% used, pace 35%, resets " + weeklyReset.Format(time.RFC3339)

		code, out, errb := hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("code %d, err %q", code, errb)
		}
		var d claimGateDecision
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("unmarshal: %v in %q", err, out)
		}
		if d.Allow || d.StoppedBy != stopQuota || d.Reason != wantReason {
			t.Fatalf("decision = %+v, want stopped_by=%q reason=%q", d, stopQuota, wantReason)
		}
		if d.Quota == nil || d.Quota.Pool != "claude" || d.Quota.Window != "seven_day" || d.Quota.Gate != quota.GateWeeklyPace {
			t.Fatalf("quota = %+v", d.Quota)
		}

		code, plain, errb := hyp("foreman", "can-claim", "-C", e.root)
		if code != 0 || plain != "stop: "+wantReason+"\n" {
			t.Fatalf("plain: code %d, out %q, err %q; want %q", code, plain, errb, "stop: "+wantReason+"\n")
		}

		// A running lane is never stopped while a quota gate is closed.
		head := e.commit(t)
		e.pushed(t, head, 7)
		// The beat takes the journal's clock, as the claim entry did: a beat at the fixed now
		// would predate a claim made after that wall time and read as the run before's.
		e.beat(t, hook.Beat{Event: "Stop"})
		s := e.tick(t, "alive", "done\n")
		if s.Action != foreman.ActWake || s.Kind != "ci_failed" {
			t.Fatalf("running lane with red CI while quota closed: %+v", s)
		}
		if last := s.Ops[len(s.Ops)-1]; last.Op != "reopen" || !last.Fresh {
			t.Fatalf("running lane was stopped while quota closed: %+v", s.Ops)
		}

		// Once time advances enough for weekly pace to cover used + cost (and snapshot is refreshed),
		// the gate reopens and can-claim allows again.
		later := now.Add(4 * time.Hour)
		setClaimClock(t, later)
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.22, ResetsAt: weeklyReset, SeenAt: later.Add(-time.Minute), Source: quota.ClaudeSource},
			"five_hour": {Used: 0.10, ResetsAt: later.Add(2 * time.Hour), SeenAt: later.Add(-time.Minute), Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errb = hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("reopened: code %d, err %q", code, errb)
		}
		var d2 claimGateDecision
		if err := json.Unmarshal([]byte(out), &d2); err != nil || !d2.Allow || d2.StoppedBy != "" || d2.Quota != nil {
			t.Fatalf("reopened decision = %+v (err=%v) in %q", d2, err, out)
		}
	})

	t.Run("window reserve closed", func(t *testing.T) {
		e := newLaneEnv(t)
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.10, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.67, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource}, // 0.67 + 0.14 = 0.81 > 0.80
		}); err != nil {
			t.Fatal(err)
		}
		wantReason := "claude five_hour 67% used, limit 80%, resets " + shortReset.Format(time.RFC3339)
		code, out, errb := hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("code %d, err %q", code, errb)
		}
		var d claimGateDecision
		if err := json.Unmarshal([]byte(out), &d); err != nil || d.Allow || d.StoppedBy != stopQuota || d.Reason != wantReason {
			t.Fatalf("got %+v (err=%v), want reason %q", d, err, wantReason)
		}
		if d.Quota == nil || d.Quota.Gate != quota.GateWindowReserve {
			t.Fatalf("quota = %+v", d.Quota)
		}
	})

	t.Run("stale and missing readings refuse as quota", func(t *testing.T) {
		e := newLaneEnv(t)
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))

		// Missing snapshot.
		code, out, errb := hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("missing snapshot: code %d, err %q", code, errb)
		}
		var d claimGateDecision
		if err := json.Unmarshal([]byte(out), &d); err != nil || d.Allow || d.StoppedBy != stopQuota || d.Quota == nil || !d.Quota.Missing {
			t.Fatalf("missing snapshot: %+v (err=%v)", d, err)
		}
		if !strings.Contains(d.Reason, "claude seven_day missing usage snapshot") {
			t.Errorf("missing snapshot reason = %q", d.Reason)
		}

		// Stale reading before reset.
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.10, ResetsAt: weeklyReset, SeenAt: stale, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errb = hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("stale: code %d, err %q", code, errb)
		}
		d = claimGateDecision{}
		if err := json.Unmarshal([]byte(out), &d); err != nil || d.Allow || d.StoppedBy != stopQuota || d.Quota == nil || !d.Quota.Stale {
			t.Fatalf("stale: %+v (err=%v)", d, err)
		}
		if !strings.Contains(d.Reason, "claude seven_day stale reading (15m old)") || !strings.Contains(d.Reason, weeklyReset.Format(time.RFC3339)) {
			t.Errorf("stale reason = %q", d.Reason)
		}
	})

	t.Run("pause takes precedence over closed quota", func(t *testing.T) {
		e := newLaneEnv(t)
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))
		if code, _, errb := hyp("foreman", "pause", "-C", e.root, "--reason", "release"); code != 0 {
			t.Fatalf("pause: code %d, err %q", code, errb)
		}
		code, out, errb := hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("code %d, err %q", code, errb)
		}
		var d claimGateDecision
		if err := json.Unmarshal([]byte(out), &d); err != nil || d.Allow || d.StoppedBy != foreman.StopPaused {
			t.Fatalf("got %+v (err=%v), want stopped_by=paused", d, err)
		}
	})

	t.Run("counts cross-project lanes of same harness and ignores other harness", func(t *testing.T) {
		e := newLaneEnv(t)
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody)) // 1 local claude lane -> cost 0.14
		// At 0.15 used: with 1 running lane (0.14 cost) total is 0.29 <= 0.35 (allowed).
		// Adding 1 more claude lane in another project raises cost to 0.21 -> 0.36 > 0.35 (closed).
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.15, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		// Another project's agy lane must NOT count against claude.
		if err := lane.Save(e.jr, lane.Info{Project: "other-project", Item: "PVTI_agy1", Harness: "agy", Lane: "1", Worktree: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
		code, out, errb := hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("with other agy lane: code %d, err %q", code, errb)
		}
		var d claimGateDecision
		if err := json.Unmarshal([]byte(out), &d); err != nil || !d.Allow {
			t.Fatalf("other harness lane should not count: %+v (err=%v)", d, err)
		}

		// Another project's claude lane DOES count and closes the gate.
		if err := lane.Save(e.jr, lane.Info{Project: "other-project", Item: "PVTI_claude1", Harness: "claude", Lane: "2", Worktree: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
		code, out, errb = hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("with other claude lane: code %d, err %q", code, errb)
		}
		d = claimGateDecision{}
		if err := json.Unmarshal([]byte(out), &d); err != nil || d.Allow || d.StoppedBy != stopQuota {
			t.Fatalf("cross-project claude lane should close gate: %+v (err=%v)", d, err)
		}
	})

	t.Run("unpaced when adapter harness has no pool", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody)) // claude pool only
		agyAdapter := strings.Replace(claimAdapter, `order = ["claude"]`, `order = ["agy"]`, 1)
		if !strings.Contains(agyAdapter, `order = ["agy"]`) {
			agyAdapter = claimAdapter + "\n[harness]\norder = [\"agy\"]\n"
		}
		e := newClaimEnv(t, agyAdapter, "claim-items.json", writeOps)
		code, out, errb := hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("code %d, err %q", code, errb)
		}
		var d claimGateDecision
		if err := json.Unmarshal([]byte(out), &d); err != nil || !d.Allow {
			t.Fatalf("agy project with claude-only pool should be unpaced: %+v (err=%v)", d, err)
		}
	})

	t.Run("corrupt pools.toml fails closed", func(t *testing.T) {
		e := newLaneEnv(t)
		setClaimClock(t, now)
		writePoolsConfig(t, "[pools.claude]\nunknown_key = true\n")
		if code, _, errb := hyp("foreman", "can-claim", "-C", e.root); code != 1 || !strings.Contains(errb, "unknown key") {
			t.Fatalf("corrupt pools.toml: code %d, err %q", code, errb)
		}
	})
}

func TestStatusShowsQuotaPoolsAndWindows(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	claudePools, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	multiPools, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "multi.toml"))
	if err != nil {
		t.Fatal(err)
	}
	// newLaneEnv has 2 running board lanes (PVTI_claim0104 on other host + PVTI_claim0102 local claude),
	// so claude running = 2 and cost = 0.07 * (2+1) = 0.21.
	// Halfway through the week (84h until reset): pace = 0.70 * 0.5 = 0.35. Reserve limit = 1 - 0.20 = 0.80.
	weeklyReset := now.Add(84 * time.Hour)
	shortReset := now.Add(2 * time.Hour)
	fresh := now.Add(-2 * time.Minute)
	stale := now.Add(-15 * time.Minute)

	t.Run("shows pool windows with use pace reset and open/closed gates", func(t *testing.T) {
		e := newLaneEnv(t)
		setClaimClock(t, now)
		writePoolsConfig(t, string(claudePools))
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.20, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource}, // 0.20 + 0.21 = 0.41 > 0.35 (closed)
			"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},  // 0.10 + 0.21 = 0.31 <= 0.80 (open)
		}); err != nil {
			t.Fatal(err)
		}

		code, out, errb := hyp("status", "-C", e.root, "--no-checks")
		if code != 0 {
			t.Fatalf("code %d, err %q", code, errb)
		}
		for _, want := range []string{
			"lanes: 2/2",
			"quota claude (claude): closed (weekly share 70%, window reserve 20%, cost 21% for 2 running)",
			"seven_day  20% used, pace 35%, resets " + weeklyReset.Format(time.RFC3339) + " [weekly pace: closed]",
			"five_hour  10% used, limit 80%, resets " + shortReset.Format(time.RFC3339) + " [window reserve: open]",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("status output lacks %q:\n%s", want, out)
			}
		}

		// --json stays a lane array even with pools configured.
		code, jout, jerr := hyp("status", "-C", e.root, "--no-checks", "--json")
		if code != 0 {
			t.Fatalf("status --json: code %d, err %q", code, jerr)
		}
		var rows []statusRow
		if err := json.Unmarshal([]byte(jout), &rows); err != nil || len(rows) != 2 {
			t.Fatalf("status --json must stay a lane array: err=%v out=%q", err, jout)
		}
	})

	t.Run("shows stale, missing and reset-passed windows", func(t *testing.T) {
		e := newLaneEnv(t)
		setClaimClock(t, now)
		writePoolsConfig(t, string(multiPools))
		// claude has stale seven_day and reset-passed five_hour; agy has no snapshot at all.
		passedReset := now.Add(-30 * time.Minute)
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.10, ResetsAt: weeklyReset, SeenAt: stale, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.95, ResetsAt: passedReset, SeenAt: stale, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}

		code, out, errb := hyp("status", "-C", e.root, "--no-checks")
		if code != 0 {
			t.Fatalf("code %d, err %q", code, errb)
		}
		for _, want := range []string{
			"quota agy (agy): closed (weekly share 80%, window reserve 15%, cost 12% for 1 running)",
			"seven_day  missing usage snapshot [weekly pace: closed]",
			"five_hour  missing usage snapshot, limit 85% [window reserve: closed]",
			"quota claude (claude): closed (weekly share 70%, window reserve 20%, cost 21% for 2 running)",
			"seven_day  10% used, pace 35%, resets " + weeklyReset.Format(time.RFC3339) + " [weekly pace: closed, stale 15m > 10m]",
			"five_hour  0% used, limit 80%, reset passed (" + passedReset.Format(time.RFC3339) + ") [window reserve: open]",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("status output lacks %q:\n%s", want, out)
			}
		}
		// Sorted alphabetically: agy before claude.
		if strings.Index(out, "quota agy") > strings.Index(out, "quota claude") {
			t.Errorf("expected pools sorted alphabetically:\n%s", out)
		}
	})

	t.Run("shows all open when within pace and reserve", func(t *testing.T) {
		e := newLaneEnv(t)
		setClaimClock(t, now)
		writePoolsConfig(t, string(claudePools))
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.10, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource}, // 0.10 + 0.21 = 0.31 <= 0.35
			"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},  // 0.10 + 0.21 = 0.31 <= 0.80
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errb := hyp("status", "-C", e.root, "--no-checks")
		if code != 0 {
			t.Fatalf("code %d, err %q", code, errb)
		}
		for _, want := range []string{
			"quota claude (claude): open (weekly share 70%, window reserve 20%, cost 21% for 2 running)",
			"seven_day  10% used, pace 35%, resets " + weeklyReset.Format(time.RFC3339) + " [weekly pace: open]",
			"five_hour  10% used, limit 80%, resets " + shortReset.Format(time.RFC3339) + " [window reserve: open]",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("status output lacks %q:\n%s", want, out)
			}
		}
	})

	t.Run("corrupt pools.toml fails closed", func(t *testing.T) {
		e := newLaneEnv(t)
		setClaimClock(t, now)
		writePoolsConfig(t, "[pools.claude]\nbogus = 1\n")
		if code, _, errb := hyp("status", "-C", e.root, "--no-checks"); code != 1 || !strings.Contains(errb, "unknown key") {
			t.Fatalf("corrupt pools.toml: code %d, err %q", code, errb)
		}
	})
}
