package adapter

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// sandboxOverlay loads a project of acme-widgets with the overlay text, on a made-up host
// whose user home is returned.
func sandboxOverlay(t *testing.T, text func(user string) string) (*Adapter, string, error) {
	t.Helper()
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("HYPERION_HOME", "")
	dir, overlayDir := t.TempDir(), t.TempDir()
	for p, s := range map[string]string{
		filepath.Join(dir, FileName):                   "[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\n[commands]\nverify = \"make verify\"\n",
		filepath.Join(overlayDir, "acme-widgets.toml"): text(user),
	} {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a, _, err := LoadFrom(dir, overlayDir)
	return a, user, err
}

func TestOverlayTakesTheSandboxKeys(t *testing.T) {
	a, user, err := sandboxOverlay(t, func(user string) string {
		return "[host]\nsandbox = \"bubblewrap\"\nsandbox_read_only = [" +
			strconv.Quote(filepath.Join(user, "toolchain")) + "]\n"
	})
	if err != nil {
		t.Fatal(err)
	}
	if a.Host.Sandbox != "bubblewrap" || !slices.Equal(a.Host.SandboxReadOnly, []string{filepath.Join(user, "toolchain")}) {
		t.Fatalf("host = %+v", a.Host)
	}
	if got := a.OverlayKeys(); !slices.Equal(got, []string{"host.sandbox", "host.sandbox_read_only"}) {
		t.Fatalf("overlay keys = %q", got)
	}
}

func TestOverlayRefusesABadSandboxSetting(t *testing.T) {
	for name, c := range map[string]struct{ key, path, value string }{
		"another tool":   {key: "host.sandbox", value: "docker"},
		"empty":          {key: "host.sandbox", value: ""},
		"ssh keys":       {key: "host.sandbox_read_only", path: ".ssh"},
		"the real home":  {key: "host.sandbox_read_only", path: "."},
		"hyperion home":  {key: "host.sandbox_read_only", path: ".hyperion"},
		"gh config":      {key: "host.sandbox_read_only", path: ".config/gh"},
		"a relative one": {key: "host.sandbox_read_only", value: "toolchain"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := sandboxOverlay(t, func(user string) string {
				v := c.value
				if c.path != "" {
					v = filepath.Join(user, filepath.FromSlash(c.path))
				}
				if c.key == "host.sandbox" {
					return "[host]\nsandbox = " + strconv.Quote(v) + "\n"
				}
				return "[host]\nsandbox_read_only = [" + strconv.Quote(v) + "]\n"
			})
			if err == nil || !strings.Contains(err.Error(), c.key+":") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}
