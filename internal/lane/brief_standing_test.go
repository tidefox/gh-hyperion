package lane

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

func TestBriefSaysTheContractOnce(t *testing.T) {
	in := layoutInput(false)
	in.Item.Body = "Export CSV.\n\n```hyperion\ngoal = \"Export widgets as CSV\"\npaths = [\"internal/export\"]\n```\n"
	got := Brief(in)
	for _, s := range []string{"Export widgets as CSV", "internal/export"} {
		if n := strings.Count(got, s); n != 1 {
			t.Errorf("%q is said %d times:\n%s", s, n, got)
		}
	}
	if strings.Index(got, "\n## Goal\n") > strings.Index(got, "\n## The task\n") {
		t.Errorf("the goal comes after the issue's text:\n%s", got)
	}

	// A body that is only the block leaves nothing to quote; a block that cannot be read stays.
	in.Item.Body = "```hyperion\npaths = [\"x\"]\n```\n"
	if got := Brief(in); strings.Contains(got, "## The task") {
		t.Errorf("an empty task is quoted:\n%s", got)
	}
	in.Item.Body = "```hyperion\nnot toml\n```\n"
	if got := Brief(in); !strings.Contains(got, "not toml") {
		t.Errorf("an unreadable block was dropped:\n%s", got)
	}
}

func TestBriefTellsAWokenLaneWhereItStands(t *testing.T) {
	claim := entry(KindClaim, 0, map[string]any{"lane": "1"})
	push := entry(KindPush, 1, map[string]any{"pr": float64(12)})
	failure := entry(KindFailure, 2, map[string]any{"reason": "verify failed"})
	for _, c := range []struct {
		name    string
		journal []journal.Entry
		want    []string
		not     []string
	}{
		{"a first turn", []journal.Entry{claim}, nil, []string{"Where this stands"}},
		{"after a push", []journal.Entry{claim, push}, []string{"#12", "git log origin/main..HEAD", "pr-summary.md`, if it is there"}, []string{"Start with"}},
		{"after a failure", []journal.Entry{claim, push, failure}, []string{"#12", "Start with what is under Last failure below"}, nil},
		{"no pull request yet", []journal.Entry{claim, failure}, []string{"Where this stands"}, []string{"Its pull request is"}},
		{"an earlier claim is not this one", []journal.Entry{claim, push, claim}, nil, []string{"Where this stands", "#12"}},
	} {
		in := layoutInput(false)
		in.Journal = c.journal
		got := Brief(in)
		if i := strings.Index(got, "\n## History\n"); i > 0 {
			got = got[:i]
		}
		wantAll(t, c.name, got, c.want...)
		for _, not := range c.not {
			if strings.Contains(got, not) {
				t.Errorf("%s: the brief has %q:\n%s", c.name, not, got)
			}
		}
	}
}
