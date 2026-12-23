package view

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/usage"
)

var fixtureNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// stateDir copies the fixture state directory (testdata/view/state) into a temporary one, so
// a test may change it.
func stateDir(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	src := filepath.Join("..", "..", "testdata", "view", "state")
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o700)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func fixturePools(t *testing.T) usage.Config {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "view", "pools.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := usage.ParseConfig(b, "pools.toml")
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func options(t *testing.T, root string) Options {
	return Options{Root: root, Project: "acme-widgets", Usage: fixturePools(t), Now: fixtureNow}
}

func build(t *testing.T, o Options) View {
	t.Helper()
	v, err := Build(o)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func ids(items []Item) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func TestBuildGroupsItemsByStage(t *testing.T) {
	v := build(t, options(t, stateDir(t)))
	if len(v.Problems) != 0 {
		t.Fatalf("problems on a clean fixture: %v", v.Problems)
	}
	want := []struct {
		name string
		ids  []string
	}{
		{"Needs you", []string{"PVTI_v1"}},
		{"Working", []string{"PVTI_v2", "PVTI_v3"}},
		{"In review", []string{"PVTI_v4"}},
		{"Ready", []string{"PVTI_v5", "PVTI_v6"}},
		{"Inbox", []string{"PVTI_v7"}},
	}
	if len(v.Groups) != len(want) {
		t.Fatalf("got %d groups, want %d: %+v", len(v.Groups), len(want), v.Groups)
	}
	for i, w := range want {
		if v.Groups[i].Name != w.name || !reflect.DeepEqual(ids(v.Groups[i].Items), w.ids) {
			t.Errorf("group %d = %s %v, want %s %v", i, v.Groups[i].Name, ids(v.Groups[i].Items), w.name, w.ids)
		}
	}
	// Done is a column, not a group.
	if g, ok := v.Group("done"); ok {
		t.Errorf("Done must not be a group: %+v", g)
	}
}

func TestBuildListsEveryBoardColumn(t *testing.T) {
	v := build(t, options(t, stateDir(t)))
	var names []string
	for _, c := range v.Columns {
		names = append(names, c.Status)
	}
	want := []string{"Inbox", "Ready", "In progress", "In review", "Needs you", "Done"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("columns = %v, want %v", names, want)
	}
	done := v.Columns[5]
	if !reflect.DeepEqual(ids(done.Items), []string{"PVTI_v8"}) {
		t.Errorf("Done column = %v", ids(done.Items))
	}
}

func TestBuildCardCarriesTierAgeAndPullRequest(t *testing.T) {
	v := build(t, options(t, stateDir(t)))
	g, _ := v.Group("In review")
	it := g.Items[0]
	if it.Tier != "S" || it.Lane != "4" || it.AgeSeconds == nil || *it.AgeSeconds != 302400 {
		t.Errorf("card = %+v", it)
	}
	if it.PR == nil || it.PR.PR != 41 || it.PR.Verdict != "green" {
		t.Errorf("pull request = %+v", it.PR)
	}
	if ready, _ := v.Group("Ready"); ready.Items[0].PR != nil {
		t.Errorf("an item with no lane has a pull request: %+v", ready.Items[0].PR)
	}
}

func TestBuildLaneStates(t *testing.T) {
	v := build(t, options(t, stateDir(t)))
	got := map[string]string{}
	for _, l := range v.Lanes {
		got[l.Item] = l.State
	}
	want := map[string]string{
		"PVTI_v1": LaneNeedsYou,
		"PVTI_v2": LaneOperator,
		"PVTI_v3": LaneParked,
		"PVTI_v4": LaneInReview,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lane states = %v, want %v", got, want)
	}
	var v2, v3 Lane
	for _, l := range v.Lanes {
		switch l.Item {
		case "PVTI_v2":
			v2 = l
		case "PVTI_v3":
			v3 = l
		}
	}
	if v2.Heartbeat == nil || v2.Heartbeat.Tool != "Edit" || v2.Harness != "claude" || v2.Last == nil || v2.Last.Kind != "wake" {
		t.Errorf("lane 2 = %+v", v2)
	}
	if v3.Parked == nil || v3.Parked.Pool != "claude" || !v3.Parked.ResetAt.Equal(time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("lane 3 park = %+v", v3.Parked)
	}
}

// A lane the board has put in Needs you is never drawn as working, however fresh its
// heartbeat: the status decides.
func TestLaneStateFollowsTheBoardNotTheHeartbeat(t *testing.T) {
	if got := laneState("Needs you", false, true); got != LaneNeedsYou {
		t.Errorf("Needs you with an operator lane = %s", got)
	}
	if got := laneState("In progress", true, false); got != LaneParked {
		t.Errorf("parked = %s", got)
	}
	if got := laneState("In progress", false, false); got != LaneWorking {
		t.Errorf("plain = %s", got)
	}
}

func TestBuildQuotaPerPool(t *testing.T) {
	v := build(t, options(t, stateDir(t)))
	if v.Quota.Unpaced || len(v.Quota.Pools) != 1 {
		t.Fatalf("quota = %+v", v.Quota)
	}
	p := v.Quota.Pools[0]
	if p.Pool != "claude" || p.Harness != "claude" || p.Running != 4 || len(p.Windows) != 2 {
		t.Errorf("pool = %+v", p)
	}
	if !strings.HasPrefix(p.Line, "claude: ") {
		t.Errorf("line = %q", p.Line)
	}
}

func TestBuildUnpacedWithoutPools(t *testing.T) {
	o := options(t, stateDir(t))
	o.Usage = usage.Config{}
	v := build(t, o)
	if !v.Quota.Unpaced || len(v.Quota.Pools) != 0 {
		t.Errorf("quota = %+v", v.Quota)
	}
}

func TestBuildEventsNewestFirstAndMarkedNewSinceTheBrief(t *testing.T) {
	v := build(t, options(t, stateDir(t)))
	if !v.LastBrief.Equal(time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("last brief = %v", v.LastBrief)
	}
	for i := 1; i < len(v.Events); i++ {
		if v.Events[i].Time.After(v.Events[i-1].Time) {
			t.Fatalf("events are not newest first: %+v", v.Events)
		}
	}
	if len(v.Events) != 12 || v.Events[0].Item != "PVTI_v3" || v.Events[0].Kind != EventParked || v.Events[2].Kind != "claimed" || v.Events[2].Detail != "operator-run" {
		t.Fatalf("events = %+v", v.Events)
	}
	for _, e := range v.Events {
		if want := e.Time.After(v.LastBrief); e.New != want {
			t.Errorf("event %s at %v: New = %v", e.Kind, e.Time, e.New)
		}
	}
	// The claim of PVTI_v4 (05:00) came before the brief at 08:00; the one of PVTI_v1 (06:00) too.
	var old int
	for _, e := range v.Events {
		if !e.New {
			old++
		}
	}
	if old == 0 {
		t.Errorf("no event is older than the last brief: %+v", v.Events)
	}
}

func TestBuildLimitsEvents(t *testing.T) {
	o := options(t, stateDir(t))
	o.Events = 2
	if n := len(build(t, o).Events); n != 2 {
		t.Errorf("got %d events, want 2", n)
	}
	o.Events = -1
	if n := len(build(t, o).Events); n != 0 {
		t.Errorf("got %d events, want none", n)
	}
}

func TestBuildNeverBeenBriefedMarksEverythingNew(t *testing.T) {
	root := stateDir(t)
	if err := os.Remove(filepath.Join(root, "acme-widgets", "operator-brief.json")); err != nil {
		t.Fatal(err)
	}
	v := build(t, options(t, root))
	if !v.LastBrief.IsZero() {
		t.Errorf("last brief = %v", v.LastBrief)
	}
	for _, e := range v.Events {
		if !e.New {
			t.Errorf("event %+v is not new with no brief ever taken", e)
		}
	}
}

func TestSnapshotAgeAndStale(t *testing.T) {
	o := options(t, stateDir(t))
	v := build(t, o)
	if !v.Snapshot.Present || v.Snapshot.Age != time.Minute || v.Snapshot.Stale {
		t.Errorf("fresh snapshot = %+v", v.Snapshot)
	}
	o.Now = fixtureNow.Add(30 * time.Minute)
	v = build(t, o)
	if !v.Snapshot.Stale || v.Snapshot.Age != 31*time.Minute {
		t.Errorf("old snapshot = %+v", v.Snapshot)
	}
	o.StaleAfter = time.Hour
	if build(t, o).Snapshot.Stale {
		t.Error("a snapshot inside the caller's limit is stale")
	}
}

// With no foreman there is no snapshot: the View still builds from the journals and the
// usage files, and says so. This is the case that must not blank the screen.
func TestBuildWithoutSnapshotStillShowsJournalsAndQuota(t *testing.T) {
	root := stateDir(t)
	if err := os.Remove(filepath.Join(root, "acme-widgets", "snapshot.json")); err != nil {
		t.Fatal(err)
	}
	v := build(t, options(t, root))
	if v.Snapshot.Present || !v.Snapshot.Stale {
		t.Errorf("snapshot = %+v", v.Snapshot)
	}
	if len(v.Problems) != 1 || !strings.Contains(v.Problems[0], "no board snapshot") {
		t.Errorf("problems = %v", v.Problems)
	}
	if len(v.Groups) != 5 || len(v.Columns) != 6 {
		t.Errorf("groups %d, columns %d", len(v.Groups), len(v.Columns))
	}
	for _, g := range v.Groups {
		if len(g.Items) != 0 || g.Items == nil {
			t.Errorf("group %s items = %#v", g.Name, g.Items)
		}
	}
	if len(v.Events) == 0 || len(v.Quota.Pools) != 1 {
		t.Errorf("events %d, pools %d", len(v.Events), len(v.Quota.Pools))
	}
}

func TestBuildRefusesASnapshotNewerThanItReads(t *testing.T) {
	root := stateDir(t)
	p := filepath.Join(root, "acme-widgets", "snapshot.json")
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), `"version": 1`, `"version": 99`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	v := build(t, options(t, root))
	if v.Snapshot.Present || len(v.Problems) == 0 || !strings.Contains(v.Problems[0], "newer") {
		t.Errorf("snapshot %+v, problems %v", v.Snapshot, v.Problems)
	}
}

// A snapshot of another project must not be drawn as this one's.
func TestBuildRefusesAnotherProjectsSnapshot(t *testing.T) {
	root := stateDir(t)
	p := filepath.Join(root, "acme-widgets", "snapshot.json")
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), `"project": "acme-widgets"`, `"project": "other"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	v := build(t, options(t, root))
	if v.Snapshot.Present || len(v.Lanes) != 0 || len(v.Problems) == 0 {
		t.Errorf("snapshot %+v, lanes %d, problems %v", v.Snapshot, len(v.Lanes), v.Problems)
	}
}

// A damaged journal is a problem named in the View; it never reads as a shorter journal and
// never takes the groups with it.
func TestBuildNamesADamagedJournalAndKeepsTheRest(t *testing.T) {
	root := stateDir(t)
	f, err := os.OpenFile(filepath.Join(root, "acme-widgets", "PVTI_v5.jsonl"), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("not json\n")
	f.Close()
	v := build(t, options(t, root))
	if len(v.Groups[0].Items) != 1 || len(v.Quota.Pools) != 1 {
		t.Errorf("groups or quota lost: %+v", v.Groups)
	}
	if len(v.Events) != 0 {
		t.Errorf("events read from a damaged set of journals: %+v", v.Events)
	}
	if len(v.Problems) != 1 || !strings.Contains(v.Problems[0], "journals") {
		t.Errorf("problems = %v", v.Problems)
	}
}

func TestBuildShowsAHaltedForeman(t *testing.T) {
	root := stateDir(t)
	if err := os.WriteFile(filepath.Join(root, "acme-widgets", "foreman.halt"), []byte(`{"since":"2026-12-20T11:00:00Z","reason":"ci is down"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	v := build(t, options(t, root))
	if v.Foreman.Halted == nil || v.Foreman.Halted.Reason != "ci is down" || v.Foreman.Paused != nil {
		t.Errorf("foreman = %+v", v.Foreman)
	}
}

func TestBuildRefusesAProjectNameThatIsNotAPathPart(t *testing.T) {
	o := options(t, stateDir(t))
	o.Project = "../elsewhere"
	if _, err := Build(o); err == nil {
		t.Error("a project name with a slash was accepted")
	}
	o.Project = ""
	if _, err := Build(o); err == nil {
		t.Error("an empty project was accepted")
	}
}

// Build reads files and nothing else: it must not need a gh, a token or a network.
func TestBuildNeedsNoNetworkOrCredential(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	if v := build(t, options(t, stateDir(t))); len(v.Groups) != 5 || len(v.Problems) != 0 {
		t.Errorf("groups %d, problems %v", len(v.Groups), v.Problems)
	}
}
