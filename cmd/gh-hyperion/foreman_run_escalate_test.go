//go:build unix

package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// A routed lane that fails the same way again moves up a model class and starts afresh.
func TestForemanRunEscalatesARoutedHeadlessLane(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	setClaimClock(t, now)
	e := claimRoutedLaneEnv(t, "auto")
	rec := e.info
	rec.Runner = lanerec.RunnerHeadless
	if err := lanerec.WriteState(e.jr, rec); err != nil {
		t.Fatal(err)
	}
	at := now
	clock = func() time.Time { return at }
	e.jr.Now = clock
	oldSleep, oldHyp, oldReopen := foremanSleep, foremanHyp, foremanReopen
	t.Cleanup(func() { foremanSleep, foremanHyp, foremanReopen = oldSleep, oldHyp, oldReopen })
	foremanSleep = func(context.Context, time.Duration) error { return errors.New("over") }
	foremanHyp = func(_ context.Context, argv []string) (string, error) {
		code, out, errb := hyp(argv...)
		if code != 0 {
			return "", errors.New(errb)
		}
		return out, nil
	}
	var fresh []bool
	foremanReopen = func(_, _, _ string, f bool) error { fresh = append(fresh, f); return nil }

	run := func() string {
		t.Helper()
		e.pushed(t, e.commit(t), 7) // the fake pull request is red
		at = at.Add(10 * time.Minute)
		e.beat(t, hook.Beat{Event: "Stop", Time: at})
		code, out, errb := hyp("foreman", "run", "-C", e.root, "--plan=false", "--claim=false", "--once")
		if code != 0 {
			t.Fatalf("foreman run: code %d, out %q, stderr %q", code, out, errb)
		}
		return out
	}
	out := run()
	if got, err := lanerec.ReadState(e.jr, "acme-widgets", e.info.Item); err != nil || got.ModelClass != "small" || len(fresh) != 1 {
		t.Fatalf("first red run: %+v, %v, reopens %v:\n%s", got, err, fresh, out)
	}
	out = run()
	got, err := lanerec.ReadState(e.jr, "acme-widgets", e.info.Item)
	if err != nil || got.ModelClass != "medium" || got.Model != "claude-sonnet-5-5" {
		t.Fatalf("second red run: record %+v, %v:\n%s", got, err, out)
	}
	if len(fresh) != 2 || !fresh[1] {
		t.Errorf("reopens %v, want a fresh session for the new model:\n%s", fresh, out)
	}
}
