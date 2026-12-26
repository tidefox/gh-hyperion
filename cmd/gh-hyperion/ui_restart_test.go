package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/tui"
)

// crashedForeman leaves the record of a run that ended without a stop.
func crashedForeman(t *testing.T, e *claimEnv, info foreman.RunInfo) {
	t.Helper()
	release, err := foreman.HoldRun(e.jr, "acme-widgets", info)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func stateFile(t *testing.T, e *claimEnv, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.jr.Root, "acme-widgets", name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyTheUIOfABareHypRestartsTheForeman(t *testing.T) {
	_, _, opened := bareEnv(t)
	bare(t)
	if code, _, errb := hyp("ui"); code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if len(*opened) != 2 || (*opened)[0].Restart == nil || (*opened)[1].Restart != nil {
		t.Fatalf("opened %+v", *opened)
	}
}

func TestARestartTakesTheLastRunsSettings(t *testing.T) {
	e, starts, _ := bareEnv(t)
	since := time.Now().Add(-time.Hour)
	crashedForeman(t, e, foreman.RunInfo{PID: 1, Since: since, Model: "acme-model", Effort: "high", MaxLanes: 1})
	// A lock of an older hyp has no end time: the log's start line names it.
	end := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	stateFile(t, e, "foreman.log", since.UTC().Format(time.RFC3339)+" foreman: started: 0 lanes, until "+end+" UTC (acme)\n")
	if err := (&foremanRestarter{dir: "."}).Restart(); err != nil {
		t.Fatal(err)
	}
	want := []string{"--model", "acme-model", "--effort", "high", "--max-lanes", "1", "--until", end}
	if len(*starts) != 1 || !slices.Equal((*starts)[0].args, want) {
		t.Fatalf("starts %+v", *starts)
	}
}

func TestNoRestartOfAStoppedForemanOrPastItsEndTime(t *testing.T) {
	since := time.Now().Add(-2 * time.Hour)
	for name, set := range map[string]func(t *testing.T, e *claimEnv){
		"stopped": func(t *testing.T, e *claimEnv) { ranForeman(t, e, foreman.RunInfo{PID: 1, Since: since}) },
		"past its end time": func(t *testing.T, e *claimEnv) {
			crashedForeman(t, e, foreman.RunInfo{PID: 1, Since: since})
			stateFile(t, e, "foreman.log", since.UTC().Format(time.RFC3339)+" foreman: started: 0 lanes, until "+
				time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)+" UTC (acme)\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, starts, _ := bareEnv(t)
			set(t, e)
			err := (&foremanRestarter{dir: "."}).Restart()
			if !errors.Is(err, tui.ErrNotRestarted) || len(*starts) != 0 {
				t.Errorf("err %v, starts %d", err, len(*starts))
			}
		})
	}
}

func TestWhyTheForemanEnded(t *testing.T) {
	e, _, _ := bareEnv(t)
	since := time.Now().Add(-time.Hour)
	crashedForeman(t, e, foreman.RunInfo{PID: 1, Since: since})
	r := &foremanRestarter{dir: "."}
	if why := r.Why(); !strings.Contains(why, "may have been killed") {
		t.Errorf("why %q", why)
	}
	stamp := since.UTC().Format(time.RFC3339)
	stateFile(t, e, "foreman.log", "2000-01-01T00:00:00Z foreman: error: an older run\n"+stamp+" foreman: error: acme broke\n")
	if why := r.Why(); !strings.HasPrefix(why, "error: acme broke") {
		t.Errorf("why %q", why)
	}
	stateFile(t, e, foremanOutFile, "panic: acme widget\n\ngoroutine 1 [running]:\n\tacme.go:1\n")
	if why := r.Why(); !strings.HasPrefix(why, "panic: acme widget") {
		t.Errorf("why %q", why)
	}
}
