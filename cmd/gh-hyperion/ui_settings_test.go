package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/tui"
)

func rowsByKey(rows []tui.Setting) map[string]tui.Setting {
	m := map[string]tui.Setting{}
	for _, r := range rows {
		m[r.Key] = r
	}
	return m
}

// The view's rows are those of hyp settings, each with its source in a word, what keeps a change
// from taking effect, and the policy read only from the adapter.
func TestUISettingsRowsNotesAndPolicy(t *testing.T) {
	e, _ := settingsEnv(t)
	noSettingsEnv(t)
	hostFile(t, "pools.toml", "[pools.main]\nharness = \"claude\"\nweekly_share = 0.5\nwindow_reserve = 0.2\n")
	since := clock().Add(-time.Hour).UTC().Truncate(time.Second)
	read := func() tui.SettingsData {
		t.Helper()
		data, err := uiSettings(".")()
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	data := read()
	listed := listedSettings(t)
	if len(data.Host) != len(listed) {
		t.Fatalf("%d rows, hyp settings lists %d", len(data.Host), len(listed))
	}
	for _, r := range data.Host {
		if r.Value != listed[r.Key].Value || r.About == "" || r.Note != "" {
			t.Errorf("%+v, listed %+v", r, listed[r.Key])
		}
	}
	policy := rowsByKey(data.Policy)
	if r := policy["commands.verify"]; r.Value == "" || r.Source != ".hyperion.toml" || r.Path == "" {
		t.Errorf("verify %+v", r)
	}
	if r := policy["merge.auto"]; r.Value != "off" || r.Source != "default" || r.Path != "" {
		t.Errorf("merge %+v", r)
	}

	if code, _, errb := hyp("settings", "set", "foreman.effort", "high"); code != 0 {
		t.Fatal(errb)
	}
	t.Setenv("HYPERION_MODEL", "acme-env")
	jr, err := journal.New("")
	if err != nil {
		t.Fatal(err)
	}
	release, err := foreman.HoldRun(jr, "acme-widgets", foreman.RunInfo{PID: 4242, Since: since, Dir: e.root, Effort: "low", MaxLanes: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	log := filepath.Join(jr.Root, "acme-widgets", "foreman.log")
	if err := os.MkdirAll(filepath.Dir(log), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(log, []byte(since.Format(time.RFC3339)+" foreman: started: 0 lanes on the board, 0 claimed on this host; interval 60s, max 1 lanes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	host := rowsByKey(read().Host)
	for key, want := range map[string]string{
		"foreman.model":  "HYPERION_MODEL is set here, and wins over the setting",
		"foreman.effort": "the running foreman uses low until its next start",
		"foreman.lanes":  "given --max-lanes 1",
	} {
		if !strings.Contains(host[key].Note, want) {
			t.Errorf("%s: note %q lacks %q", key, host[key].Note, want)
		}
	}
	if r := host["foreman.effort"]; r.Source != "foreman-settings.toml" || !strings.HasSuffix(r.Path, "foreman-settings.toml") || len(r.Choices) != 5 {
		t.Errorf("effort %+v", r)
	}

	if code, _, errb := hyp("pace", "main", "race"); code != 0 {
		t.Fatal(errb)
	}
	if r := rowsByKey(read().Host)["pools.main.mode"]; r.Value != "race" || r.Source != "pace override" || !strings.Contains(r.Note, "hyp pace main --clear") {
		t.Errorf("override %+v", r)
	}
}
