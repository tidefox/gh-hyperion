//go:build unix

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// hangEnv makes the test binary, run as hyp, a command that hangs.
const hangEnv = "HYP_TEST_HANG"

// Before TestMain, which would run the tests again.
func init() {
	if os.Getenv(hangEnv) != "" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
}

func TestLongLimit(t *testing.T) {
	const m = time.Minute
	for _, c := range []struct {
		name        string
		turn, slots int
		want        time.Duration
	}{
		{"defaults", 30, 0, 125 * m},
		{"defaults with slots", 30, 1, 185 * m},
		{"long turns", 90, 0, 195 * m},
		// A rebase may wait and check twice each, 6 hours, and then has its push to do.
		{"long turns with slots", 90, 1, 375 * m},
	} {
		a := &adapter.Adapter{}
		a.Deadlines.LaneTurnMinutes, a.Host.VerifySlots = c.turn, c.slots
		got := longLimit(a)
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
		checks := 2 * time.Duration(c.turn) * m
		if c.slots > 0 {
			checks *= 2
		}
		if got < checks+pushTimeout || got < longTimeout {
			t.Errorf("%s: %s does not cover %s of waits and checks and the push", c.name, got, checks)
		}
	}
}

func TestForemanGivesAPushTheProjectsLimit(t *testing.T) {
	r := newRunEnv(t)
	// lane_turn_minutes = 90 in the main checkout's adapter, and verify_slots = 1 on the host,
	// written into the home that already holds this test's trust.
	appendTo(t, filepath.Join(r.root, adapter.FileName), "\n[deadlines]\nlane_turn_minutes = 90\n")
	appendTo(t, filepath.Join(os.Getenv(home.Env), "acme-widgets.toml"), "[host]\nverify_slots = 1\n")
	head := r.commit(t)
	if _, err := r.jr.Append("acme-widgets", "PVTI_claim0102", lanerec.KindReviewerSkipped, map[string]any{"sha": head, "why": "off"}); err != nil {
		t.Fatal(err)
	}
	r.beat(t, hook.Beat{Event: "Stop", Time: r.now})

	limits := make(chan any, 1)
	foremanHyp = func(ctx context.Context, argv []string) (string, error) {
		if argv[0] == "push" {
			limits <- ctx.Value(longLimitKey{})
			return "", errors.New("refused by the fake")
		}
		return "", nil
	}
	out := r.foreman(t, "--once", "--claim=false", "--plan=false")
	if len(limits) != 1 {
		t.Fatalf("no push:\n%s", out)
	}
	if got := <-limits; got != 375*time.Minute {
		t.Errorf("limit %v", got)
	}
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func TestHungPushIsEnded(t *testing.T) {
	t.Setenv(hangEnv, "1")
	ctx := context.WithValue(context.Background(), longLimitKey{}, 200*time.Millisecond)
	start := time.Now()
	_, err := execHyp(ctx, []string{"push"})
	if err == nil || !strings.Contains(err.Error(), "timed out after 200ms") {
		t.Fatalf("err %v", err)
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Errorf("ended after %s", d)
	}
}
