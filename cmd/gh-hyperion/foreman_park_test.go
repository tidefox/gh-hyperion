package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func TestForemanParkResumeAndPoolClaimWait(t *testing.T) {
	now := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	resetAt := time.Date(2026, 12, 17, 17, 0, 0, 0, time.UTC)

	claudeScreen, err := os.ReadFile(filepath.Join("..", "..", "testdata", "park", "claude-session-limit.txt"))
	if err != nil {
		t.Fatal(err)
	}
	parkedJournal, err := os.ReadFile(filepath.Join("..", "..", "testdata", "park", "journal-parked.jsonl"))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("park wait resume lifecycle with zero wakes spent", func(t *testing.T) {
		e := newLaneEnv(t)
		setClaimClock(t, now)

		// 1. Tick sees the claude usage-limit fixture in the pane: plans ActPark (no wake, no needs-you).
		step := e.tick(t, "alive", string(claudeScreen))
		if step.Action != foreman.ActPark || step.Kind != "" || step.Park == nil {
			t.Fatalf("park tick = %+v, want action=park with no failure kind", step)
		}
		if step.Park.Pool != "claude" || !step.Park.ResetAt.Equal(resetAt) {
			t.Fatalf("step.Park = %+v, want pool=claude reset=%s", step.Park, resetAt)
		}
		if len(step.Ops) != 1 || step.Ops[0].Op != "hyp" {
			t.Fatalf("park ops = %+v, want single hyp op", step.Ops)
		}

		// Execute the planned `hyp lane park` op.
		if code, _, errb := hyp(step.Ops[0].Argv...); code != 0 {
			t.Fatalf("hyp %v failed: code %d, err %q", step.Ops[0].Argv, code, errb)
		}

		// Journal now has `parked` and zero `wake` or `needs_you` entries.
		entries, err := e.jr.Read("acme-widgets", e.info.Item)
		if err != nil {
			t.Fatal(err)
		}
		var parkedCount, wakeCount, needsYouCount int
		for _, en := range entries {
			switch en.Kind {
			case lanerec.KindParked:
				parkedCount++
			case lanerec.KindWake:
				wakeCount++
			case lanerec.KindNeedsYou:
				needsYouCount++
			}
		}
		if parkedCount != 1 || wakeCount != 0 || needsYouCount != 0 {
			t.Fatalf("journal counts: parked=%d wake=%d needs_you=%d, want 1/0/0", parkedCount, wakeCount, needsYouCount)
		}

		// Status reports the lane's activity as `parked`.
		code, stOut, stErr := hyp("status", "-C", e.root, "--no-checks", "--json")
		if code != 0 {
			t.Fatalf("status: code %d, err %q", code, stErr)
		}
		var rows []statusRow
		if err := json.Unmarshal([]byte(stOut), &rows); err != nil {
			t.Fatal(err)
		}
		foundParked := false
		for _, r := range rows {
			if r.Item == e.info.Item {
				if r.Activity != foreman.StateParked {
					t.Fatalf("status activity = %q, want %q", r.Activity, foreman.StateParked)
				}
				foundParked = true
			}
		}
		if !foundParked {
			t.Fatalf("lane %s not in status rows: %+v", e.info.Item, rows)
		}

		// 2. While parked before reset: tick waits and can-claim stops on the parked pool.
		setClaimClock(t, now.Add(time.Hour))
		waitStep := e.tick(t, "alive", string(claudeScreen))
		if waitStep.Action != foreman.ActNone || !strings.Contains(waitStep.Reason, "parked until") {
			t.Fatalf("tick while parked = %+v, want none waiting for reset", waitStep)
		}

		code, ccOut, ccErr := hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("can-claim: code %d, err %q", code, ccErr)
		}
		var d claimGateDecision
		if err := json.Unmarshal([]byte(ccOut), &d); err != nil {
			t.Fatal(err)
		}
		wantReason := "claude parked until " + resetAt.Format(time.RFC3339)
		if d.Allow || d.StoppedBy != stopQuota || d.Reason != wantReason || d.Quota == nil || d.Quota.Gate != gateParked {
			t.Fatalf("can-claim while parked = %+v, want stopped_by=quota gate=parked reason=%q", d, wantReason)
		}

		// 3. After reset: tick plans ActResume (send + enter + hyp lane resume), and can-claim allows again.
		setClaimClock(t, resetAt)
		resStep := e.tick(t, "alive", string(claudeScreen))
		if resStep.Action != foreman.ActResume || resStep.Kind != "" {
			t.Fatalf("tick after reset = %+v, want action=resume kind=\"\"", resStep)
		}
		if len(resStep.Ops) != 3 || resStep.Ops[0].Op != "send" || resStep.Ops[1].Op != "key" || resStep.Ops[2].Op != "hyp" {
			t.Fatalf("resume ops = %+v, want [send, key, hyp lane resume]", resStep.Ops)
		}
		if code, _, errb := hyp(resStep.Ops[2].Argv...); code != 0 {
			t.Fatalf("hyp %v failed: code %d, err %q", resStep.Ops[2].Argv, code, errb)
		}

		// Journal now has parked + resumed and STILL 0 wakes.
		entries, err = e.jr.Read("acme-widgets", e.info.Item)
		if err != nil {
			t.Fatal(err)
		}
		var resumedCount int
		wakeCount = 0
		for _, en := range entries {
			switch en.Kind {
			case lanerec.KindResumed:
				resumedCount++
			case lanerec.KindWake:
				wakeCount++
			}
		}
		if resumedCount != 1 || wakeCount != 0 {
			t.Fatalf("after resume: resumed=%d wake=%d, want 1/0", resumedCount, wakeCount)
		}

		// can-claim allows again once reset has passed.
		code, ccOut, ccErr = hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("can-claim after reset: code %d, err %q", code, ccErr)
		}
		d = claimGateDecision{}
		if err := json.Unmarshal([]byte(ccOut), &d); err != nil || !d.Allow {
			t.Fatalf("can-claim after reset = %+v (err=%v), want allow=true", d, err)
		}

		// wake-decision refuses `parked` as a failure kind (exit 2).
		if code, _, errb := hyp("wake-decision", "-C", e.root, e.info.Item, "parked"); code != 2 || !strings.Contains(errb, "not a failure kind") {
			t.Fatalf("wake-decision parked: code %d, err %q; want exit 2", code, errb)
		}
	})

	t.Run("claim waits for parked pool from fixture journal and allows after reset", func(t *testing.T) {
		e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		setClaimClock(t, now)

		// Place the fixture parked journal in another project on the same host.
		otherDir := filepath.Join(e.jr.Root, "other-widgets")
		if err := os.MkdirAll(otherDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(otherDir, "PVTI_other1.jsonl"), parkedJournal, 0o600); err != nil {
			t.Fatal(err)
		}

		// Before reset: hyp claim on pool claude refuses without writing to GitHub.
		code, _, claimErr := hyp("claim", "-C", e.root, "--model", "claude-sonnet-5-5")
		if code != 1 || !strings.Contains(claimErr, "pool claude: limit (parked)") || !strings.Contains(claimErr, resetAt.Format(time.RFC3339)) {
			t.Fatalf("claim while pool parked: code %d, err %q", code, claimErr)
		}

		// At/after reset: hyp claim on pool claude proceeds.
		setClaimClock(t, resetAt)
		code, out, errb := hyp("claim", "-C", e.root, "--model", "claude-sonnet-5-5")
		if code != 0 || !strings.Contains(out, `"item": "PVTI_claim0102"`) {
			t.Fatalf("claim after reset: code %d, out %q, err %q", code, out, errb)
		}
	})

	t.Run("parked claude pool does not block agy pool", func(t *testing.T) {
		agyAdapter := strings.Replace(claimAdapter, `order = ["claude"]`, `order = ["agy"]`, 1)
		if !strings.Contains(agyAdapter, `order = ["agy"]`) {
			agyAdapter = claimAdapter + "\n[harness]\norder = [\"agy\"]\n"
		}
		e := newClaimEnv(t, agyAdapter, "claim-items.json", writeOps)
		setClaimClock(t, now)

		otherDir := filepath.Join(e.jr.Root, "other-widgets")
		if err := os.MkdirAll(otherDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(otherDir, "PVTI_other1.jsonl"), parkedJournal, 0o600); err != nil {
			t.Fatal(err)
		}

		code, agyOut, agyErr := hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("agy can-claim: code %d, err %q", code, agyErr)
		}
		var d claimGateDecision
		if err := json.Unmarshal([]byte(agyOut), &d); err != nil || !d.Allow {
			t.Fatalf("agy can-claim should not be blocked by claude park: %+v (err=%v)", d, err)
		}
	})
}

