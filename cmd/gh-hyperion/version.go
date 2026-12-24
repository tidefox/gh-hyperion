package main

import (
	"fmt"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
)

// pseudoVersion is the version Go gives a build of a commit without a tag of its own: the patch
// after the last tag's, or v0.0.0 with none, then the commit's time and hash.
var pseudoVersion = regexp.MustCompile(`^(v\d+\.\d+\.)(\d+)-(0\.)?\d{14}-([0-9a-f]{12})$`)

// buildVersion is this build's version in a few characters.
func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown build"
	}
	return versionOf(info)
}

// versionOf is the tag a build is of; for one of a later commit the last tag, a plus and the
// commit, as v0.4.0+dc26f40; and "modified" for one of files that were not committed.
func versionOf(info *debug.BuildInfo) string {
	var revision string
	var modified bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	v, dirty := strings.CutSuffix(info.Main.Version, "+dirty")
	if p := pseudoVersion.FindStringSubmatch(v); p != nil {
		commit := p[4][:7]
		patch, err := strconv.Atoi(p[2])
		if p[3] != "" && err == nil && patch > 0 {
			v = fmt.Sprintf("%s%d+%s", p[1], patch-1, commit)
		} else {
			v = "dev+" + commit
		}
	}
	if v == "" || v == "(devel)" {
		v = "dev"
		if len(revision) >= 7 {
			v += "+" + revision[:7]
		}
	}
	if dirty || modified {
		v += " modified"
	}
	return v
}
