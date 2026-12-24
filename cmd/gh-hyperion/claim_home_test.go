package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// A lane is denied the home and both old directories, and keeps its own config directory,
// which is in the home's lanes/ (docs/adr/0037-open-as-an-app.md).
func TestClaimDeniesALaneBothLocations(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	mine := os.Getenv(home.Env) // there already: it holds the yes to the project
	info := claimed(t, e)

	if want := filepath.Join(mine, "lanes", "acme-widgets", info.Item+".claude"); info.ConfigDir != want {
		t.Fatalf("config dir %q, want %q", info.ConfigDir, want)
	}
	b, err := os.ReadFile(info.Settings)
	if err != nil {
		t.Fatal(err)
	}
	for _, tree := range []string{
		mine + "/state/**",
		os.Getenv("XDG_CONFIG_HOME") + "/hyperion/**",
		os.Getenv("XDG_STATE_HOME") + "/hyperion/**",
	} {
		for _, tool := range []string{"Read", "Edit"} {
			if rule := tool + "(/" + tree + ")"; !strings.Contains(string(b), rule) {
				t.Errorf("no deny rule %s", rule)
			}
		}
	}
	// The one rule inside lanes/ is on the lane's credentials file (ADR 0021).
	for _, rule := range []string{"(/" + mine + "/**)", "(/" + mine + "/lanes)", "(/" + mine + "/lanes/**)"} {
		if strings.Contains(string(b), rule) {
			t.Errorf("a deny rule %s covers the lane's own config directory", rule)
		}
	}
	if err := lanerec.RemoveState(e.jr, info.Project, info.Item); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(info.ConfigDir); !os.IsNotExist(err) {
		t.Errorf("%s is still there: %v", info.ConfigDir, err)
	}
}
