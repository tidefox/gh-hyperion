package opbrief

import (
	"reflect"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func TestParseFollowUps(t *testing.T) {
	for _, c := range []struct {
		name, in string
		want     []string
	}{
		{"entries of the section only", "## Checked\n- tests\n\n## Follow-ups\n\n- one\n* two\n1. three\n\n## Not checked\n- x", []string{"one", "two", "three"}},
		{"an entry over several lines", "## Follow ups\n- one goes\n  on here\n- two\n\nand prose", []string{"one goes on here", "two"}},
		{"nothing to say", "## Follow-ups\n- None.\n- n/a\n", nil},
		{"a real entry that starts with none", "### Followups:\n- None of the docs name the flag", []string{"None of the docs name the flag"}},
		{"no section", "- one", nil},
	} {
		if got := parseFollowUps(c.in); len(got) != len(c.want) || len(got) > 0 && !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestFollowUpsWaitForTheLaneToCloseAndForAnAnswer(t *testing.T) {
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	jr := &journal.Journal{Root: t.TempDir(), Now: func() time.Time { at = at.Add(time.Minute); return at }}
	add := func(item, kind string, fields map[string]any) {
		t.Helper()
		if _, err := jr.Append("acme-widgets", item, kind, fields); err != nil {
			t.Fatal(err)
		}
	}
	texts := func() (out []string) {
		t.Helper()
		fs, err := FollowUps(jr, "acme-widgets")
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range fs {
			out = append(out, f.Text)
		}
		return out
	}
	push := func(item, list string) {
		add(item, lanerec.KindPush, map[string]any{"pr": 7, "url": "https://example.com/7", "summary": "## Follow-ups\n" + list})
	}

	add("PVTI_a", lanerec.KindClaim, nil)
	push("PVTI_a", "- early thought\n")
	push("PVTI_a", "- first\n- second\n- first\n")
	add("PVTI_a", lanerec.KindPush, map[string]any{"pr": 7}) // a push with no summary changes nothing
	if got := texts(); got != nil {
		t.Fatalf("a running lane suggests %q", got)
	}
	add("PVTI_a", lanerec.KindClose, nil)
	add("PVTI_b", lanerec.KindClaim, nil)
	push("PVTI_b", "- newer\n")
	add("PVTI_b", lanerec.KindClose, nil)
	if got := texts(); !reflect.DeepEqual(got, []string{"newer", "first", "second"}) {
		t.Fatalf("got %q", got)
	}

	fs, _ := FollowUps(jr, "acme-widgets")
	if f := fs[1]; f.PR != 7 || f.Item != "PVTI_a" || len(f.ID) != 8 {
		t.Errorf("follow-up %+v", f)
	}
	add("PVTI_a", lanerec.KindFollowUp, map[string]any{"id": fs[1].ID, "act": "dropped"})
	if got := texts(); !reflect.DeepEqual(got, []string{"newer", "second"}) {
		t.Fatalf("after an answer: %q", got)
	}
}
