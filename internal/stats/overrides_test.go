package stats

import (
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func TestOverridesAreCounted(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 12, 15, h, 0, 0, 0, time.UTC) }
	e := func(h int, kind string) journal.Entry { return journal.Entry{Time: at(h), Kind: kind} }
	runs := []LaneRun{
		{Entries: []journal.Entry{e(9, lanerec.KindClaim), e(10, lanerec.KindNeedsYou), e(11, lanerec.KindOverride), e(12, lanerec.KindNeedsYou), e(13, lanerec.KindOverride)}},
		{Entries: []journal.Entry{e(9, lanerec.KindClaim), e(14, lanerec.KindOverride), e(23, lanerec.KindOverride)}},
	}
	ws := computeWakes(runs, at(0), at(22))
	if ws.Overrides != 3 {
		t.Fatalf("overrides = %d, want 3 (one is outside the period)", ws.Overrides)
	}
	if ws.NeedsYou != 2 {
		t.Errorf("needs_you = %d, want 2: an override is not a Needs you", ws.NeedsYou)
	}

	var sb strings.Builder
	r := Report{Project: "acme-widgets", Repo: "acme/widgets", Since: at(0), Until: at(22), Wakes: ws}
	if err := Format(&sb, r); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sb.String(), "3 overrides") {
		t.Errorf("the text report does not count overrides:\n%s", sb.String())
	}
}
