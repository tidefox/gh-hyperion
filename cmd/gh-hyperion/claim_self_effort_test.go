package main

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

func TestClaimSelfRecordsTheSessionsEffort(t *testing.T) {
	cases := []struct {
		name, harness, claude, hyperion string
		flag                            []string
		want, warn                      string
	}{
		{name: "from the session", harness: "claude-code", claude: "medium", want: "medium"},
		{name: "flag wins", harness: "claude-code", claude: "medium", flag: []string{"--effort", "high"}, want: "high"},
		{name: "flag over an unknown session level", harness: "claude-code", claude: "turbo", flag: []string{"--effort", "low"}, want: "low"},
		{name: "none to record", harness: "claude-code"},
		{name: "launch variable is not recorded", harness: "claude-code", hyperion: "max"},
		{name: "launch variable does not refuse", harness: "claude-code", claude: "low", hyperion: "turbo", want: "low"},
		{name: "launch variable does not refuse agy", harness: "agy", hyperion: "high"},
		{name: "unknown session level", harness: "claude-code", claude: "turbo", warn: `$CLAUDE_EFFORT: unknown effort "turbo"`},
		{name: "agy ignores the session level", harness: "agy", claude: "high"},
		{name: "agy ignores an unknown session level", harness: "agy", claude: "turbo"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := effortEnv(t, claimAdapter)
			t.Setenv("CLAUDE_EFFORT", tc.claude)
			t.Setenv("HYPERION_EFFORT", tc.hyperion)
			code, out, errb := hyp(append([]string{"claim", "-C", e.root, "--self", "--harness", tc.harness}, tc.flag...)...)
			if code != 0 {
				t.Fatalf("code %d, stderr %q", code, errb)
			}
			if tc.warn == "" && strings.Contains(errb, "effort") || !strings.Contains(errb, tc.warn) {
				t.Errorf("stderr = %q, want warning %q", errb, tc.warn)
			}
			var info lane.Info
			if err := json.Unmarshal([]byte(out), &info); err != nil {
				t.Fatalf("%v in %q", err, out)
			}
			if info.Effort != tc.want || len(info.Launch.Argv) != 0 {
				t.Errorf("effort = %q, argv = %v, want %q and no launch", info.Effort, info.Launch.Argv, tc.want)
			}
			es, err := e.jr.Read("acme-widgets", info.Item)
			if err != nil || len(es) != 1 {
				t.Fatalf("journal = %+v, err = %v", es, err)
			}
			if got, ok := es[0].Fields["effort"]; ok != (tc.want != "") || ok && got != tc.want {
				t.Errorf("claim entry effort = %v, want %q", got, tc.want)
			}
			if rec, err := lane.FindRecord(info.Worktree); err != nil || rec.Effort != tc.want {
				t.Errorf("record = %+v, err = %v", rec, err)
			}
		})
	}
}

func TestClaimSelfRefusesEffortBeforeWriting(t *testing.T) {
	for _, tc := range []struct{ harness, effort, want string }{
		{"claude-code", "turbo", `unknown effort "turbo"`},
		{"agy", "high", "only a lane whose harness takes an effort level"},
	} {
		e := effortEnv(t, claimAdapter)
		t.Setenv("CLAUDE_EFFORT", "medium")
		code, out, errb := hyp("claim", "-C", e.root, "--self", "--harness", tc.harness, "--effort", tc.effort)
		if code != 1 || out != "" || !strings.Contains(errb, tc.want) {
			t.Errorf("%+v: code=%d out=%q err=%q", tc, code, out, errb)
		}
		if w := e.writes(); len(w) > 0 {
			t.Errorf("%+v: refused claim wrote to GitHub: %v", tc, w)
		}
	}
}

func TestCloseCostCarriesTheClaimsEffort(t *testing.T) {
	// The quota estimate of a lane with a reading at both ends.
	stateRoot := t.TempDir()
	now := time.Now().UTC()
	window := func(used float64, seen time.Time) map[string]quota.Window {
		return map[string]quota.Window{"seven_day": {Used: used, ResetsAt: now.Add(48 * time.Hour), SeenAt: seen, Source: "test"}}
	}
	if err := quota.Write(stateRoot, "claude", window(0.20, now)); err != nil {
		t.Fatal(err)
	}
	start := quota.Snapshot{Pool: "claude", Windows: window(0.10, now.Add(-time.Hour))}
	claim := journal.Entry{Kind: lane.KindClaim, Fields: map[string]any{"harness": "claude", "model": "claude-sonnet-5-5", "size": "M", "effort": "high", "usage": start}}
	fields, res := map[string]any{}, doneResult{}
	recordCloseUsage(context.Background(), stateRoot, claim, []journal.Entry{claim}, "", true, fields, &res, io.Discard)
	if res.Cost == nil || res.Cost.Effort != "high" || fields["cost"].(quota.LaneCost).Effort != "high" {
		t.Errorf("estimate: cost = %+v, fields = %v", res.Cost, fields)
	}

	// The turns of a headless lane on a host with no pool.
	turns := []journal.Entry{
		claim,
		{Kind: quota.KindHeadlessTurn},
		{Kind: quota.KindTurnUsage, Fields: quota.TurnUsage{Session: "s", CostUSD: 0.5}.Fields()},
	}
	fields, res = map[string]any{}, doneResult{}
	recordTurnCost(claim, turns, "", true, fields, &res)
	if res.Cost == nil || res.Cost.Effort != "high" {
		t.Errorf("turns: cost = %+v", res.Cost)
	}
}
