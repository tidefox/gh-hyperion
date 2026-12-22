package foreman

import (
	"slices"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// A headless lane's launch is the runner, with no --session-id: its failure wake must still
// get a new session, which the runner reads from the record.
func TestRecordFreshSessionOfAHeadlessLane(t *testing.T) {
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := lane.Headless(lane.Info{
		Project: "acme-widgets", Item: "PVTI_1", Harness: "claude", Session: "old-session",
		Root: t.TempDir(), Worktree: t.TempDir(),
	}, "/usr/local/bin/hyp")
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	if err := RecordFreshSession(jr, rec.Project, rec.Item); err != nil {
		t.Fatal(err)
	}
	got, err := lanerec.ReadState(jr, rec.Project, rec.Item)
	if err != nil {
		t.Fatal(err)
	}
	if got.Session == "old-session" || got.Session == "" || !slices.Equal(got.Launch.Argv, rec.Launch.Argv) {
		t.Errorf("session = %q, argv = %v", got.Session, got.Launch.Argv)
	}
}
