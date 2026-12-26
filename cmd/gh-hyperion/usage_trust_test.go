package main

import (
	"strings"
	"testing"
)

// Every command that calls requireTrust says in its usage that it refuses an untrusted folder,
// and what to do about it.
func TestUsageNamesTheTrustRefusal(t *testing.T) {
	for _, c := range []struct {
		command, usage string
	}{
		{"claim", claimUsage},
		{"foreman run", foremanUsage},
		{"foreman start", foremanUsage},
		{"lane start", laneUsage},
	} {
		t.Run(c.command, func(t *testing.T) {
			entry := usageEntry(c.usage, c.command)
			if entry == "" {
				t.Fatalf("no usage entry for %q", c.command)
			}
			for _, want := range []string{"not yet trusted is refused", "run hyp there once"} {
				if !strings.Contains(entry, want) {
					t.Errorf("the usage of %q does not say %q:\n%s", c.command, want, entry)
				}
			}
		})
	}
}

// usageEntry is command's own part of usage, its lines joined by single spaces: its synopsis
// lines and the text under them, up to the next command.
func usageEntry(usage, command string) string {
	var entry []string
	in, described := false, false
	for _, line := range strings.Split(usage, "\n") {
		if strings.HasPrefix(line, "  gh-hyperion ") {
			named := strings.HasPrefix(line, "  gh-hyperion "+command+" ")
			// A second synopsis line of the same command goes on with its entry.
			if in && (described || !named) {
				break
			}
			in = in || named
		} else if strings.HasPrefix(line, "      ") {
			described = in
		}
		if in {
			entry = append(entry, line)
		}
	}
	return strings.Join(strings.Fields(strings.Join(entry, " ")), " ")
}
