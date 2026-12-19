package lane

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// HabitsEnv is the environment variable that forces the habit block on or off for every lane
// claimed from a session, over the adapter's brief.habits.
const HabitsEnv = "HYPERION_HABITS"

// What a lane's habit block does, as brief.habits and HYPERION_HABITS name it, and as the
// claim journals what the lane ran. HabitsAB is only a setting: it splits lanes by their item.
const (
	HabitsOn  = "on"
	HabitsOff = "off"
	HabitsAB  = "ab"
)

// HabitBlock is the short block of working habits some lanes get in their brief: five
// habits, each with its reason, in plain sentences with no emphasis (a session weighs every
// line of a brief alike). It lives here, in the binary, so the text a lane ran is the text
// of the version that claimed it, and so stats can compare lanes that had it with lanes
// that did not.
const HabitBlock = `Reuse existing code first. Search the repository for a function, type or helper that already does the job before writing a new one, because new code is more to review and more to keep in step.
Read a function's callers before changing it. A change that is right for the code in front of you can break a caller that you have not seen.
Never cut validation, error handling, security or anything the item asked for to make the change smaller or the tests pass. The reviewer cannot see what is missing, and the next failure lands on someone else.
Add one test for risky logic: the branch where a wrong answer would do harm or be hard to notice. One test of the risk is worth more than several of the happy path.
End with a message naming what was not checked. Saying where the check stops is how the reviewer knows where to look.`

// ValidHabitsSetting reports whether s is a value of brief.habits or HYPERION_HABITS.
func ValidHabitsSetting(s string) bool {
	switch s {
	case HabitsOn, HabitsOff, HabitsAB:
		return true
	}
	return false
}

// HabitVariant is the variant a lane on this item gets when nothing forces one: on for half
// of all item IDs and off for the rest, chosen by a hash of the ID alone. The same item gets
// the same variant on every claim, host and run.
func HabitVariant(itemID string) string {
	sum := sha256.Sum256([]byte(itemID))
	if sum[0]&1 == 1 {
		return HabitsOn
	}
	return HabitsOff
}

// ResolveHabits is the variant, HabitsOn or HabitsOff, a lane on the item runs: the
// environment's setting if there is one, else the adapter's, and for "ab" (or no setting) the
// item's own variant. A setting that is not on, off or ab is an error naming where it came
// from, never a silent fallback that would skew the comparison.
func ResolveHabits(itemID, adapterSetting, envSetting string) (string, error) {
	for _, s := range []struct{ name, val string }{{HabitsEnv, envSetting}, {"brief.habits", adapterSetting}} {
		v := strings.ToLower(strings.TrimSpace(s.val))
		if v == "" {
			continue
		}
		if !ValidHabitsSetting(v) {
			return "", fmt.Errorf("%s must be %s, %s or %s, got %q", s.name, HabitsOn, HabitsOff, HabitsAB, s.val)
		}
		if v == HabitsAB {
			break
		}
		return v, nil
	}
	return HabitVariant(itemID), nil
}

// writeHabits writes the habit block as a section of the brief, for a lane whose variant is on.
func writeHabits(b *strings.Builder, in BriefInput) {
	if in.Lane.Habits != HabitsOn {
		return
	}
	b.WriteString("\n## Working habits\n\n")
	for _, l := range strings.Split(HabitBlock, "\n") {
		b.WriteString("- " + l + "\n")
	}
}
