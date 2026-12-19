package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// overlayFor writes the host overlay of the project at dir, under the XDG_CONFIG_HOME the
// test already set, and returns its path.
func overlayFor(t *testing.T, dir, text string) string {
	t.Helper()
	a, _, err := loadProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "hyperion", a.Project.Name+".toml")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDoctorShowsTheHostOverlayAndTheKeysItSet(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	p := overlayFor(t, lane, "[host]\nname = \"bench\"\n\n[models]\nroute = true\n")
	code, out := doctor(t, lane)
	if code != 0 || strings.Contains(out, "FAIL") {
		t.Fatalf("code %d\n%s", code, out)
	}
	want := "info  host overlay: " + p + " sets host.name, models.route\n"
	if !strings.Contains(out, want) {
		t.Fatalf("doctor does not show the overlay %q:\n%s", want, out)
	}
}

func TestDoctorSaysWhenThereIsNoOverlay(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	code, out := doctor(t, lane)
	if code != 0 || strings.Contains(out, "host overlay") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestDoctorFailsOnAPolicyKeyInTheOverlay(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	p := overlayFor(t, lane, "[merge]\nauto = \"merge\"\n")
	code, out := doctor(t, lane)
	failing := lines(out, "FAIL")
	if code != 1 || len(failing) != 1 || !strings.Contains(failing[0], "the adapter loads") ||
		!strings.Contains(out, p+": merge.auto: is a policy key") {
		t.Fatalf("code %d\n%s", code, out)
	}
}
