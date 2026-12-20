package lane

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func ent(kind string, fields map[string]any) journal.Entry {
	return journal.Entry{Time: time.Unix(1_700_000_000, 0).UTC(), Kind: kind, Fields: fields}
}

func say(msg string) journal.Entry { return ent(KindSay, map[string]any{"msg": msg}) }

// A journal read back from disk holds numbers as float64.
func shownThrough(n int) journal.Entry { return ent(KindSayShown, map[string]any{"count": float64(n)}) }

func TestPendingSays(t *testing.T) {
	claim := ent(lanerec.KindClaim, nil)
	cases := []struct {
		name string
		in   []journal.Entry
		want []string
	}{
		{"none", []journal.Entry{claim}, nil},
		{"one", []journal.Entry{claim, say("a  b\nc")}, []string{"a b c"}},
		{"two, oldest first", []journal.Entry{claim, say("one"), say("two")}, []string{"one", "two"}},
		{"shown", []journal.Entry{claim, say("one"), shownThrough(1)}, nil},
		{"one after the shown ones", []journal.Entry{claim, say("one"), shownThrough(1), say("two")}, []string{"two"}},
		{"a note arriving while a brief was written waits", []journal.Entry{claim, say("one"), say("two"), shownThrough(1)}, []string{"two"}},
		{"a blank note is no note", []journal.Entry{claim, say("  ")}, nil},
		{"a note of an earlier run is not this run's", []journal.Entry{claim, say("old"), claim, say("new")}, []string{"new"}},
		{"a marker of an earlier run does not hide this run's", []journal.Entry{claim, say("old"), shownThrough(1), claim, say("new")}, []string{"new"}},
	}
	for _, c := range cases {
		if got := PendingSays(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: PendingSays = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestBriefCarriesPendingSaysWithTheOperatorNote(t *testing.T) {
	in := layoutInput(false)
	in.Journal = []journal.Entry{ent(lanerec.KindClaim, nil), say("start with the CSV writer"), say("leave docs for later")}
	got := Brief(in)
	note := section(t, got, "Operator note")
	if !strings.Contains(note, "start with the CSV writer\nleave docs for later") {
		t.Errorf("note section %q", note)
	}
	in.Journal = append(in.Journal, shownThrough(2))
	if got := Brief(in); strings.Contains(got, "## Operator note") {
		t.Errorf("a shown note is still in the brief:\n%s", got)
	}
	if got := Brief(in); strings.Contains(got, "CSV writer") {
		t.Errorf("a shown note is in the history:\n%s", got)
	}
	if n := SaysCount(in.Journal); n != 2 {
		t.Errorf("SaysCount = %d, want 2", n)
	}
}
