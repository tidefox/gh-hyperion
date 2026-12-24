package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
)

// A foreman started inside a linked worktree is rooted at the main checkout and takes its
// adapter: the worktree is removed when its lane is done.
func TestForemanStartInALinkedWorktreeUsesTheMainCheckout(t *testing.T) {
	for name, args := range map[string][]string{
		"hyp":               nil,
		"hyp foreman start": {"foreman", "start"},
	} {
		for adapterName, inWorktree := range map[string]string{
			"another adapter": strings.Replace(headlessAdapter, "acme-widgets", "acme-gadgets", 1),
			"no adapter":      "",
		} {
			t.Run(name+", "+adapterName, func(t *testing.T) {
				e, _, _ := bareEnv(t)
				bareStart = startForeman
				ranForeman(t, e, foreman.RunInfo{PID: 1, Since: time.Now().Add(-24 * time.Hour), Model: "acme-model"})

				wt := filepath.Join(t.TempDir(), "acme-lane")
				gitIn(t, e.root, "worktree", "add", "-q", "-b", "acme-lane", wt)
				path := filepath.Join(wt, ".hyperion.toml")
				if inWorktree == "" {
					if err := os.RemoveAll(path); err != nil {
						t.Fatal(err)
					}
				} else if err := os.WriteFile(path, []byte(inWorktree), 0o644); err != nil {
					t.Fatal(err)
				}
				sub := filepath.Join(wt, "sub")
				if err := os.Mkdir(sub, 0o755); err != nil {
					t.Fatal(err)
				}
				t.Chdir(sub) // a directory the main checkout does not have

				// A stand-in for hyp that records where and how it was run, and takes no lock.
				rec := filepath.Join(t.TempDir(), "ran")
				stub := filepath.Join(t.TempDir(), "hyp")
				script := "#!/bin/sh\n{ pwd -P; printf '%s\\n' \"$@\"; } > '" + rec + "'\n"
				if err := os.WriteFile(stub, []byte(script), 0o700); err != nil {
					t.Fatal(err)
				}
				hypBinary = func() (string, error) { return stub, nil }

				_, _, errb := hyp(args...)
				got, err := os.ReadFile(rec)
				if err != nil {
					t.Fatalf("no foreman was run: %v (stderr %q)", err, errb)
				}
				lines := strings.Split(strings.TrimSpace(string(got)), "\n")
				root, err := filepath.EvalSymlinks(e.root)
				if err != nil {
					t.Fatal(err)
				}
				if lines[0] != root {
					t.Errorf("run in %q, want %q", lines[0], root)
				}
				last, err := filepath.EvalSymlinks(lines[len(lines)-1])
				if err != nil || last != root || lines[len(lines)-2] != "-C" {
					t.Errorf("rooted at %q, want -C %q", lines[1:], root)
				}
				// The last run is found under the main checkout's project name.
				if args == nil && !strings.Contains(string(got), "acme-model") {
					t.Errorf("not the main checkout's project: %q", lines[1:])
				}
			})
		}
	}
}
