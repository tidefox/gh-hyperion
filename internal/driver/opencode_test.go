package driver

import (
	"testing"
	"time"
)

func TestOpenCodeIsSpecOnly(t *testing.T) {
	d, err := Get("opencode")
	if err != nil {
		t.Fatal(err)
	}
	if !SpecOnly("opencode") {
		t.Error("opencode is not marked spec-only")
	}
	for _, name := range []string{"claude", "agy", "no-such-harness"} {
		if SpecOnly(name) {
			t.Errorf("%s is marked spec-only", name)
		}
	}
	// Nothing that was not seen working is claimed.
	if c := d.Caps(); c.Headless || c.Reviewer || c.Token || c.Settings || c.StopHook {
		t.Errorf("caps claim too much: %+v", c)
	}
	if d.UsagePoll() != nil {
		t.Errorf("a quota source is reported: %v", d.UsagePoll())
	}
	if _, ok := d.DetectLimit([]string{"rate limit reached, resets in 2h"}, time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)); ok {
		t.Error("a limit message was made up")
	}
}
