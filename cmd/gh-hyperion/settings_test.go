package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
)

// settingsEnv is bareEnv with a config directory of this test's own: the one the tests
// share must not be left holding settings.
func settingsEnv(t *testing.T) (*claimEnv, *[]bareStarts) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	e, starts, _ := bareEnv(t)
	return e, starts
}

// hostFile writes a file of the old config directory.
func hostFile(t *testing.T, name, text string) string {
	t.Helper()
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "hyperion", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func noSettingsEnv(t *testing.T) {
	t.Helper()
	for _, v := range []string{"HYPERION_MODEL", "HYPERION_EFFORT", "HYPERION_MAX_LANES"} {
		t.Setenv(v, "")
	}
}

func listedSettings(t *testing.T) map[string]setting {
	t.Helper()
	code, out, errb := hyp("settings", "--json")
	if code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	var list []setting
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	m := map[string]setting{}
	for _, s := range list {
		m[s.Key] = s
	}
	return m
}

// The environment wins over a setting, and a setting over the last run: a bare hyp must not
// pass the last run's value as a flag, which would win over both.
func TestSettingsWinOverTheLastRunAndLoseToTheEnvironment(t *testing.T) {
	e, starts := settingsEnv(t)
	ranForeman(t, e, foreman.RunInfo{PID: 1, Since: time.Now().Add(-time.Hour), Model: "acme-old", Effort: "low", MaxLanes: 1})
	if s := listedSettings(t)["foreman.model"]; s.Value != "acme-old" || s.Source != "last run" {
		t.Errorf("before any setting: %+v", s)
	}
	for _, kv := range [][2]string{{"foreman.model", "acme-new"}, {"foreman.lanes", "1"}} {
		if code, _, errb := hyp("settings", "set", kv[0], kv[1]); code != 0 {
			t.Fatalf("set %s: %d %q", kv[0], code, errb)
		}
	}
	got := listedSettings(t)
	if s := got["foreman.model"]; s.Value != "acme-new" || !strings.HasSuffix(s.Source, "foreman-settings.toml") {
		t.Errorf("model %+v", s)
	}
	if s := got["foreman.lanes"]; s.Value != "1" || !strings.HasSuffix(s.Source, "acme-widgets.toml") {
		t.Errorf("lanes %+v", s)
	}
	bare(t)
	if want := []string{"--effort", "low"}; !slices.Equal((*starts)[0].args, want) {
		t.Errorf("args %q, want %q", (*starts)[0].args, want)
	}

	t.Setenv("HYPERION_MODEL", "acme-env")
	t.Setenv("HYPERION_EFFORT", "max")
	if s := listedSettings(t)["foreman.model"]; s.Value != "acme-env" || s.Source != "env HYPERION_MODEL" {
		t.Errorf("with the variable: %+v", s)
	}
	bare(t)
	if args := (*starts)[1].args; len(args) != 0 {
		t.Errorf("flags would win over the environment: %q", args)
	}

	// An empty value removes the setting, and the last run is back.
	t.Setenv("HYPERION_MODEL", "")
	if code, out, errb := hyp("settings", "set", "foreman.model", ""); code != 0 || !strings.Contains(out, "acme-old (last run)") {
		t.Errorf("unset: %d %q %q", code, out, errb)
	}
}

// A refused change must leave the file as it was; an accepted one keeps the rest of it.
func TestSettingsSetChecksBeforeItWrites(t *testing.T) {
	settingsEnv(t)
	overlayText := "# mine\n[host]\nname = \"box\" # label\n\n[harness]\norder = [\n  \"claude\",\n]\n"
	overlay := hostFile(t, "acme-widgets.toml", overlayText)
	poolsText := "# pools\n[pools.main]\nharness = \"claude\"\nweekly_share = 0.5\nwindow_reserve = 0.2\n"
	pools := hostFile(t, "pools.toml", poolsText)

	for _, c := range []struct{ key, value, want string }{
		{"merge.auto", "true", "policy key"},
		{"project.max_lanes", "16", "policy key"},
		{"commands.verify", "true", "policy key"},
		{"host.name", "x", "unknown setting"},
		{"foreman.lanes", "99", "project.max_lanes"},
		{"foreman.lanes", "0", "project.max_lanes"},
		{"foreman.effort", "huge", "effort"},
		{"foreman.model", "--dry", ""},
		{"harness.order", "claude,nope", "unknown harness"},
		{"pools.main.mode", "sprint", "unknown mode"},
		{"pools.main.target", "60", "at most 1"},
		{"pools.main.shadow", "yes", "true or false"},
		{"pools.other.mode", "off", "not in"},
	} {
		code, _, errb := hyp("settings", "set", c.key, c.value)
		if code == 0 || !strings.Contains(errb, c.want) {
			t.Errorf("set %s %s: code %d, err %q", c.key, c.value, code, errb)
		}
	}
	for path, text := range map[string]string{overlay: overlayText, pools: poolsText} {
		if b, err := os.ReadFile(path); err != nil || string(b) != text {
			t.Errorf("%s changed: %v\n%s", path, err, b)
		}
	}

	for _, kv := range [][2]string{
		{"harness.order", "agy, claude"}, {"foreman.lanes", "1"},
		{"pools.main.mode", "race"}, {"pools.main.target", "0.6"}, {"pools.main.shadow", "true"},
	} {
		if code, _, errb := hyp("settings", "set", kv[0], kv[1]); code != 0 {
			t.Fatalf("set %s: %d %q", kv[0], code, errb)
		}
	}
	got := listedSettings(t)
	for key, want := range map[string]string{
		"harness.order": "agy,claude", "foreman.lanes": "1",
		"pools.main.mode": "race", "pools.main.target": "0.6", "pools.main.shadow": "true",
	} {
		if got[key].Value != want {
			t.Errorf("%s = %+v, want %s", key, got[key], want)
		}
	}
	for path, comment := range map[string]string{overlay: "name = \"box\" # label", pools: "# pools"} {
		if b, _ := os.ReadFile(path); !strings.Contains(string(b), comment) {
			t.Errorf("%s lost %q:\n%s", path, comment, b)
		}
	}
}
