package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

func TestBriefMeQuotaSummaryAndNeedsYou(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	poolsBody, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	multiBody, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "multi.toml"))
	if err != nil {
		t.Fatal(err)
	}
	// Halfway through the 168h week (84h until reset):
	// claude: weekly_share 0.70 -> pace 35%, window_reserve 0.20 -> limit 80%, per_lane 0.07, max_age 10m.
	weeklyReset := now.Add(84 * time.Hour)
	shortReset := now.Add(2 * time.Hour)
	fresh := now.Add(-2 * time.Minute)
	stale := now.Add(-15 * time.Minute)

	t.Run("unpaced when no pool configured", func(t *testing.T) {
		e := newNextEnv(t)
		setClaimClock(t, now)
		e.jr.Now = func() time.Time { return now }

		_, b := e.brief("--json", "--peek")
		if !b.Quota.Unpaced || len(b.Quota.Pools) != 0 {
			t.Fatalf("quota = %+v, want unpaced", b.Quota)
		}
		if len(b.Attention) != 0 {
			t.Fatalf("attention = %+v, want empty", b.Attention)
		}

		text, _ := e.brief("--peek")
		if !strings.Contains(text, "\nQuota\nunpaced\n") {
			t.Errorf("text brief lacks Quota/unpaced:\n%s", text)
		}
		md, _ := e.brief("--markdown", "--peek")
		if !strings.Contains(md, "\n## Quota\n\nunpaced\n") {
			t.Errorf("markdown brief lacks ## Quota/unpaced:\n%s", md)
		}
	})

	t.Run("one line per pool with use, pace, reset and lane headroom", func(t *testing.T) {
		e := newNextEnv(t)
		setClaimClock(t, now)
		e.jr.Now = func() time.Time { return now }
		writePoolsConfig(t, string(multiBody))

		// claude: 14% used vs 35% pace (21% behind) -> 3 lanes of headroom; 5h 10% used.
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.14, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		// agy: weekly_share 0.80 -> pace 40%, per_lane 0.06; 28% used (12% behind) -> 2 lanes of headroom.
		if err := quota.Write(e.jr.Root, "agy", map[string]quota.Window{
			"seven_day": {Used: 0.28, ResetsAt: weeklyReset, SeenAt: fresh, Source: "agy"},
			"five_hour": {Used: 0.20, ResetsAt: shortReset, SeenAt: fresh, Source: "agy"},
		}); err != nil {
			t.Fatal(err)
		}

		_, b := e.brief("--json", "--peek")
		if b.Quota.Unpaced || len(b.Quota.Pools) != 2 {
			t.Fatalf("quota = %+v, want 2 pools", b.Quota)
		}
		if len(b.Attention) != 0 {
			t.Fatalf("open pools must not add Needs you entries: %+v", b.Attention)
		}

		text, _ := e.brief("--peek")
		wantAgy := "agy: week 28% (12% behind pace, resets 2026-12-20T22:00:00Z), 5h 20% (resets 2026-12-17T12:00:00Z), 2 lanes of headroom"
		wantClaude := "claude: week 14% (21% behind pace, resets 2026-12-20T22:00:00Z), 5h 10% (resets 2026-12-17T12:00:00Z), 3 lanes of headroom"
		for _, want := range []string{wantAgy, wantClaude} {
			if !strings.Contains(text, want) {
				t.Errorf("text brief lacks %q:\n%s", want, text)
			}
		}
	})

	t.Run("closed gate appears in Needs you with reset time and no item", func(t *testing.T) {
		e := newNextEnv(t)
		setClaimClock(t, now)
		e.jr.Now = func() time.Time { return now }
		writePoolsConfig(t, string(poolsBody))

		// 43% used vs 35% pace -> 8% ahead of pace -> gate closed.
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.43, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}

		_, b := e.brief("--json", "--peek")
		if len(b.Quota.Pools) != 1 || b.Quota.Pools[0].Allowed || b.Quota.Pools[0].Headroom != 0 {
			t.Fatalf("quota = %+v, want closed pool", b.Quota)
		}
		if len(b.Attention) != 1 {
			t.Fatalf("attention = %+v, want 1 closed quota gate", b.Attention)
		}
		att := b.Attention[0]
		if att.Kind != "quota" || att.Item != "" || att.Ref != "" {
			t.Errorf("attention = %+v, want kind=quota with no item", att)
		}
		for _, want := range []string{"claims wait, nothing is broken", "weekly pace closed", weeklyReset.Format(time.RFC3339)} {
			if !strings.Contains(att.Why, want) {
				t.Errorf("attention.Why = %q, want %q", att.Why, want)
			}
		}

		text, _ := e.brief("--peek")
		for _, want := range []string{
			"quota: claude quota gate closed (claims wait, nothing is broken; weekly pace closed, resets 2026-12-20T22:00:00Z)",
			"claude: week 43% (8% ahead of pace, resets 2026-12-20T22:00:00Z), 5h 10% (resets 2026-12-17T12:00:00Z), 0 lanes of headroom (closed)",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("text brief lacks %q:\n%s", want, text)
			}
		}
	})

	t.Run("stale snapshot shows its age in Quota and Needs you", func(t *testing.T) {
		e := newNextEnv(t)
		setClaimClock(t, now)
		e.jr.Now = func() time.Time { return now }
		writePoolsConfig(t, string(poolsBody))

		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.14, ResetsAt: weeklyReset, SeenAt: stale, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: stale, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}

		_, b := e.brief("--json", "--peek")
		if len(b.Quota.Pools) != 1 || !b.Quota.Pools[0].Stale || b.Quota.Pools[0].StaleAge != "15m" || b.Quota.Pools[0].Allowed {
			t.Fatalf("quota = %+v, want stale 15m closed", b.Quota)
		}
		if len(b.Attention) != 1 || b.Attention[0].Kind != "quota" || !strings.Contains(b.Attention[0].Why, "stale (15m old)") {
			t.Fatalf("attention = %+v, want stale age in Needs you", b.Attention)
		}

		text, _ := e.brief("--peek")
		if !strings.Contains(text, "stale 15m old") {
			t.Errorf("text brief lacks stale age:\n%s", text)
		}
	})

	t.Run("fixture statusline snapshot and running lane reduce headroom", func(t *testing.T) {
		e := newNextEnv(t)
		// Fixture seven_day resets 2026-12-22T10:00:00Z (1797933600), five_hour resets 2026-12-17T13:00:00Z (1797512400).
		// At 2026-12-17T10:00:00Z, 120h remain of 168h -> elapsed = 48/168 = 2/7 -> pace = 0.70 * 2/7 = 20%.
		// Fixture seven_day used = 12.5% -> 7.5% behind pace -> 1 lane total; with 0 running -> 1 lane of headroom;
		// with 1 running lane -> 0 lanes of headroom (gate closed).
		setClaimClock(t, now)
		e.jr.Now = func() time.Time { return now }
		writePoolsConfig(t, string(poolsBody))

		raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "claude-statusline.json"))
		if err != nil {
			t.Fatal(err)
		}
		windows, err := quota.ParseClaude(strings.NewReader(string(raw)), fresh)
		if err != nil {
			t.Fatal(err)
		}
		if err := quota.Write(e.jr.Root, "claude", windows); err != nil {
			t.Fatal(err)
		}

		_, b := e.brief("--json", "--peek")
		if len(b.Quota.Pools) != 1 || !b.Quota.Pools[0].Allowed || b.Quota.Pools[0].Headroom != 1 {
			t.Fatalf("with 0 running: quota = %+v, want allowed headroom=1", b.Quota)
		}
		wantLine := "claude: week 12.5% (7.5% behind pace, resets 2026-12-22T10:00:00Z), 5h 37.5% (resets 2026-12-17T13:00:00Z), 1 lane of headroom"
		if b.Quota.Pools[0].Line != wantLine {
			t.Errorf("line =\n  %q\nwant:\n  %q", b.Quota.Pools[0].Line, wantLine)
		}

		// With 1 running lane on the board, adding another lane crosses the 20% pace line.
		e.setItems(boardIssue("PVTI_run", "In progress", "feat: running", "", "P1", "1", 9))
		_, b = e.brief("--json", "--peek")
		if len(b.Quota.Pools) != 1 || b.Quota.Pools[0].Allowed || b.Quota.Pools[0].Headroom != 0 {
			t.Fatalf("with 1 running: quota = %+v, want closed headroom=0", b.Quota)
		}
		if len(b.Attention) != 1 || b.Attention[0].Kind != "quota" || !strings.Contains(b.Attention[0].Why, "2026-12-22T10:00:00Z") {
			t.Fatalf("with 1 running: attention = %+v, want quota gate closed with reset", b.Attention)
		}
	})

	t.Run("window reserve closed appears in Needs you with short reset", func(t *testing.T) {
		e := newNextEnv(t)
		setClaimClock(t, now)
		e.jr.Now = func() time.Time { return now }
		writePoolsConfig(t, string(poolsBody))

		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.10, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.76, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource}, // 0.76 + 0.07 = 0.83 > 0.80
		}); err != nil {
			t.Fatal(err)
		}

		_, b := e.brief("--json", "--peek")
		if len(b.Attention) != 1 || b.Attention[0].Kind != "quota" {
			t.Fatalf("attention = %+v, want 1 quota entry", b.Attention)
		}
		for _, want := range []string{"claims wait, nothing is broken", "window reserve closed", shortReset.Format(time.RFC3339)} {
			if !strings.Contains(b.Attention[0].Why, want) {
				t.Errorf("attention.Why = %q, want %q", b.Attention[0].Why, want)
			}
		}
	})
}
