package driver

import (
	"testing"
	"time"
)

func TestCodexIsSpecOnly(t *testing.T) {
	d, err := Get("codex")
	if err != nil {
		t.Fatal(err)
	}
	if !SpecOnly("codex") {
		t.Error("codex is not marked spec-only")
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
