package foreman

import (
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// conflicted is a failed rebase onto the base commit onto. Git's output names the files and
// the lane's own commit, so it reads the same for every conflict in those files.
func conflicted(min int, kind, onto string) journal.Entry {
	return entry(min, lanerec.KindRebaseFailed, "failure_kind", kind, "onto", onto,
		"output", "CONFLICT (content): Merge conflict in CHANGELOG.md\nerror: could not apply 3510d64... feat: add widget")
}

func TestSecondConflictInTheSameFile(t *testing.T) {
	const a, b, c = "aaaaaaa1", "bbbbbbb2", "ccccccc3"
	wakeEntry := func(min int, kind string) journal.Entry { return entry(min, "wake", "failure_kind", kind) }
	push := func(min int) journal.Entry { return entry(min, lanerec.KindPush, "sha", "abc123") }
	rebased := func(min int) journal.Entry { return entry(min, lanerec.KindRebase, "sha", "abc123") }
	k := watch.KindConflict
	first := []journal.Entry{entry(0, "claim"), conflicted(1, k, a), wakeEntry(2, k)}
	after := func(es ...journal.Entry) []journal.Entry { return append(first[:len(first):len(first)], es...) }

	for _, tc := range []struct {
		name    string
		kind    string
		entries []journal.Entry
		action  string
		reason  string
	}{
		{"resolved, pushed, base moved", k, after(push(3), conflicted(4, k, b)), Wake, "wake 2 of 2 for conflict"},
		{"pushed by hyp rebase", k, after(rebased(3), conflicted(4, k, b)), Wake, "wake 2 of 2 for conflict"},
		{"nothing pushed, base moved", k, after(conflicted(4, k, b)), NeedsYou, "same failure twice"},
		{"pushed only after it came back", k, after(conflicted(3, k, b), push(4)), NeedsYou, "same failure twice"},
		{"pushed, same base", k, after(push(3), conflicted(4, k, a)), NeedsYou, "same failure twice"},
		{"third conflict", k, after(push(3), conflicted(4, k, b), wakeEntry(5, k), push(6), conflicted(7, k, c)),
			NeedsYou, "2 of 2 wakes for conflict are used"},
		{"another kind", KindVerifyFailed, []journal.Entry{entry(0, "claim"), conflicted(1, KindVerifyFailed, a),
			wakeEntry(2, KindVerifyFailed), push(3), conflicted(4, KindVerifyFailed, b)}, NeedsYou, "same failure twice"},
	} {
		d, err := Decide(tc.entries, tc.kind)
		if err != nil || d.Action != tc.action || d.Reason != tc.reason {
			t.Errorf("%s: %+v, %v; want %s, %q", tc.name, d, err, tc.action, tc.reason)
		}
	}
}
