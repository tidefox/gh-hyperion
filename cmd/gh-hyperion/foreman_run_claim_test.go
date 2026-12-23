//go:build unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

// The claim side of hyp foreman run: the behaviour the Rex-driven tests of rex/foreman.lua
// check, with no Rex, on a clock that only the foreman's sleeping moves.

// claimRunEnv is a project with a fake board, a green default branch, and a claim and a fetch
// that are scripted.
type claimRunEnv struct {
	*claimEnv
	base  *baseFake
	now   time.Time
	ticks int            // ticks run so far in this foreman run
	last  int            // the run ends after this many ticks
	at    map[int]func() // run before the tick after this many

	claims  []claimOpts
	answer  func(n int) error // the n-th claim's (from 1); nil claims a lane
	fetches int
	fetch   func() // what a fetch brings
}

// noLanes is a board with no lane and nothing Ready, so both slots are free.
const noLanes = "claim-items-none.json"

func newClaimRunEnv(t *testing.T, adapterToml, items string) *claimRunEnv {
	t.Helper()
	e := newClaimEnv(t, adapterToml, items, writeOps)
	r := &claimRunEnv{claimEnv: e, base: newBaseFake(t), now: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC), at: map[int]func(){}}
	r.base.set(baseGreen)
	oldClock, oldSleep, oldFetch, oldClaim, oldStart := clock, foremanSleep, foremanFetch, foremanClaim, foremanStart
	t.Cleanup(func() {
		clock, foremanSleep, foremanFetch, foremanClaim, foremanStart = oldClock, oldSleep, oldFetch, oldClaim, oldStart
	})
	clock = func() time.Time { return r.now }
	// git alone is on PATH: there is no rex to find.
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	foremanSleep = func(_ context.Context, d time.Duration) error {
		r.ticks++
		if r.ticks >= r.last {
			return errors.New("over")
		}
		r.now = r.now.Add(d)
		if f := r.at[r.ticks]; f != nil {
			f()
		}
		return nil
	}
	foremanFetch = func(context.Context, string, io.Writer, io.Writer) (string, error) {
		r.fetches++
		if r.fetch != nil {
			r.fetch()
		}
		return "main", nil
	}
	foremanClaim = func(_ context.Context, o claimOpts, _ io.Writer) (lane.Info, error) {
		r.claims = append(r.claims, o)
		if r.answer != nil {
			if err := r.answer(len(r.claims)); err != nil {
				return lane.Info{}, err
			}
		}
		return lane.Info{Item: "PVTI_new", Ref: "acme/widgets#9", Branch: "feat/next", Runner: lanerec.RunnerHeadless}, nil
	}
	foremanStart = func(*journal.Journal, lane.Info) error { return nil }
	return r
}

// run runs the foreman for ticks ticks, a minute apart.
func (r *claimRunEnv) run(t *testing.T, ticks int, args ...string) string {
	t.Helper()
	r.ticks, r.last = 0, ticks
	if ticks == 1 {
		args = append(args, "--once")
	}
	// No plan: it would hold the claims, and would be a process of its own.
	code, out, errb := hyp(append([]string{"foreman", "run", "-C", r.root, "--plan=false"}, args...)...)
	if code != 0 {
		t.Fatalf("foreman run: code %d, out %q, err %q", code, out, errb)
	}
	return out
}

// commitMain puts content in the main checkout's adapter and moves origin/main with it, as a
// merge that a fetch brings does.
func (r *claimRunEnv) commitMain(t *testing.T, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.root, ".hyperion.toml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-qam", "chore: adapter"},
		{"update-ref", "refs/remotes/origin/main", "HEAD"},
	} {
		if _, err := lane.Git(context.Background(), r.root, args...); err != nil {
			t.Fatal(err)
		}
	}
}

func wantCount(t *testing.T, out, sub string, want int) {
	t.Helper()
	if got := strings.Count(out, sub); got != want {
		t.Errorf("%d lines with %q, want %d:\n%s", got, sub, want, out)
	}
}

func nothingReady() error { return &lane.NoneError{} }

