package main

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/tui"
)

type bareStarts struct {
	args, env []string
	root      string
}

// bareEnv is a project on a terminal, with a foreman start and a UI that only record: no test
// here starts a foreman.
func bareEnv(t *testing.T) (e *claimEnv, starts *[]bareStarts, opened *[]tui.Options) {
	t.Helper()
	e = effortEnv(t, headlessAdapter)
	t.Chdir(e.root)
	trustRepo(t, e.root)
	starts, opened = &[]bareStarts{}, &[]tui.Options{}
	oldTerminal, oldUI, oldStart := uiTerminal, runUI, bareStart
	t.Cleanup(func() { uiTerminal, runUI, bareStart = oldTerminal, oldUI, oldStart })
	uiTerminal = func() bool { return true }
	runUI = func(_ context.Context, o tui.Options, _ io.Reader, _ io.Writer) error {
		*opened = append(*opened, o)
		return nil
	}
	bareStart = func(f *runFlags, args, env []string) (int, string, error) {
		*starts = append(*starts, bareStarts{args: args, env: env, root: f.dir})
		return 1, "", nil
	}
	return e, starts, opened
}

// ranForeman leaves the record of a stopped foreman run.
func ranForeman(t *testing.T, e *claimEnv, info foreman.RunInfo) {
	t.Helper()
	release, err := foreman.HoldRun(e.jr, "acme-widgets", info)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := foreman.MarkStopped(e.jr, "acme-widgets", info, info.Since.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
}

func bare(t *testing.T) {
	t.Helper()
	if code, _, errb := hyp(); code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
}

func TestBareHypStartsTheForemanAndOpensTheUI(t *testing.T) {
	_, starts, opened := bareEnv(t)
	t.Setenv("HYPERION_MODEL", "acme-env-model")
	bare(t)
	if len(*starts) != 1 || len(*opened) != 1 {
		t.Fatalf("starts %d, opened %d", len(*starts), len(*opened))
	}
	// With no earlier run, what hyp foreman start would take: no flag, this environment.
	got := (*starts)[0]
	if len(got.args) != 0 || !slices.Contains(got.env, "HYPERION_MODEL=acme-env-model") {
		t.Errorf("args %q, env has the model: %v", got.args, slices.Contains(got.env, "HYPERION_MODEL=acme-env-model"))
	}
	if why := (*opened)[0].StartFailed; why != "" {
		t.Errorf("a failure is shown: %q", why)
	}
}

func TestBareHypLeavesARunningForeman(t *testing.T) {
	e, starts, opened := bareEnv(t)
	release, err := foreman.HoldRun(e.jr, "acme-widgets", foreman.RunInfo{PID: 1, Since: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	bare(t)
	if len(*starts) != 0 || len(*opened) != 1 || (*opened)[0].StartFailed != "" {
		t.Fatalf("starts %d, opened %+v", len(*starts), *opened)
	}
}

func TestBareHypTakesTheLastRunsSettings(t *testing.T) {
	for name, c := range map[string]struct {
		last foreman.RunInfo
		args []string
		kept []string // of the two variables, those the foreman still gets
	}{
		"all set": {
			last: foreman.RunInfo{Model: "acme-model", Effort: "high", MaxLanes: 1},
			args: []string{"--model", "acme-model", "--effort", "high", "--max-lanes", "1"},
			kept: []string{"HYPERION_EFFORT", "HYPERION_MODEL"},
		},
		"the harness's defaults": {
			last: foreman.RunInfo{MaxLanes: 1},
			args: []string{"--max-lanes", "1"},
		},
		"wider than the project allows now": {
			last: foreman.RunInfo{Model: "acme-model", Effort: "high", MaxLanes: 1000},
			kept: []string{"HYPERION_EFFORT", "HYPERION_MODEL"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, starts, _ := bareEnv(t)
			t.Setenv("HYPERION_MODEL", "acme-env-model")
			t.Setenv("HYPERION_EFFORT", "low")
			c.last.PID, c.last.Since = 1, time.Now().Add(-24*time.Hour)
			ranForeman(t, e, c.last)
			bare(t)
			if len(*starts) != 1 {
				t.Fatalf("starts %d", len(*starts))
			}
			got := (*starts)[0]
			if c.args == nil {
				a, _, err := loadProject(e.root)
				if err != nil {
					t.Fatal(err)
				}
				if n := len(got.args); n != 6 || got.args[n-2] != "--max-lanes" || got.args[n-1] == "1000" || a.Project.MaxLanes >= 1000 {
					t.Errorf("the width is not cut to project.max_lanes: %q", got.args)
				}
			} else if !slices.Equal(got.args, c.args) {
				t.Errorf("args %q, want %q", got.args, c.args)
			}
			var kept []string
			for _, kv := range got.env {
				if n, _, _ := strings.Cut(kv, "="); n == "HYPERION_MODEL" || n == "HYPERION_EFFORT" {
					kept = append(kept, n)
				}
			}
			slices.Sort(kept)
			if !slices.Equal(kept, c.kept) {
				t.Errorf("variables %q, want %q", kept, c.kept)
			}
		})
	}
}

func TestBareHypOpensTheUIWhenTheForemanCannotStart(t *testing.T) {
	_, _, opened := bareEnv(t)
	bareStart = func(*runFlags, []string, []string) (int, string, error) {
		return 0, "", errors.New("it did not start: no harness")
	}
	bare(t)
	if len(*opened) != 1 || (*opened)[0].StartFailed != "foreman start: it did not start: no harness" {
		t.Fatalf("opened %+v", *opened)
	}
}

// Another process may take the lock between the look and the start.
func TestBareHypSaysNothingWhenAnotherStartedAForeman(t *testing.T) {
	e, _, opened := bareEnv(t)
	var release func()
	bareStart = func(*runFlags, []string, []string) (int, string, error) {
		var err error
		release, err = foreman.HoldRun(e.jr, "acme-widgets", foreman.RunInfo{PID: 1, Since: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return 0, "", errors.New("a foreman of this project already runs")
	}
	bare(t)
	release()
	if len(*opened) != 1 || (*opened)[0].StartFailed != "" {
		t.Fatalf("opened %+v", *opened)
	}
}

func TestBareHypKeepsAPauseAndAHalt(t *testing.T) {
	e, starts, _ := bareEnv(t)
	for _, act := range []string{"pause", "halt"} {
		if code, _, errb := hyp("foreman", act, "-C", e.root, "--reason", "acme"); code != 0 {
			t.Fatalf("%s: %d %q", act, code, errb)
		}
	}
	bare(t)
	pause, err := foreman.ReadPause(e.jr, "acme-widgets")
	if err != nil || pause == nil {
		t.Errorf("the pause is gone: %v", err)
	}
	halt, err := foreman.ReadHalt(e.jr, "acme-widgets")
	if err != nil || halt == nil {
		t.Errorf("the halt is gone: %v", err)
	}
	if len(*starts) != 1 {
		t.Errorf("starts %d", len(*starts))
	}
}

func TestBareHypPrintsTheUsageAndStartsNothing(t *testing.T) {
	for name, set := range map[string]func(t *testing.T){
		"no terminal":       func(*testing.T) { uiTerminal = func() bool { return false } },
		"outside a project": func(t *testing.T) { t.Chdir(t.TempDir()) },
	} {
		t.Run(name, func(t *testing.T) {
			_, starts, opened := bareEnv(t)
			set(t)
			code, out, errb := hyp()
			if code != 2 || out != "" || errb != usage+"\n" {
				t.Errorf("code %d, out %q, err %.80q", code, out, errb)
			}
			if len(*starts) != 0 || len(*opened) != 0 {
				t.Errorf("starts %d, opened %d", len(*starts), len(*opened))
			}
		})
	}
	t.Run("--help", func(t *testing.T) {
		_, starts, opened := bareEnv(t)
		if code, _, errb := hyp("--help"); code != 2 || errb != usage+"\n" {
			t.Errorf("code %d, err %.80q", code, errb)
		}
		if len(*starts) != 0 || len(*opened) != 0 {
			t.Errorf("starts %d, opened %d", len(*starts), len(*opened))
		}
	})
}
