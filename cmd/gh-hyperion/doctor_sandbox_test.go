package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeBwrap puts a bwrap on PATH that names its version and otherwise runs script.
func fakeBwrap(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("bubblewrap runs on Linux only")
	}
	bin := t.TempDir()
	text := "#!/bin/sh\n[ \"$1\" = --version ] && { echo bubblewrap 9.9.9; exit 0; }\n" + script + "\n"
	if err := os.WriteFile(filepath.Join(bin, "bwrap"), []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestDoctorSaysLanesAreNotSandboxed(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	code, out := doctor(t, lane)
	if code != 0 || !strings.Contains(out, "info  lanes are not sandboxed and can read the App key and board token") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestDoctorRunsATrialSandbox(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	overlayFor(t, lane, "[host]\nsandbox = \"bubblewrap\"\n")
	fakeBwrap(t, "exit 0")
	code, out := doctor(t, lane)
	if code != 0 || !strings.Contains(out, "ok    the sandbox runs a trial (bubblewrap 9.9.9)\n") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestDoctorFailsWhenTheTrialSandboxFails(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	overlayFor(t, lane, "[host]\nsandbox = \"bubblewrap\"\n")
	fakeBwrap(t, "echo 'bwrap: no user namespaces' >&2; exit 1")
	code, out := doctor(t, lane)
	failing := lines(out, "FAIL")
	if code != 1 || len(failing) != 1 || !strings.Contains(failing[0], "the sandbox runs a trial") ||
		!strings.Contains(out, "no user namespaces") || !strings.Contains(out, "fix: install bubblewrap") {
		t.Fatalf("code %d\n%s", code, out)
	}
}
