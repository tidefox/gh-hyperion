package adapter

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseRootPlaceholderValid(t *testing.T) {
	cmds := []string{
		"{root}/scripts/scrub.sh",
		"go test ./... && {root}/scripts/scrub.sh",
		`(test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }) && go vet ./... && {root}/scripts/scrub.sh`,
		`"{root}/scripts/scrub.sh"`,
		`'{root}/scripts/scrub.sh'`,
		`"{root}"/scripts/scrub.sh`,
		`'{root}'/scripts/scrub.sh`,
		"make -C {root} pre-pr",
		`make -C "{root}" pre-pr`,
		"FOO={root}/cfg {root}/scripts/check.sh",
		"PATH={root}/bin:$PATH check",
		"PATH=$PATH:{root}/bin check",
		`"{root}/my scripts/scrub.sh" --flag`,
		`sh -c "make -C {root} pre-pr"`,
		`sh -c "{root}/scripts/scrub.sh && cd .."`,
		`sh -c "{root}/scripts/scrub.sh ../arg"`,
		`out="$({root}/scripts/check.sh)"`,
		`{root}/./scripts/scrub.sh`,
		`{root}/`,
	}
	for _, key := range []string{"commands.verify", "commands.pre_pr", "commands.cleanup"} {
		for _, cmd := range cmds {
			t.Run(key+"/"+cmd, func(t *testing.T) {
				var old string
				switch key {
				case "commands.verify":
					old = `"make verify"`
				case "commands.pre_pr":
					old = `"make pre-pr"`
				case "commands.cleanup":
					old = `"make clean"`
				}
				// Use basic TOML string escaping so any quotes in cmd parse cleanly.
				escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(cmd)
				text := strings.Replace(full, old, `"`+escaped+`"`, 1)
				if _, err := Parse([]byte(text), "/x/.hyperion.toml"); err != nil {
					t.Fatalf("Parse rejected valid %s = %q: %v", key, cmd, err)
				}
			})
		}
	}
}

