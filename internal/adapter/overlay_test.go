package adapter

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// overlayProject makes a repository root holding the committed adapter and a separate
// directory for the host's overlay files, and returns both.
func overlayProject(t *testing.T, adapterText string) (root, cfg string) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "acme-widgets")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, FileName), []byte(adapterText), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, t.TempDir()
}

func writeOverlay(t *testing.T, cfg, text string) string {
	t.Helper()
	p := filepath.Join(cfg, "acme-widgets.toml")
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// committed is the adapter every overlay test starts from: a shared ceiling of three lanes,
// a harness order and a merge rule the overlay may not touch.
const committed = `[project]
board     = "acme/3"
max_lanes = 3

[commands]
verify = "make verify"

[harness]
order = ["claude", "agy"]

[merge]
auto = "squash"
`

func TestOverlayHostKeysChangeThisHostOnly(t *testing.T) {
	root, cfg := overlayProject(t, committed)
	p := writeOverlay(t, cfg, `
[host]
name     = "workbench"
lanes    = 2
worktree = "../lanes/{slug}"

[harness]
order = ["agy"]

[models]
route               = true
large_min_remaining = 50

[models.claude]
large = "claude-large-x"
`)
	a, path, err := LoadFrom(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(root, FileName) {
		t.Fatalf("path %q", path)
	}
	if !reflect.DeepEqual(a.Harness.Order, []string{"agy"}) || !a.Models.Route || a.Models.LargeMinRemaining != 50 ||
		a.Models.Claude.Large != "claude-large-x" {
		t.Fatalf("host keys not applied: %+v %+v", a.Harness, a.Models)
	}
	if a.Host.Name != "workbench" || a.Host.Lanes != 2 || a.Host.Worktree != "../lanes/{slug}" ||
		a.Project.Worktree != "../lanes/{slug}" {
		t.Fatalf("host not applied: %+v, worktree %q", a.Host, a.Project.Worktree)
	}
	if a.Overlay != p {
		t.Fatalf("overlay %q, want %q", a.Overlay, p)
	}
	// The shared ceiling and the policy keys stay the committed ones.
	if a.Project.MaxLanes != 3 || a.Merge.Auto != "squash" || a.Commands.Verify != "make verify" {
		t.Fatalf("policy changed: %+v", *a)
	}

	// The same adapter bytes, read without an overlay, are the committed values: another
	// host (or a read of the default branch) sees none of it.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Parse(data, path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(b.Harness.Order, []string{"claude", "agy"}) || b.Models.Route || !reflect.DeepEqual(b.Host, Host{}) ||
		b.Overlay != "" || b.Project.Worktree != "../acme-widgets-{slug}" {
		t.Fatalf("Parse saw the overlay: %+v", *b)
	}
}

func TestOverlayMissingFileChangesNothing(t *testing.T) {
	root, cfg := overlayProject(t, committed)
	withOverlay, _, err := LoadFrom(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(root, FileName))
	plain, err := Parse(data, filepath.Join(root, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if withOverlay.Overlay != "" || !reflect.DeepEqual(withOverlay.Harness, plain.Harness) ||
		!reflect.DeepEqual(withOverlay.Models, plain.Models) || !reflect.DeepEqual(withOverlay.Host, plain.Host) {
		t.Fatalf("a missing overlay changed %+v", *withOverlay)
	}
}

func TestOverlayRefusesPolicyKeysAndNamesThem(t *testing.T) {
	for name, text := range map[string]string{
		"merge.auto":                "[merge]\nauto = \"squash\"\n",
		"commands.verify":           "[commands]\nverify = \"true\"\n",
		"gates.human":               "[gates]\nhuman = []\n",
		"attribution.enabled":       "[attribution]\nenabled = false\n",
		"review.reviewers":          "[review]\nreviewers = [\"eve\"]\n",
		"claim.trusted_authors":     "[claim]\ntrusted_authors = [\"eve\"]\n",
		"context.extra":             "[context]\nextra = [\"x\"]\n",
		"project.max_lanes":         "[project]\nmax_lanes = 9\n",
		"project.board":             "[project]\nboard = \"acme/9\"\n",
		"deadlines.ci_minutes":      "[deadlines]\nci_minutes = 1\n",
		"rebase.auto":               "[rebase]\nauto = true\n",
		"labels.file":               "[labels]\nfile = \"x.yml\"\n",
		"commands.pre_pr beside ok": "[host]\nlanes = 1\n\n[commands]\npre_pr = \"true\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			key := strings.Fields(name)[0]
			root, cfg := overlayProject(t, committed)
			p := writeOverlay(t, cfg, text)
			_, _, err := LoadFrom(root, cfg)
			var bad *Errors
			if !errors.As(err, &bad) {
				t.Fatalf("want Errors, got %v", err)
			}
			if bad.File != p {
				t.Fatalf("errors name %q, want the overlay %q", bad.File, p)
			}
			found := false
			for _, e := range bad.List {
				if e.Key == key && strings.Contains(e.Msg, "policy") {
					found = true
				}
			}
			if !found {
				t.Fatalf("no policy error naming %q in %v", key, bad)
			}
		})
	}
}

func TestOverlayRefusesUnknownKeys(t *testing.T) {
	for key, text := range map[string]string{
		"host.nickname":   "[host]\nnickname = \"x\"\n",
		"harness.default": "[harness]\ndefault = \"agy\"\n",
		"models.cheap":    "[models]\ncheap = true\n",
		"widgets":         "widgets = 1\n",
	} {
		root, cfg := overlayProject(t, committed)
		writeOverlay(t, cfg, text)
		_, _, err := LoadFrom(root, cfg)
		var bad *Errors
		if !errors.As(err, &bad) {
			t.Fatalf("%s: want Errors, got %v", key, err)
		}
		found := false
		for _, e := range bad.List {
			if e.Key == key && strings.Contains(e.Msg, "unknown key") {
				found = true
			}
		}
		if !found {
			t.Errorf("no unknown-key error naming %q in %v", key, bad)
		}
	}
}

func TestOverlayChecksHostKeys(t *testing.T) {
	for key, text := range map[string]string{
		"host.lanes":                 "[host]\nlanes = 4\n", // above the project's ceiling of 3
		"host.lanes zero":            "[host]\nlanes = 0\n",
		"host.worktree":              "[host]\nworktree = \"../lanes\"\n", // no {slug}
		"host.name":                  "[host]\nname = \"a b\"\n",
		"host.verify_slots zero":     "[host]\nverify_slots = 0\n",
		"host.verify_slots":          "[host]\nverify_slots = 17\n",
		"harness.order[0]":           "[harness]\norder = [\"emacs\"]\n",
		"harness.order":              "[harness]\norder = []\n",
		"models.large_min_remaining": "[models]\nlarge_min_remaining = 101\n",
		"models.claude.small":        "[models.claude]\nsmall = \"has space\"\n",
	} {
		root, cfg := overlayProject(t, committed)
		p := writeOverlay(t, cfg, text)
		_, _, err := LoadFrom(root, cfg)
		var bad *Errors
		if !errors.As(err, &bad) || bad.File != p {
			t.Fatalf("%s: want Errors in the overlay, got %v", key, err)
		}
		want := strings.Fields(key)[0]
		found := false
		for _, e := range bad.List {
			if e.Key == want {
				found = true
			}
		}
		if !found {
			t.Errorf("no error naming %q in %v", want, bad)
		}
	}
}

func TestOverlayIsReadFromTheConfigDirectoryOnly(t *testing.T) {
	root, cfg := overlayProject(t, committed)
	// A file an agent could write in the checkout, or any worktree, is never read.
	for _, p := range []string{
		filepath.Join(root, "acme-widgets.toml"),
		filepath.Join(root, ".hyperion.local.toml"),
		filepath.Join(root, ".hyperion", "acme-widgets.toml"),
	} {
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte("[harness]\norder = [\"agy\"]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a, _, err := LoadFrom(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.Harness.Order, []string{"claude", "agy"}) || a.Overlay != "" {
		t.Fatalf("read an overlay from the checkout: %+v", a.Harness)
	}
}

func TestCommittedAdapterCannotSetHostKeys(t *testing.T) {
	_, err := Parse([]byte(committed+"\n[host]\nlanes = 1\n"), "/x/.hyperion.toml")
	var bad *Errors
	if !errors.As(err, &bad) {
		t.Fatalf("want Errors, got %v", err)
	}
	found := false
	for _, e := range bad.List {
		if e.Key == "host.lanes" || e.Key == "host" {
			found = true
		}
	}
	if !found {
		t.Fatalf("[host] in the committed adapter was accepted: %v", bad)
	}
}

func TestOverlayOrigins(t *testing.T) {
	root, cfg := overlayProject(t, committed)
	p := writeOverlay(t, cfg, "[host]\nlanes = 2\n\n[models]\nroute = true\n")
	a, path, err := LoadFrom(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, k := range a.HostKeys() {
		got[k.Key] = k.Source
	}
	want := map[string]string{
		"host.lanes":                 p,
		"harness.order":              path, // set in the committed adapter
		"models.route":               p,
		"models.large_min_remaining": "default",
		"models.claude.small":        "default",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s from %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
	if _, ok := got["host.name"]; ok {
		t.Errorf("host.name listed though unset: %v", got)
	}
}

func TestHostOverlayIsFoundThroughTheHome(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("HYPERION_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	check := func(want string) {
		t.Helper()
		if got, err := hostOverlay("acme-widgets"); err != nil || got != want {
			t.Errorf("got %q, %v; want %q", got, err, want)
		}
	}
	check(filepath.Join(user, ".config", "hyperion", "acme-widgets.toml"))
	mine := filepath.Join(user, ".hyperion", "acme-widgets.toml")
	if err := os.MkdirAll(filepath.Dir(mine), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mine, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	check(mine)
	t.Setenv("HYPERION_HOME", "relative")
	if got, err := hostOverlay("acme-widgets"); err == nil {
		t.Errorf("a relative HYPERION_HOME gave %q", got)
	}
}
