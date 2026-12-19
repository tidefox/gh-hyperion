package stats

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func habitRun(t *testing.T, item, habits string, at time.Time, extra ...journal.Entry) LaneRun {
	t.Helper()
	claim := map[string]any{"branch": "feat/" + item}
	if habits != "" {
		claim["habits"] = habits
	}
	entries := append([]journal.Entry{{Time: at, Kind: lanerec.KindClaim, Fields: claim}}, extra...)
	runs := extractRuns("acme-widgets", item, entries, at.Add(24*time.Hour))
	if len(runs) != 1 {
		t.Fatalf("%s: %d runs", item, len(runs))
	}
	return runs[0]
}

func TestHabitsSplitMetricsByVariant(t *testing.T) {
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	h := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	push := func(m int, stray ...string) journal.Entry {
		f := map[string]any{"pr": 7}
		if stray != nil {
			s := make([]any, len(stray))
			for i, p := range stray {
				s[i] = p
			}
			f["stray_files"] = s
		}
		return journal.Entry{Time: h(m), Kind: lanerec.KindPush, Fields: f}
	}
	review := journal.Entry{Time: h(30), Kind: lanerec.KindReview, Fields: map[string]any{"pr": 7}}
	wake := journal.Entry{Time: h(20), Kind: lanerec.KindWake, Fields: map[string]any{"kind": "ci_failed"}}
	prePR := journal.Entry{Time: h(5), Kind: lanerec.KindPrePRFailed}

	runs := []LaneRun{
		habitRun(t, "a", "on", t0, push(10), review),                         // green first push
		habitRun(t, "b", "on", t0, push(10, "x.go", "y.go"), review),         // green, two stray files
		habitRun(t, "c", "off", t0, prePR, push(10), wake, push(25), review), // red first push, a wake, a pre_pr failure
		habitRun(t, "d", "off", t0, push(10), review),                        // green
		habitRun(t, "e", "", t0, push(10), wake, push(25), review),           // before the experiment: in neither
	}
	got := computeHabits(runs, nil, t0.Add(-time.Hour), t0.Add(24*time.Hour))

	if got.On.Lanes != 2 || got.Off.Lanes != 2 {
		t.Errorf("lanes on/off = %d/%d, want 2/2", got.On.Lanes, got.Off.Lanes)
	}
	if fp := got.On.FirstPush; fp.Evaluated != 2 || fp.Green != 2 {
		t.Errorf("on first push = %+v, want 2 of 2 green", fp)
	}
	if fp := got.Off.FirstPush; fp.Evaluated != 2 || fp.Green != 1 || fp.NotGreen != 1 {
		t.Errorf("off first push = %+v, want 1 of 2 green", fp)
	}
	if got.On.Wakes.Total != 0 || got.Off.Wakes.Total != 1 || got.Off.Wakes.PrePRFailed != 1 || got.On.Wakes.PrePRFailed != 0 {
		t.Errorf("wakes on/off = %+v / %+v", got.On.Wakes, got.Off.Wakes)
	}
	if got.On.StrayFiles != 2 || got.On.LanesWithStray != 1 || got.Off.StrayFiles != 0 {
		t.Errorf("stray files on/off = %d (%d lanes) / %d, want 2 (1 lane) / 0", got.On.StrayFiles, got.On.LanesWithStray, got.Off.StrayFiles)
	}
}

func TestHabitsStrayFilesCountTheLastPushInThePeriod(t *testing.T) {
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	stray := func(m int, n int) journal.Entry {
		s := make([]any, n)
		for i := range s {
			s[i] = "f.go"
		}
		return journal.Entry{Time: t0.Add(time.Duration(m) * time.Minute), Kind: lanerec.KindPush, Fields: map[string]any{"stray_files": s}}
	}
	r := habitRun(t, "a", "on", t0, stray(5, 3), stray(15, 1))
	if n := strayFiles(r, t0.Add(-time.Hour), t0.Add(time.Hour)); n != 1 {
		t.Errorf("last push had 1 stray file, got %d", n)
	}
	if n := strayFiles(r, t0.Add(-time.Hour), t0.Add(10*time.Minute)); n != 3 {
		t.Errorf("up to the first push, 3 stray files, got %d", n)
	}
}

func TestHabitsReportShowsAndOmitsTheSplit(t *testing.T) {
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	r := habitRun(t, "a", "on", t0)
	rep := Report{Habits: computeHabits([]LaneRun{r}, nil, t0.Add(-time.Hour), t0.Add(time.Hour))}

	var buf bytes.Buffer
	writeHabits(&buf, rep.Habits)
	out := buf.String()
	for _, want := range []string{"Habit block", "on  1 lanes", "off 0 lanes", "first-push green 0/0 (n/a)", "pre_pr_failed", "outside predicted paths"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report lacks %q:\n%s", want, out)
		}
	}
	buf.Reset()
	writeHabits(&buf, HabitStats{})
	if buf.Len() != 0 {
		t.Errorf("with no lane in the experiment the report prints %q", buf.String())
	}
	b, err := json.Marshal(rep)
	if err != nil || !strings.Contains(string(b), `"habits":{"on":{"lanes":1`) {
		t.Errorf("JSON = %s, %v", b, err)
	}
}
