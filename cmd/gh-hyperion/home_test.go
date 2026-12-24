package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
)

// oldHost is a user home of its own, set up in the old XDG directories.
func oldHost(t *testing.T) (user string) {
	t.Helper()
	user = t.TempDir()
	t.Setenv("HOME", user)
	for _, k := range []string{"HYPERION_HOME", "HYPERION_APP_KEY", "XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
		t.Setenv(k, "")
	}
	t.Chdir(user)
	for path, mode := range map[string]os.FileMode{
		".config/hyperion/app.pem":                          0o600,
		".config/hyperion/pools.toml":                       0o644,
		".config/hyperion/deny.txt":                         0o600,
		".local/state/hyperion/acme-widgets/PVTI_one.jsonl": 0o600,
	} {
		writeMode(t, filepath.Join(user, path), "secret-"+filepath.Base(path), mode)
	}
	return user
}

func writeMode(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func runHomeMove(args ...string) (int, string) {
	var out bytes.Buffer
	code := run(append([]string{"home", "move"}, args...), &out, &out)
	return code, out.String()
}

func TestHomeMove(t *testing.T) {
	user := oldHost(t)
	key := filepath.Join(user, ".hyperion", "app.pem")

	code, out := runHomeMove("--dry-run")
	if code != 0 || !strings.Contains(out, "would move  "+filepath.Join(user, ".config", "hyperion", "app.pem")+" -> "+key) ||
		!strings.Contains(out, filepath.Join(user, ".hyperion", "state")) {
		t.Fatalf("dry run: exit %d\n%s", code, out)
	}
	if _, err := os.Lstat(filepath.Join(user, ".hyperion")); !os.IsNotExist(err) {
		t.Fatalf("a dry run made the home: %v", err)
	}
	var doctor bytes.Buffer
	doctorHome(&doctor)
	if !strings.Contains(doctor.String(), "the old location is still in use") {
		t.Errorf("doctor says %q", doctor.String())
	}

	code, out = runHomeMove()
	if code != 0 || strings.Contains(out, "secret-") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for path, mode := range map[string]os.FileMode{
		".hyperion/app.pem":                           0o600,
		".hyperion/pools.toml":                        0o644,
		".hyperion/state/acme-widgets/PVTI_one.jsonl": 0o600,
		".config/hyperion/deny.txt":                   0o600, // scripts/scrub.sh reads it there
	} {
		i, err := os.Stat(filepath.Join(user, path))
		if err != nil || i.Mode().Perm() != mode {
			t.Errorf("%s: %v, %v; want mode %o", path, i, err, mode)
		}
	}
	doctor.Reset()
	doctorHome(&doctor)
	if doctor.Len() != 0 {
		t.Errorf("doctor after the move says %q", doctor.String())
	}
	if code, out = runHomeMove(); code != 0 || !strings.Contains(out, "nothing to move") {
		t.Errorf("a second run: exit %d\n%s", code, out)
	}
}

func TestHomeMoveOverwritesNothing(t *testing.T) {
	user := oldHost(t)
	mine := filepath.Join(user, ".hyperion", "app.pem")
	writeMode(t, mine, "another-key", 0o600)

	code, out := runHomeMove()
	if code != 1 || !strings.Contains(out, "conflict") || strings.Contains(out, "another-key") || strings.Contains(out, "secret-") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for path, want := range map[string]string{mine: "another-key", filepath.Join(user, ".config", "hyperion", "app.pem"): "secret-app.pem"} {
		if b, err := os.ReadFile(path); err != nil || string(b) != want {
			t.Errorf("%s: %q, %v", path, b, err)
		}
	}
}

func TestHomeMoveRefusesABusyHost(t *testing.T) {
	user := oldHost(t)
	jr := &journal.Journal{Root: filepath.Join(user, ".local", "state", "hyperion")}
	release, err := foreman.HoldRun(jr, "acme-gadgets", foreman.RunInfo{PID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	writeMode(t, filepath.Join(jr.Root, "acme-widgets", "PVTI_one.lane.json"), "{}", 0o600)

	for _, args := range [][]string{{"--dry-run"}, {}} {
		code, out := runHomeMove(args...)
		if code != 1 || !strings.Contains(out, "acme-gadgets: a foreman is running") ||
			!strings.Contains(out, "acme-widgets: lane in flight: PVTI_one") {
			t.Fatalf("%v: exit %d\n%s", args, code, out)
		}
		if _, err := os.Stat(filepath.Join(user, ".config", "hyperion", "app.pem")); err != nil {
			t.Fatalf("%v moved something: %v", args, err)
		}
	}
}
