package main

import (
	"runtime/debug"
	"testing"
)

func TestTheVersionSaysWhichBuildThisIs(t *testing.T) {
	const rev = "dc26f40aac0220956fa18a182c93e3785c0b085e"
	for _, c := range []struct {
		main, revision, modified, want string
	}{
		{"v0.4.0", rev, "false", "v0.4.0"},
		{"v0.4.1-0.20261224201134-dc26f40aac02", rev, "false", "v0.4.0+dc26f40"},
		{"v0.4.1-0.20261224201134-dc26f40aac02+dirty", rev, "true", "v0.4.0+dc26f40 modified"},
		{"v0.0.0-20261224201134-dc26f40aac02", rev, "false", "dev+dc26f40"},
		{"v1.0.0-rc.1", rev, "false", "v1.0.0-rc.1"},
		{"(devel)", rev, "true", "dev+dc26f40 modified"},
		{"(devel)", "", "", "dev"},
		{"", "", "", "dev"},
	} {
		info := &debug.BuildInfo{Main: debug.Module{Version: c.main}}
		if c.revision != "" {
			info.Settings = []debug.BuildSetting{{Key: "vcs.revision", Value: c.revision}, {Key: "vcs.modified", Value: c.modified}}
		}
		if got := versionOf(info); got != c.want {
			t.Errorf("%q at %q is %q, not %q", c.main, c.revision, got, c.want)
		}
	}
}