func TestForemanRunFillsEveryFreeSlot(t *testing.T) {
	r := newClaimRunEnv(t, headlessAdapter, noLanes)
	started := 0
	foremanStart = func(*journal.Journal, lane.Info) error { started++; return nil }
	out := r.run(t, 1, "--model", "test-model", "--effort", "high", "--attended")
	if len(r.claims) != 2 || r.fetches != 2 || started != 2 {
		t.Fatalf("claims %d, fetches %d, runners %d, want 2 each:\n%s", len(r.claims), r.fetches, started, out)
	}
	if o := r.claims[0]; o.model != "test-model" || o.effort != "high" || !o.attended || o.maxLanesSet {
		t.Errorf("claim options = %+v", o)
	}
	wantCount(t, out, "claimed: PVTI_new acme/widgets#9 branch feat/next", 2)

	r.claims = nil
	out = r.run(t, 1, "--max-lanes", "1")
	if len(r.claims) != 1 || !r.claims[0].maxLanesSet || r.claims[0].maxLanes != 1 {
		t.Errorf("--max-lanes 1: claims %+v:\n%s", r.claims, out)
	}
}

func TestForemanRunClaimsNothing(t *testing.T) {
	for name, c := range map[string]struct {
		adapter, items string
		args           []string
		want           string
		times          int
	}{
		"claim=false":         {headlessAdapter, noLanes, []string{"--claim=false"}, "not claiming", 1},
		"every slot is taken": {headlessAdapter, "claim-items-running.json", nil, "claimed:", 0},
		"the window is over":  {headlessAdapter, noLanes, []string{"--until", "2026-12-23T09:00:00Z"}, "claim window ended at 2026-12-23T09:00:00Z", 1},
		"pane lanes":          {claimAdapter, noLanes, nil, "not claiming: this project's lanes are pane lanes", 1},
		"dry":                 {headlessAdapter, noLanes, []string{"--dry"}, "would claim the next item", 1},
	} {
		t.Run(name, func(t *testing.T) {
			r := newClaimRunEnv(t, c.adapter, c.items)
			out := r.run(t, 3, c.args...)
			if len(r.claims) != 0 || r.fetches != 0 {
				t.Errorf("claims %d, fetches %d, want none:\n%s", len(r.claims), r.fetches, out)
			}
			wantCount(t, out, c.want, c.times)
		})
	}
}

func TestForemanRunClaimBudget(t *testing.T) {
	r := newClaimRunEnv(t, headlessAdapter, noLanes)
	out := r.run(t, 4, "--max-claims", "1")
	if len(r.claims) != 1 {
		t.Errorf("claims %d, want 1:\n%s", len(r.claims), out)
	}
	wantCount(t, out, "(1 of 1 claims used)\n", 1)
	wantCount(t, out, "claim budget reached", 1)

	// The window's end is said when it comes, with every slot taken too.
	r = newClaimRunEnv(t, headlessAdapter, "claim-items-running.json")
	out = r.run(t, 5, "--for", "90s")
	wantCount(t, out, ", until 2026-12-23T10:01:30Z UTC", 1)
	wantCount(t, out, "not claiming: claim window ended at 2026-12-23T10:01:30Z; claiming nothing more", 1)

	for _, args := range [][]string{
		{"--until", "2026-12-24T09:00:00Z", "--for", "1h"}, {"--max-claims", "0"}, {"--until", "soon"}, {"--for", "-1h"},
	} {
		if code, _, _ := hyp(append([]string{"foreman", "run", "-C", r.root, "--once"}, args...)...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
}

func TestForemanRunBacksOffAfterNothingClaimed(t *testing.T) {
	r := newClaimRunEnv(t, headlessAdapter, noLanes)
	r.answer = func(int) error { return nothingReady() }
	out := r.run(t, 10) // nine minutes
	if len(r.claims) != 1 {
		t.Fatalf("claims %d, want one and then a backoff:\n%s", len(r.claims), out)
	}
	wantCount(t, out, "nothing claimed: no item is Ready", 1)

	r.claims = nil
	if out = r.run(t, 12); len(r.claims) != 2 {
		t.Errorf("claims %d, want another after the backoff:\n%s", len(r.claims), out)
	}

	// A change of Ready ends the wait at once.
	r.claims = nil
	r.at[2] = func() { r.s.On("Items", "claim-items.json") }
	if out = r.run(t, 4); len(r.claims) != 2 {
		t.Errorf("claims %d, want another when Ready changed:\n%s", len(r.claims), out)
	}
}

func TestForemanRunRetriesAfterAClaimError(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"a failure": {errors.New("load adapter:\nunexpected end of file"), "claim failed: load adapter: unexpected end of file"},
		"the lock":  {&claimBusyError{errors.New("another claim or plan is running for this project")}, "not claiming yet: another claim or plan is running"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newClaimRunEnv(t, headlessAdapter, noLanes)
			r.answer = func(n int) error {
				switch n {
				case 1:
					return c.err
				case 2:
					return nil
				}
				return nothingReady()
			}
			out := r.run(t, 2)
			if len(r.claims) != 3 {
				t.Errorf("claims %d, want the next tick to try again:\n%s", len(r.claims), out)
			}
			wantCount(t, out, c.want, 1)
			wantCount(t, out, "foreman: claimed:", 1)
		})
	}
}

