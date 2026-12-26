package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/gittest"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

func TestMain(m *testing.M) {
	pulseEvery = time.Millisecond // talkDeliver waits out each pulse
	gittest.ClearEnv()
	os.Exit(m.Run())
}

// opened is a Model as it opens: the first View taken and the cursor not moved after.
func opened(t *testing.T, v view.View, o Options) Model {
	t.Helper()
	o.Theme = NewTheme(PlainGlyphs())
	if o.Now == nil {
		o.Now = func() time.Time { return testNow }
	}
	m := New(o)
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: 100, Height: 30})
	return send(m, viewMsg{v: v, changed: true})
}

func TestListGroupsAreNeedsYouWorkingAndUpNext(t *testing.T) {
	v := testView()
	v.Groups[2].Items = []view.Item{{ID: "PVTI_v1", Ref: "acme/widgets#16", Title: "feat: in review", Status: "In review", Lane: "4"}}
	v.Groups[4].Items = []view.Item{{ID: "PVTI_i1", Ref: "acme/widgets#17", Title: "feat: only an idea", Status: "Inbox"}}
	out := plain(opened(t, v, Options{}))
	at := func(s string) int { return strings.Index(out, s) }
	for name, n := range map[string]int{"Needs you": 1, "Working": 3, "Up next": 1} {
		if !hasHeader(out, name, n) {
			t.Errorf("screen lacks the header %q with %d:\n%s", name, n, out)
		}
	}
	if !(at("Needs you") < at("Working") && at("Working") < at("feat: in review") && at("feat: in review") < at("Up next")) {
		t.Errorf("wrong order:\n%s", out)
	}
	if at("only an idea") >= 0 {
		t.Errorf("an Inbox item is on the list:\n%s", out)
	}

	v.Groups[0].Items = nil
	if out := plain(opened(t, v, Options{})); hasHeader(out, "Needs you", 0) || hasHeader(out, "Needs you", 1) {
		t.Errorf("an empty group is drawn:\n%s", out)
	}
}

func TestOpensOnNeedsYouElseTheFirstWorkingLane(t *testing.T) {
	if got := selectedID(t, opened(t, testView(), Options{})); got != "PVTI_n1" {
		t.Errorf("opened on %q", got)
	}
	v := testView()
	v.Groups[0].Items = nil
	v.Groups[1].Items[0].Lane = "" // in progress with no lane: not a working lane
	if got := selectedID(t, opened(t, v, Options{})); got != "PVTI_w2" {
		t.Errorf("opened on %q", got)
	}
	// An empty first View does not use up the opening.
	m := opened(t, view.View{}, Options{})
	m = send(m, viewMsg{v: testView(), changed: true})
	if got := selectedID(t, m); got != "PVTI_n1" {
		t.Errorf("after an empty view: %q", got)
	}
	// A later View does not move the cursor back.
	m = press(m, "down", "down")
	m = send(m, viewMsg{v: testView(), changed: true})
	if got := selectedID(t, m); got != "PVTI_w1" {
		t.Errorf("a reload moved the cursor to %q", got)
	}
}

// asked is a Model over a state directory where PVTI_n1 has asked a question, with cfg as the
// config directory, after the list has read the lanes.
func asked(t *testing.T, cfg string, at time.Time) Model {
	t.Helper()
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	jr.Now = func() time.Time { return at }
	if _, err := jr.Append("acme-widgets", "PVTI_n1", lanerec.KindNeedsYou,
		map[string]any{"failure_kind": "ruling", "reason": "which cache should widgets use?"}); err != nil {
		t.Fatal(err)
	}
	m := opened(t, testView(), Options{ConfigDir: cfg, Lanes: LaneLogs(jr.Root, "acme-widgets")})
	m.busy = false // opened dropped the command that reads the lanes
	return run(m, m.pollRows())
}

func TestNewStaysUntilTheOperatorOpensTheLane(t *testing.T) {
	cfg := t.TempDir()
	at := testNow.Add(-time.Hour)
	file := filepath.Join(cfg, "ui-seen-acme-widgets.json")

	m := asked(t, cfg, at)
	// "new" stands where the age would until the lane is opened; then the age is the wait's.
	isNew := func(m Model) bool { return regexp.MustCompile(`fix: widget cache +new\b`).MatchString(plain(m)) }
	if !isNew(m) || !strings.Contains(plain(m), "which cache") {
		t.Fatalf("not new, or no question:\n%s", plain(m))
	}
	// Selecting, peeking and moving away are not opening.
	m = press(m, " ", " ", "down", "down", "up", "up")
	if _, err := os.Stat(file); err == nil || !isNew(m) {
		t.Fatalf("seen without being opened:\n%s", plain(m))
	}
	m = press(m, "enter", "esc")
	if isNew(m) || !regexp.MustCompile(`fix: widget cache +1h\b`).MatchString(plain(m)) {
		t.Fatalf("still new after it was opened, or no age:\n%s", plain(m))
	}
	// The next UI remembers it, and news later than the opening is new again.
	if got := asked(t, cfg, at); isNew(got) {
		t.Errorf("new again after a restart:\n%s", plain(got))
	}
	if got := asked(t, cfg, testNow.Add(time.Minute)); !isNew(got) {
		t.Errorf("later news is not new:\n%s", plain(got))
	}
}

func TestSpacePeeksWithoutMovingOrMarking(t *testing.T) {
	m := asked(t, t.TempDir(), testNow.Add(-time.Hour))
	before := m.cursor
	m = press(m, " ")
	if !m.peeking() || m.cursor != before || m.choice.item != "" {
		t.Fatalf("peek moved or opened: cursor %d, card %q", m.cursor, m.choice.item)
	}
	if !strings.Contains(plain(m), "|which cache should widgets use?") {
		t.Errorf("the peek does not show the question:\n%s", plain(m))
	}
	if len(m.seen.at) != 0 || !regexp.MustCompile(`widget cache +new\b`).MatchString(plain(m)) {
		t.Error("a peek marked the lane seen")
	}
	if m = press(m, "esc"); m.peeking() {
		t.Error("esc did not close the peek")
	}
}

// The risk: a count that is not the lane's committed change.
func TestCountDiffCountsTheCommittedLines(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=a", "-c", "user.email=a@example.com",
			"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	write("one\ntwo\n")
	git("add", "a.txt")
	git("commit", "-qm", "base")
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	write("one\nthree\nfour\n")
	git("commit", "-qam", "change")
	write("not committed\n")
	if d := countDiff(dir, "main"); d == nil || *d != (diffStat{added: 2, removed: 1}) {
		t.Errorf("counted %+v", d)
	}
	if d := countDiff(dir, "gone"); d != nil {
		t.Errorf("an unknown base counted %+v", d)
	}
}
