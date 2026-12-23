package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestUnknownCommandIsShort(t *testing.T) {
	code, out, errb := hyp("nosuch", "--flag")
	if code != 2 || out != "" || len(errb) >= 2048 {
		t.Fatalf("code %d, stdout %q, %d bytes on stderr", code, out, len(errb))
	}
	for _, want := range []string{`unknown command "nosuch"`, "hyp --help"} {
		if !strings.Contains(errb, want) {
			t.Errorf("stderr lacks %q: %s", want, errb)
		}
	}
	for _, c := range commands {
		if !strings.Contains(errb, c.name) {
			t.Errorf("stderr does not list %q", c.name)
		}
	}
}

func TestUnknownSubcommandIsShort(t *testing.T) {
	for _, c := range commands {
		if c.subs == nil {
			continue
		}
		code, out, errb := hyp(c.name, "nosuch", "5")
		if code != 2 || out != "" || len(errb) >= 2048 {
			t.Errorf("%s: code %d, stdout %q, %d bytes on stderr", c.name, code, out, len(errb))
		}
		for _, want := range append([]string{`unknown ` + c.name + ` subcommand "nosuch"`, "hyp --help"}, c.subs...) {
			if !strings.Contains(errb, want) {
				t.Errorf("%s: stderr lacks %q: %s", c.name, want, errb)
			}
		}
	}
}

func TestUnknownNameIsCut(t *testing.T) {
	long := strings.Repeat("x", 100_000)
	for _, args := range [][]string{{long}, {"board", long}} {
		if code, _, errb := hyp(args...); code != 2 || len(errb) >= 2048 {
			t.Errorf("code %d, %d bytes on stderr", code, len(errb))
		}
	}
}

func TestHelpStillPrintsAllOfTheUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"--help"}, {"-h"}, {"help"}, {"commits", "--help"}} {
		if code, _, errb := hyp(args...); code != 2 || errb != usage+"\n" {
			t.Errorf("%q: code %d, %d bytes on stderr", args, code, len(errb))
		}
	}
}

// A command added to the usage text must be added to the list too, or it is answered
// as unknown.
func TestCommandListCoversTheUsage(t *testing.T) {
	found := regexp.MustCompile(`(?m)^  gh-hyperion ([a-z][a-z-]*)(?: ([a-z][a-z-]*))?`).FindAllStringSubmatch(usage, -1)
	if len(found) == 0 {
		t.Fatal("no command found in the usage text")
	}
	for _, m := range found {
		i := slices.IndexFunc(commands, func(c command) bool { return c.name == m[1] })
		if i < 0 {
			t.Errorf("command %q is not listed", m[1])
			continue
		}
		// pace takes a pool name where other commands take a subcommand.
		if subs := commands[i].subs; subs != nil && m[2] != "" && !slices.Contains(subs, m[2]) {
			t.Errorf("subcommand %q of %q is not listed", m[2], m[1])
		}
	}
}