func TestParseRootPlaceholderErrors(t *testing.T) {
	badPaths := []struct {
		name string
		cmd  string
		want string
	}{
		{"parent dir", "{root}/../evil.sh", ".."},
		{"nested parent dir", "{root}/scripts/../../evil.sh", ".."},
		{"same-level parent dir", "{root}/scripts/../scrub.sh", ".."},
		{"bare parent dir", "{root}/..", ".."},
		{"double quoted parent", `"{root}/../evil.sh"`, ".."},
		{"single quoted parent", `'{root}/../evil.sh'`, ".."},
		{"concat quoted parent", `"{root}"/../evil.sh`, ".."},
		{"quoted sh -c parent", `sh -c "{root}/.. --flag"`, ".."},
		{"sibling suffix", "{root}-other/evil.sh", "followed by '/'"},
		{"word suffix", "{root}foo", "followed by '/'"},
		{"concat quoted suffix", `"{root}"-other/evil.sh`, "followed by '/'"},
		{"slash prefix", "/tmp/{root}/scripts/scrub.sh", "must start a path"},
		{"rel prefix", "../{root}/scripts/scrub.sh", "must start a path"},
		{"word prefix", "foo{root}/scripts/scrub.sh", "must start a path"},
		{"quoted word prefix", `foo"{root}/scripts/scrub.sh"`, "must start a path"},
		{"after closed quote", `"foo"{root}/scripts/scrub.sh`, "must start a path"},
		{"after closed quote space", `"foo "{root}/scripts/scrub.sh`, "must start a path"},
		{"nested placeholder", "{root}/scripts/{root}", "must start a path"},
	}
	for _, tc := range badPaths {
		t.Run(tc.name, func(t *testing.T) {
			escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(tc.cmd)
			text := strings.Replace(full, `"make pre-pr"`, `"`+escaped+`"`, 1)
			_, err := Parse([]byte(text), "/x/.hyperion.toml")
			var es *Errors
			if !errors.As(err, &es) {
				t.Fatalf("got %v, want *Errors for %q", err, tc.cmd)
			}
			found := false
			for _, p := range es.List {
				if p.Key == "commands.pre_pr" && strings.Contains(p.Msg, tc.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("no commands.pre_pr error containing %q in:\n%v", tc.want, err)
			}
		})
	}

	// scan and deliver do not expand {root}.
	for _, tc := range []struct {
		key, old string
	}{
		{"commands.scan", `"make scan-text"`},
		{"commands.deliver", `"/deliver"`},
	} {
		t.Run(tc.key+" rejects {root}", func(t *testing.T) {
			text := strings.Replace(full, tc.old, `"{root}/scripts/x.sh"`, 1)
			_, err := Parse([]byte(text), "/x/.hyperion.toml")
			var es *Errors
			if !errors.As(err, &es) {
				t.Fatalf("got %v, want *Errors", err)
			}
			found := false
			for _, p := range es.List {
				if p.Key == tc.key && strings.Contains(p.Msg, "{root}") {
					found = true
				}
			}
			if !found {
				t.Fatalf("no %s error mentioning {root} in:\n%v", tc.key, err)
			}
		})
	}
}

func TestExpandRootUnchangedWithoutPlaceholder(t *testing.T) {
	got, err := ExpandRoot("go vet ./... && go test ./...", "")
	if err != nil || got != "go vet ./... && go test ./..." {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestExpandRootQuotingAndShellExecution(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	for _, dirName := range []string{"acme-widgets", "my project", "owner's repo"} {
		t.Run(dirName, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), dirName)
			scripts := filepath.Join(root, "scripts")
			if err := os.MkdirAll(scripts, 0o755); err != nil {
				t.Fatal(err)
			}
			script := filepath.Join(scripts, "check.sh")
			if err := os.WriteFile(script, []byte("#!/bin/sh\necho ok-from-root\n"), 0o755); err != nil {
				t.Fatal(err)
			}

			for _, tmpl := range []string{
				"{root}/scripts/check.sh",
				`"{root}/scripts/check.sh"`,
				`'{root}/scripts/check.sh'`,
				`"{root}"/scripts/check.sh`,
				`out="$({root}/scripts/check.sh)" && printf '%s\n' "$out"`,
			} {
				expanded, err := ExpandRoot(tmpl, root)
				if err != nil {
					t.Fatalf("ExpandRoot(%q): %v", tmpl, err)
				}
				out, err := exec.Command("sh", "-c", expanded).CombinedOutput()
				if err != nil || strings.TrimSpace(string(out)) != "ok-from-root" {
					t.Errorf("tmpl %q -> %q: out=%q, err=%v", tmpl, expanded, out, err)
				}
			}
		})
	}
}

func TestExpandRootSymlinkContainment(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(filepath.Join(root, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "scripts", "real.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "evil.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Symlink staying inside root: allowed.
	if err := os.Symlink("./real.sh", filepath.Join(root, "scripts", "inside-link.sh")); err != nil {
		t.Fatal(err)
	}
	// File symlink escaping root: refused.
	if err := os.Symlink(filepath.Join(outside, "evil.sh"), filepath.Join(root, "scripts", "escape-file.sh")); err != nil {
		t.Fatal(err)
	}
	// Directory symlink escaping root: refused even for a file not yet there.
	if err := os.Symlink(outside, filepath.Join(root, "scripts", "escape-dir")); err != nil {
		t.Fatal(err)
	}
	// Broken symlink: refused.
	if err := os.Symlink(filepath.Join(outside, "missing.sh"), filepath.Join(root, "scripts", "broken.sh")); err != nil {
		t.Fatal(err)
	}

	for _, okCmd := range []string{
		"{root}/scripts/real.sh",
		"{root}/scripts/inside-link.sh",
		"{root}/scripts/not-yet-created.sh",
		"make -C {root} pre-pr",
	} {
		if _, err := ExpandRoot(okCmd, root); err != nil {
			t.Errorf("ExpandRoot(%q) failed: %v", okCmd, err)
		}
	}

	for _, badCmd := range []string{
		"{root}/scripts/escape-file.sh",
		"{root}/scripts/escape-dir/evil.sh",
		"{root}/scripts/escape-dir/nonexistent.sh",
		"{root}/scripts/broken.sh",
		`sh -c "{root}/scripts/escape-file.sh --arg"`,
		"{root}/../outside/evil.sh",
	} {
		if _, err := ExpandRoot(badCmd, root); err == nil {
			t.Errorf("ExpandRoot(%q) succeeded, want error", badCmd)
		}
	}
}