func TestForemanRunLogsAQuotaRefusalOfAClaimOnce(t *testing.T) {
	r := newClaimRunEnv(t, headlessAdapter, noLanes)
	refusal := &quota.RefusalError{Pool: "claude", Window: "seven_day", Gate: quota.GateWeeklyPace}
	r.answer = func(n int) error {
		switch {
		case n == 1:
			return refusal
		case n == 2: // every large item held by quota: a NoneError that is a refusal too
			return &claimQuotaHeldError{&lane.NoneError{}, refusal}
		case n == 3:
			return nil
		}
		return nothingReady()
	}
	out := r.run(t, 3)
	wantCount(t, out, "not claiming: ", 1)
	wantCount(t, out, "nothing claimed:", 1)
	wantCount(t, out, "quota gates open; claiming resumed", 1)
	wantCount(t, out, "foreman: claimed:", 1)
}

// Each of these stops claims, is said once, and clears by itself.
func TestForemanRunHoldsClaims(t *testing.T) {
	for name, c := range map[string]struct {
		hold          func(t *testing.T, r *claimRunEnv)
		release       func(t *testing.T, r *claimRunEnv)
		said, resumed string
	}{
		"halt": {
			func(t *testing.T, r *claimRunEnv) { foreman.SetHalt(r.jr, "acme-widgets", "owner away", r.now) },
			func(t *testing.T, r *claimRunEnv) { foreman.ClearHalt(r.jr, "acme-widgets") },
			"owner away", "halt cleared; claiming resumed",
		},
		"pause": {
			func(t *testing.T, r *claimRunEnv) { foreman.SetPause(r.jr, "acme-widgets", "hold on", r.now) },
			func(t *testing.T, r *claimRunEnv) { foreman.ClearPause(r.jr, "acme-widgets") },
			"hold on", "pause cleared; claiming resumed",
		},
		"quota": {
			func(t *testing.T, r *claimRunEnv) { writeClaudeUse(t, r, 0.9) },
			func(t *testing.T, r *claimRunEnv) { writeClaudeUse(t, r, 0) },
			"not claiming: claude seven_day 90% used", "quota gates open; claiming resumed",
		},
		"a red default branch": {
			func(t *testing.T, r *claimRunEnv) { r.base.set(baseRedRun) },
			func(t *testing.T, r *claimRunEnv) { r.base.set(baseGreen) },
			"not claiming: default branch main is red at 0123456789ab: test (failure)", "default branch is no longer red; claiming resumed",
		},
		"a dirty checkout": {
			func(t *testing.T, r *claimRunEnv) {
				os.WriteFile(filepath.Join(r.root, ".hyperion.toml"), []byte(headlessAdapter+"# edited\n"), 0o644)
			},
			func(t *testing.T, r *claimRunEnv) {
				os.WriteFile(filepath.Join(r.root, ".hyperion.toml"), []byte(headlessAdapter), 0o644)
			},
			"not claiming: checkout has tracked changes", "main checkout ready; claiming resumed",
		},
		"an adapter newer than this binary": {
			func(t *testing.T, r *claimRunEnv) {
				r.fetch = func() {
					r.fetch = nil
					r.commitMain(t, headlessAdapter+"\n[review]\nfuture_key = \"x\"\n")
				}
			},
			func(t *testing.T, r *claimRunEnv) { r.commitMain(t, headlessAdapter) },
			"the adapter on main is newer than this hyp, rebuild it", "adapter loads again; claiming resumed",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newClaimRunEnv(t, headlessAdapter, noLanes)
			c.hold(t, r)
			held := -1
			r.at[3] = func() { held = len(r.claims); c.release(t, r) }
			out := r.run(t, 5)
			if held != 0 || len(r.claims) == 0 {
				t.Errorf("claims: %d while held, %d in all:\n%s", held, len(r.claims), out)
			}
			wantCount(t, out, c.said, 1)
			wantCount(t, out, c.resumed, 1)
			wantCount(t, out, "status failed", 0)
		})
	}
}

