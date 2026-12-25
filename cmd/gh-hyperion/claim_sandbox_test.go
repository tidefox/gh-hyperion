//go:build unix

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/lane"
)

const (
	workingBwrap = `[ "$1" = --version ] && { echo "bubblewrap 0.0"; exit 0; }
while [ "$1" != -- ]; do [ "$1" = --chdir ] && cd "$2"; shift; done
shift
exec "$@"
`
	refusingBwrap = `[ "$1" = --version ] && { echo "bubblewrap 0.0"; exit 0; }
echo "bwrap: no user namespaces" >&2
exit 1
`
)

// standInBwrap puts a bwrap on PATH that is script: a claim's and a reopen's trial can be
// tested where there is no bwrap.
func standInBwrap(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("bubblewrap is Linux only")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "bwrap"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// sandboxEnv is a claim environment whose host overlay opts in to the sandbox.
func sandboxEnv(t *testing.T, bwrap string) *claimEnv {
	t.Helper()
	standInBwrap(t, bwrap)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	adapterToml := strings.Replace(claimAdapter, `cleanup = "make clean"`, `cleanup = "true"`, 1)
	e := newClaimEnv(t, adapterToml, "claim-items.json", writeOps)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	hypBinary = func() (string, error) { return self, nil } // newClaimEnv puts it back
	optIn(t)
	return e
}

func optIn(t *testing.T) {
	t.Helper()
	overlay := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "hyperion", "acme-widgets.toml")
	if err := os.MkdirAll(filepath.Dir(overlay), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlay, []byte("[host]\nsandbox = \"bubblewrap\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestClaimRefusesWhenTheSandboxTrialFails(t *testing.T) {
	e := sandboxEnv(t, refusingBwrap)
	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 || !strings.Contains(errb, "no user namespaces") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	for _, op := range []string{"SetStatus", "SetText", "SetNumber", "ConvertDraft"} {
		if _, ok := e.s.Last(op); ok {
			t.Errorf("the claim wrote to the board: %s", op)
		}
	}
	if dirs, _ := filepath.Glob(filepath.Join(filepath.Dir(e.root), "*")); len(dirs) != 1 {
		t.Errorf("the claim left %v", dirs)
	}
}

func TestReopenOnASandboxHostGoesToNeedsYouWhenItCannotBeSandboxed(t *testing.T) {
	for name, tc := range map[string]struct {
		optInFirst bool
		bwrap      string
		want       string
	}{
		"the trial fails":          {true, refusingBwrap, "no user namespaces"},
		"claimed before opting in": {false, workingBwrap, lane.ErrNotClone.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			e := sandboxEnv(t, workingBwrap)
			overlay := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "hyperion", "acme-widgets.toml")
			if !tc.optInFirst {
				if err := os.Remove(overlay); err != nil {
					t.Fatal(err)
				}
			}
			code, out, errb := hyp("claim", "-C", e.root)
			if code != 0 {
				t.Fatalf("claim: code %d, stderr %q", code, errb)
			}
			var info lane.Info
			if err := json.Unmarshal([]byte(out), &info); err != nil {
				t.Fatal(err)
			}
			optIn(t)
			standInBwrap(t, tc.bwrap)
			e.s.Reset("Items").On("Items", "claim-items-running.json")
			before, _ := e.jr.Read("acme-widgets", info.Item)
			code, _, errb = hyp("lane", "start", "-C", e.root, "--reopen", info.Item)
			if code != 1 || !strings.Contains(errb, tc.want) {
				t.Fatalf("code %d, stderr %q", code, errb)
			}
			es, _ := e.jr.Read("acme-widgets", info.Item)
			var kinds []string
			for _, en := range es[len(before):] {
				kinds = append(kinds, en.Kind)
			}
			if strings.Join(kinds, ",") != "needs_you" {
				t.Errorf("journal gained %v; stderr %q", kinds, errb)
			}
		})
	}
}
