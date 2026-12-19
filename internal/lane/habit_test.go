package lane

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

func TestHabitBlockHasTheFiveHabitsWithReasons(t *testing.T) {
	lines := strings.Split(HabitBlock, "\n")
	if len(lines) != 5 {
		t.Fatalf("the habit block has %d habits, want 5:\n%s", len(lines), HabitBlock)
	}
	for i, start := range []string{
		"Reuse existing code first.",
		"Read a function's callers before changing it.",
		"Never cut validation, error handling, security or anything the item asked for",
		"Add one test for risky logic",
		"End with a message naming what was not checked.",
	} {
		if !strings.HasPrefix(lines[i], start) {
			t.Errorf("habit %d = %q, want it to start %q", i+1, lines[i], start)
		}
		if len(strings.Split(lines[i], ". ")) < 2 {
			t.Errorf("habit %d gives no reason: %q", i+1, lines[i])
		}
	}
	if strings.ContainsAny(HabitBlock, "*_`#") || regexp.MustCompile(`\b[A-Z]{3,}\b`).MatchString(HabitBlock) {
		t.Errorf("the habit block uses emphasis or capitals for stress:\n%s", HabitBlock)
	}
}

func TestHabitVariantIsStableAndSplitsItems(t *testing.T) {
	on := 0
	const n = 400
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("PVTI_item%d", i)
		v := HabitVariant(id)
		if v != HabitVariant(id) {
			t.Fatalf("%s got two variants", id)
		}
		switch v {
		case HabitsOn:
			on++
		case HabitsOff:
		default:
			t.Fatalf("variant %q is neither on nor off", v)
		}
	}
	if on < n*40/100 || on > n*60/100 {
		t.Errorf("%d of %d items got the block, want about half", on, n)
	}
	// Pinned values: a change to the hash would move lanes between the sides mid-experiment.
	for id, want := range map[string]string{"PVTI_a": HabitsOff, "PVTI_c": HabitsOn, "PVTI_lAHOCVZn7s4Bky6nzhS-myI": HabitsOn} {
		if got := HabitVariant(id); got != want {
			t.Errorf("HabitVariant(%q) = %s, want %s", id, got, want)
		}
	}
}

func TestResolveHabitsForcesBeatTheHash(t *testing.T) {
	var onID, offID string
	for i := 0; onID == "" || offID == ""; i++ {
		id := fmt.Sprintf("item-%d", i)
		if HabitVariant(id) == HabitsOn {
			onID = id
		} else {
			offID = id
		}
	}
	for _, c := range []struct {
		name         string
		id, ad, env  string
		want         string
		wantErrAbout string
	}{
		{"no setting follows the hash, on", onID, "", "", HabitsOn, ""},
		{"no setting follows the hash, off", offID, "", "", HabitsOff, ""},
		{"ab follows the hash", offID, "ab", "", HabitsOff, ""},
		{"adapter forces on", offID, "on", "", HabitsOn, ""},
		{"adapter forces off", onID, "off", "", HabitsOff, ""},
		{"env forces on", offID, "", "on", HabitsOn, ""},
		{"env forces off over the adapter", onID, "on", " OFF ", HabitsOff, ""},
		{"env ab undoes an adapter force", offID, "on", "ab", HabitsOff, ""},
		{"a bad env value is an error", onID, "", "maybe", "", HabitsEnv},
		{"a bad adapter value is an error", onID, "sometimes", "", "", "brief.habits"},
	} {
		got, err := ResolveHabits(c.id, c.ad, c.env)
		if c.wantErrAbout != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErrAbout) {
				t.Errorf("%s: err = %v, want one naming %s", c.name, err, c.wantErrAbout)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s: = %q, %v; want %q", c.name, got, err, c.want)
		}
	}
}

func TestBriefCarriesTheHabitBlockOnlyForTheOnVariant(t *testing.T) {
	for _, operator := range []bool{false, true} {
		in := layoutInput(operator)
		in.Lane.Habits = HabitsOn
		with := Brief(in)
		sec := section(t, with, "Working habits")
		for _, l := range strings.Split(HabitBlock, "\n") {
			if !strings.Contains(sec, l) {
				t.Errorf("operator=%v: the section lacks %q", operator, l)
			}
		}
		if strings.Index(with, "## Working habits") > strings.Index(with, "## Limits of this lane") {
			t.Errorf("operator=%v: habits come after the limits", operator)
		}
		for _, v := range []string{HabitsOff, ""} {
			in.Lane.Habits = v
			if without := Brief(in); strings.Contains(without, "Working habits") || strings.Contains(without, "Reuse existing code") {
				t.Errorf("operator=%v variant %q: the brief carries the habit block", operator, v)
			}
		}
	}
}