// writeClaudeUse gives the claude pool a fresh reading with this use of its week.
func writeClaudeUse(t *testing.T, r *claimRunEnv, used float64) {
	t.Helper()
	pools, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	writePoolsConfig(t, string(pools))
	if err := quota.Write(r.jr.Root, "claude", map[string]quota.Window{
		"seven_day": {Used: used, ResetsAt: r.now.Add(24 * time.Hour), SeenAt: r.now, Source: quota.ClaudeSource},
		"five_hour": {Used: 0, ResetsAt: r.now.Add(time.Hour), SeenAt: r.now, Source: quota.ClaudeSource},
	}); err != nil {
		t.Fatal(err)
	}
}

// The real claim: the lane is claimed on the board and in the journal, and its runner started.
func TestForemanRunClaimsAHeadlessLane(t *testing.T) {
	r := newClaimRunEnv(t, headlessAdapter, "claim-items.json") // one lane runs: one slot is free
	foremanClaim = doClaim
	var started []lane.Info
	foremanStart = func(_ *journal.Journal, i lane.Info) error { started = append(started, i); return nil }
	out := r.run(t, 1)
	if len(started) != 1 || started[0].Item != "PVTI_claim0102" || started[0].Runner != lanerec.RunnerHeadless {
		t.Fatalf("started %+v:\n%s", started, out)
	}
	wantCount(t, out, "claimed: PVTI_claim0102 acme/widgets#31 branch feat/add-widget-export", 1)
	if es, err := r.jr.Read("acme-widgets", "PVTI_claim0102"); err != nil || len(es) == 0 || es[0].Kind != lane.KindClaim {
		t.Errorf("journal = %+v, %v", es, err)
	}

	r = newClaimRunEnv(t, headlessAdapter, noLanes)
	foremanClaim = doClaim
	wantCount(t, r.run(t, 1), "nothing claimed: no item is Ready", 1)
}

// The line for a "nothing to claim" answer is short, from the values of the pick.
func TestForemanRunSaysWhatPassedOverItemsWaitOn(t *testing.T) {
	spec := func(extra string) string {
		return "```hyperion\nclass = \"routine\"\nacceptance = [\"ok\"]\ndone_when = \"ok\"\n" + extra + "\n```\n"
	}
	item := func(id string, n int, size, body string) board.Item {
		it := board.Item{ID: id, Kind: board.KindIssue, Title: "fix(a): one (two)", Status: board.Ready, Size: size, Body: body, Number: n}
		if n > 0 {
			it.Repo = "acme/widgets"
		}
		return it
	}
	running := item("PVTI_run", 4, "S", spec(`paths = ["internal/x"]`))
	running.Lane, running.Status = "1", board.InProgress
	_, err := lane.Pick(lane.PickInput{MaxLanes: 2, RequireReadyContract: true, Gates: []string{"risk:high"}, Items: []board.Item{
		running,
		item("PVTI_dep", 1, "S", spec("paths = [\"a\"]\ndepends_on = [\"PVTI_run\"]")),
		item("PVTI_overlap", 0, "S", spec(`paths = ["internal/x"]`)),
		item("PVTI_bare", 5, "", spec("")),
		item("PVTI_gated", 6, "S", spec("paths = [\"b\"]\nlabels = [\"risk:high\"]")),
		item("PVTI_big", 7, "l", spec(`paths = ["c"]`)),
	}})
	var none *lane.NoneError
	if !errors.As(err, &none) {
		t.Fatal(err)
	}
	const want = "5 Ready items passed over: acme/widgets#1 waits on acme/widgets#4; PVTI_overlap waits on lane 1 (paths overlap); " +
		"acme/widgets#5 waits on its Ready contract (paths, size); acme/widgets#6 waits on an attended claim (gate \"risk:high\"); " +
		"acme/widgets#7 waits on a split (Size L)"
	if got := shortNothing(none); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	b, _ := json.Marshal(shortNothing(&lane.NoneError{Skipped: []lane.Skip{{Item: item("PVTI_x", 0, "S", ""), Reason: "a reason added later"}}}))
	if string(b) != `"1 Ready item passed over: PVTI_x a reason added later"` {
		t.Errorf("got %s", b)
	}
}
