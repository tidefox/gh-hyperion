package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/home"
)

// noYes is a claim fixture in a home of its own with no yes for its repository.
func noYes(t *testing.T) *claimEnv {
	t.Helper()
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	t.Setenv(home.Env, filepath.Join(t.TempDir(), "home"))
	// And no state yet, so that a test can see that none was written.
	if err := os.Remove(e.jr.Root); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestHeadlessCommandsRefuseAnUntrustedFolder(t *testing.T) {
	for name, args := range map[string][]string{
		"foreman start":       {"foreman", "start"},
		"foreman run":         {"foreman", "run", "--once"},
		"foreman run --dry":   {"foreman", "run", "--once", "--dry"},
		"claim":               {"claim"},
		"claim --self":        {"claim", "--self", "--harness", "claude-code"},
		"lane start":          {"lane", "start"},
		"lane start --reopen": {"lane", "start", "--reopen", "PVTI_acme"},
	} {
		t.Run(name, func(t *testing.T) {
			e := noYes(t)
			code, _, errb := hyp(append(args, "-C", e.root)...)
			if code != 1 || !strings.Contains(errb, "not trusted") || !strings.Contains(errb, "run hyp there once") {
				t.Fatalf("code %d, stderr %q", code, errb)
			}
			if ops := e.s.Ops(); len(ops) != 0 {
				t.Errorf("GitHub was asked: %v", ops)
			}
			for what, path := range map[string]string{"state": e.jr.Root, "home": os.Getenv(home.Env)} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("the %s directory was written: %v", what, err)
				}
			}
		})
	}
}

func TestATrustFileThatCannotBeReadRefusesAHeadlessClaim(t *testing.T) {
	e := noYes(t)
	if err := os.MkdirAll(os.Getenv(home.Env), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trustFile(), []byte("{acme"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 || !strings.Contains(errb, "trust file") || !strings.Contains(errb, "run hyp there once") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if b, _ := os.ReadFile(trustFile()); string(b) != "{acme" {
		t.Errorf("the file was changed: %q", b)
	}
}

// A running foreman claims and reopens through these, not through the commands.
func TestARunningForemanIsNotHeldByTrust(t *testing.T) {
	e := noYes(t)
	var b strings.Builder
	if _, err := foremanClaim(t.Context(), claimOpts{dir: e.root, model: "claude-sonnet-5-5"}, &b); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorSaysWhetherTheFolderIsTrusted(t *testing.T) {
	e := noYes(t)
	_, out, _ := hyp("doctor", "-C", e.root)
	if !strings.Contains(out, "FAIL  the folder is trusted") || !strings.Contains(out, "run hyp there once") {
		t.Errorf("untrusted:\n%s", out)
	}
	trustRepo(t, e.root)
	_, out, _ = hyp("doctor", "-C", e.root)
	if !strings.Contains(out, "ok    the folder is trusted") {
		t.Errorf("trusted:\n%s", out)
	}
}
