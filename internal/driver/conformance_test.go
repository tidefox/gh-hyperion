package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fixture compares got with testdata/<driver>/<name>; HYPERION_UPDATE_GOLDEN=1 rewrites it.
func fixture(t *testing.T, d Driver, name string, got []byte) {
	t.Helper()
	p := filepath.Join("testdata", d.Name(), name)
	if os.Getenv("HYPERION_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(p, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("%s has no recorded fixture %s: %v", d.Name(), name, err)
	}
	if string(want) != string(got) {
		t.Errorf("%s %s differs from its fixture:\n--- got ---\n%s\n--- want ---\n%s", d.Name(), name, got, want)
	}
}

func paneLines(t *testing.T, d Driver, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", d.Name(), name))
	if err != nil {
		t.Fatalf("%s has no recorded output %s: %v", d.Name(), name, err)
	}
	var lines []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

// TestConformance runs every registered driver against its recorded fixtures: a driver with
// none fails, so it cannot register as tested.
func TestConformance(t *testing.T) {
	names := Names()
	if len(names) == 0 {
		t.Fatal("no driver registered")
	}
	for _, name := range names {
		d, err := Get(name)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(name, func(t *testing.T) {
			if d.Name() != name || d.Binary() == "" || d.Attribution() == "" {
				t.Fatalf("driver %q is incomplete: %+v", name, d)
			}
			l := Launch{Model: "claude-opus-5-5", Session: "11111111-2222-3333-4444-555555555555", Settings: "/state/settings.json", ConfigDir: "/state/claude", Prompt: "do the work"}
			a, b := d.Command(l), d.Command(l)
			if strings.Join(a, "\x00") != strings.Join(b, "\x00") {
				t.Error("Command is not deterministic")
			}
			fixture(t, d, "command.txt", []byte(strings.Join(a, "\n")+"\n"))
			if len(d.Efforts()) > 0 {
				l.Effort = d.Efforts()[0]
				fixture(t, d, "command_effort.txt", []byte(strings.Join(d.Command(l), "\n")+"\n"))
			}
			var env []string
			for k, v := range d.Env(l) {
				env = append(env, k+"="+v)
			}
			fixture(t, d, "env.txt", []byte(strings.Join(env, "\n")+"\n"))
			if len(d.Env(Launch{})) != 0 {
				t.Error("Env with no config directory must be empty")
			}
			s, err := d.Settings(SettingsSpec{Hyp: "/opt/it's here/hyp", StopSeconds: 1800, Project: "acme-widgets", Item: "PVTI_x", Worktree: "/nonexistent/work/tree", BriefPath: ".hyperion/brief.md", DenyMore: []string{d.ConfigDeny("/state/claude")}})
			if err != nil {
				t.Fatal(err)
			}
			if s != nil || d.Caps().Settings {
				fixture(t, d, "settings.json", s)
			}
			c, err := d.PrivateConfig("/nonexistent/work/tree")
			if err != nil {
				t.Fatal(err)
			}
			if c != nil {
				fixture(t, d, "config.json", c)
				if _, err := d.PrivateConfig(" "); err == nil {
					t.Error("an empty worktree was accepted")
				}
			}
			if _, err := d.Settings(SettingsSpec{Worktree: " "}); err == nil && d.Name() == "agy" {
				t.Error("an empty worktree was accepted for settings")
			}
			fixture(t, d, "usage_poll.txt", []byte(strings.Join(d.UsagePoll(), "\n")+"\n"))
			// A spec-only driver may know neither: it takes no lane, so nothing reads them.
			neither := SpecOnly(name) && !d.Caps().StopHook && d.IdleMarker() == ""
			if !neither && d.Caps().StopHook == (d.IdleMarker() != "") {
				t.Error("a harness has either a Stop hook or an idle marker")
			}
			now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
			if _, ok := d.DetectLimit(paneLines(t, d, "quiet.txt"), now); ok {
				t.Error("limit detection fired on ordinary output")
			}
			// Only a spec-only driver may have no limit output: a documented message may not exist.
			if _, err := os.Stat(filepath.Join("testdata", name, "limit.txt")); SpecOnly(name) && os.IsNotExist(err) {
				return
			}
			hit, ok := d.DetectLimit(paneLines(t, d, "limit.txt"), now)
			if !ok {
				t.Fatal("limit detection missed the recorded limit output")
			}
			fixture(t, d, "limit_hit.txt", []byte(hit.ResetAt.Format(time.RFC3339)+"\n"+hit.Reason+"\n"))
		})
	}
}

func TestRegistry(t *testing.T) {
	if _, err := Get("no-such-harness"); err == nil {
		t.Error("an unknown harness was not an error")
	}
	defer func() {
		if recover() == nil {
			t.Error("registering a driver twice did not panic")
		}
	}()
	Register(Claude{})
}
