package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// overlayHost points XDG_CONFIG_HOME at an empty directory and returns the file the host
// overlay of the project in project() would be.
func overlayHost(t *testing.T) string {
	t.Helper()
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("HYPERION_MAX_LANES", "")
	dir := filepath.Join(cfg, "hyperion")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "acme-widgets.toml")
}

func TestAdapterCheckShowsTheOverlayAndWhereHostKeysCameFrom(t *testing.T) {
	noBoardToken(t)
	overlay := overlayHost(t)
	if err := os.WriteFile(overlay, []byte("[host]\nname = \"bench\"\nlanes = 1\n\n[harness]\norder = [\"agy\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, sub := project(t, goodAdapter)
	var out, errb bytes.Buffer
	if code := run([]string{"adapter", "check", "-C", sub}, &out, &errb); code != 0 {
		t.Fatalf("code %d, out %q, err %q", code, out.String(), errb.String())
	}
	got := out.String()
	for _, want := range []string{
		"adapter: " + filepath.Join(root, ".hyperion.toml") + " ok (project acme-widgets, board acme/3, 2 lanes)\n",
		"overlay: " + overlay + " sets host.name, host.lanes, harness.order\n",
		"host.lanes = 1 (" + overlay + ")\n",
		"harness.order = agy (" + overlay + ")\n",
		"models.route = false (default)\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
}

func TestAdapterCheckWithoutAnOverlayIsUnchanged(t *testing.T) {
	noBoardToken(t)
	overlayHost(t)
	root, sub := project(t, goodAdapter)
	var out, errb bytes.Buffer
	if code := run([]string{"adapter", "check", "-C", sub}, &out, &errb); code != 0 {
		t.Fatalf("code %d, err %q", code, errb.String())
	}
	want := "adapter: " + filepath.Join(root, ".hyperion.toml") + " ok (project acme-widgets, board acme/3, 2 lanes)\nreviewer: none (default)\n"
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}

func TestAdapterCheckRefusesAPolicyKeyInTheOverlay(t *testing.T) {
	noBoardToken(t)
	overlay := overlayHost(t)
	if err := os.WriteFile(overlay, []byte("[merge]\nauto = \"squash\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, sub := project(t, goodAdapter)
	var out, errb bytes.Buffer
	if code := run([]string{"adapter", "check", "-C", sub}, &out, &errb); code != 1 {
		t.Fatalf("code %d, want 1; out %q, err %q", code, out.String(), errb.String())
	}
	if got := out.String(); !strings.Contains(got, overlay+": merge.auto: is a policy key") {
		t.Fatalf("the refusal does not name the file and key: %q", got)
	}
}

func TestAdapterCheckJSONCarriesTheOverlay(t *testing.T) {
	noBoardToken(t)
	overlay := overlayHost(t)
	if err := os.WriteFile(overlay, []byte("[host]\nlanes = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, sub := project(t, goodAdapter)
	var out, errb bytes.Buffer
	if code := run([]string{"adapter", "check", "--json", "-C", sub}, &out, &errb); code != 0 {
		t.Fatalf("code %d, err %q", code, errb.String())
	}
	var got struct {
		Host    struct{ Lanes int }
		Overlay string
		Origins map[string]string `json:"host_origins"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Host.Lanes != 1 || got.Overlay != overlay || got.Origins["host.lanes"] != overlay {
		t.Fatalf("got %+v", got)
	}
}

// A claim stops on a bad overlay before it changes anything, as it does on a bad adapter.
func TestLoadProjectStopsOnABadOverlay(t *testing.T) {
	overlay := overlayHost(t)
	if err := os.WriteFile(overlay, []byte("[commands]\nverify = \"true\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, sub := project(t, goodAdapter)
	_, _, err := loadProject(sub)
	if err == nil || !strings.Contains(err.Error(), "commands.verify") || !strings.Contains(err.Error(), overlay) {
		t.Fatalf("loadProject: %v", err)
	}
}