func TestForemanParkUsesConfiguredPoolName(t *testing.T) {
	now := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	resetAt := time.Date(2026, 12, 17, 17, 0, 0, 0, time.UTC)

	claudeScreen, err := os.ReadFile(filepath.Join("..", "..", "testdata", "park", "claude-session-limit.txt"))
	if err != nil {
		t.Fatal(err)
	}
	e := newLaneEnv(t)
	setClaimClock(t, now)
	writePoolsConfig(t, `
[pools.work-claude]
harness = "claude"
weekly_share = 0.70
window_reserve = 0.20
`)

	// Tick parks under the configured pool name `work-claude`, even on an exited pane.
	step := e.tick(t, "exited", string(claudeScreen))
	if step.Action != foreman.ActPark || step.Park == nil || step.Park.Pool != "work-claude" || !step.Park.ResetAt.Equal(resetAt) {
		t.Fatalf("configured pool park tick = %+v, want pool=work-claude reset=%s", step, resetAt)
	}
	if code, _, errb := hyp(step.Ops[0].Argv...); code != 0 {
		t.Fatalf("hyp %v failed: code %d, err %q", step.Ops[0].Argv, code, errb)
	}

	// can-claim reports the configured pool name parked.
	code, ccOut, ccErr := hyp("foreman", "can-claim", "-C", e.root, "--json")
	if code != 0 {
		t.Fatalf("can-claim: code %d, err %q", code, ccErr)
	}
	var d claimGateDecision
	if err := json.Unmarshal([]byte(ccOut), &d); err != nil {
		t.Fatal(err)
	}
	if d.Allow || d.StoppedBy != stopQuota || d.Quota == nil || d.Quota.Pool != "work-claude" || d.Quota.Gate != gateParked {
		t.Fatalf("can-claim = %+v, want pool=work-claude gate=parked", d)
	}
}
