package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/lane"
)

// sayJournal counts the say and say_shown entries of the claimed item.
func sayJournal(t *testing.T, e *claimEnv) (says, shown int) {
	t.Helper()
	es, err := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range es {
		switch en.Kind {
		case lane.KindSay:
			says++
		case lane.KindSayShown:
			shown++
		}
	}
	return
}

func briefFile(t *testing.T, info lane.Info) string {
	t.Helper()
	b, err := os.ReadFile(info.Brief)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLaneSayShowsOnceInTheNextBrief(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	info := claimed(t, e)

	code, out, errb := hyp("lane", "say", "-C", e.root, "PVTI_claim0102", "start with the\nCSV writer")
	if code != 0 {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
	}
	if says, _ := sayJournal(t, e); says != 1 {
		t.Fatalf("say entries = %d, want 1", says)
	}
	// A reader that prints the brief instead of writing it does not use the note up.
	if code, out, _ = hyp("brief", "--stdout", "-C", e.root, "PVTI_claim0102"); code != 0 || !strings.Contains(out, "## Operator note\n\nThe operator wrote this for this step:\n\nstart with the CSV writer\n") {
		t.Fatalf("stdout brief: code %d\n%s", code, out)
	}
	if _, shown := sayJournal(t, e); shown != 0 {
		t.Fatalf("--stdout journaled say_shown")
	}
	if strings.Contains(briefFile(t, info), "Operator note") {
		t.Fatalf("the brief file held the note before hyp brief wrote it")
	}

	if code, _, errb = hyp("brief", "-C", e.root, "PVTI_claim0102"); code != 0 {
		t.Fatalf("brief: code %d, stderr %q", code, errb)
	}
	if b := briefFile(t, info); !strings.Contains(b, "## Operator note") || !strings.Contains(b, "start with the CSV writer") {
		t.Fatalf("the brief lacks the note:\n%s", b)
	}
	if _, shown := sayJournal(t, e); shown != 1 {
		t.Fatalf("say_shown entries = %d, want 1", shown)
	}

	// The next brief leaves it out; the journal keeps it.
	if code, _, errb = hyp("brief", "-C", e.root, "PVTI_claim0102"); code != 0 {
		t.Fatalf("brief again: code %d, stderr %q", code, errb)
	}
	if b := briefFile(t, info); strings.Contains(b, "Operator note") || strings.Contains(b, "CSV writer") {
		t.Fatalf("the second brief still carries the note:\n%s", b)
	}
	if says, shown := sayJournal(t, e); says != 1 || shown != 1 {
		t.Fatalf("journal after the second brief: %d say, %d say_shown", says, shown)
	}

	// A later note shows alone.
	if code, _, errb = hyp("lane", "say", "-C", e.root, "PVTI_claim0102", "docs can wait"); code != 0 {
		t.Fatalf("second say: code %d, stderr %q", code, errb)
	}
	hyp("brief", "-C", e.root, "PVTI_claim0102")
	b := briefFile(t, info)
	i := strings.Index(b, "## Operator note")
	if i < 0 || !strings.Contains(b[i:], "docs can wait") {
		t.Fatalf("the second note is missing:\n%s", b)
	}
	if strings.Contains(b[i:strings.Index(b[i:], "## Rules")+i], "CSV writer") {
		t.Errorf("the first note came back in the Operator note section:\n%s", b)
	}
}

func TestLaneSayJSON(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	claimed(t, e)
	code, out, errb := hyp("lane", "say", "-C", e.root, "--json", "PVTI_claim0102", "mind the cache")
	var res struct {
		Item, Message string
		Pending       int
	}
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil || res.Item != "PVTI_claim0102" || res.Message != "mind the cache" || res.Pending != 1 {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
	}
}

func TestLaneSayRefuses(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	info := claimed(t, e)
	cases := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"an item with no running lane", []string{"PVTI_claim0103", "hello"}, 1, "no running lane"},
		{"an unknown item", []string{"PVTI_nope", "hello"}, 1, "PVTI_nope"},
		{"a note over the cap", []string{"PVTI_claim0102", strings.Repeat("x", sayMax+1)}, 1, "the most is 500"},
		{"an empty note", []string{"PVTI_claim0102", " \n "}, 1, "empty"},
		{"no note", []string{"PVTI_claim0102"}, 2, "usage"},
		{"a third argument", []string{"PVTI_claim0102", "a", "b"}, 2, "usage"},
	}
	for _, c := range cases {
		code, out, errb := hyp(append([]string{"lane", "say", "-C", e.root}, c.args...)...)
		if code != c.code || !strings.Contains(errb, c.want) || out != "" {
			t.Errorf("%s: code %d, out %q, stderr %q", c.name, code, out, errb)
		}
	}
	// A lane does not steer itself or another lane.
	code, _, errb := hyp("lane", "say", "-C", info.Worktree, "PVTI_claim0102", "hello")
	if code != 1 || !strings.Contains(errb, "a lane does not steer") {
		t.Errorf("from the worktree: code %d, stderr %q", code, errb)
	}
	if says, _ := sayJournal(t, e); says != 0 {
		t.Errorf("a refused say journaled %d entries", says)
	}
}

func TestLaneSayAtTheCapIsKept(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	claimed(t, e)
	note := strings.Repeat("y", sayMax)
	if code, _, errb := hyp("lane", "say", "-C", e.root, "PVTI_claim0102", note); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if last := es[len(es)-1]; last.Kind != lane.KindSay || last.Fields["msg"] != note {
		t.Errorf("last entry %+v", last)
	}
}

func TestLaneSayIsScanned(t *testing.T) {
	adapterText := strings.Replace(claimAdapter, `verify = "make verify"`, "verify = \"make verify\"\nscan = \"! grep -q SECRET\"", 1)
	e := newClaimEnv(t, adapterText, "claim-items.json", writeOps)
	claimed(t, e)
	code, _, errb := hyp("lane", "say", "-C", e.root, "PVTI_claim0102", "use the SECRET key")
	if code != 1 || !strings.Contains(errb, "commands.scan stopped") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if says, _ := sayJournal(t, e); says != 0 {
		t.Errorf("a scanned-out note was journaled")
	}
	if code, _, errb = hyp("lane", "say", "-C", e.root, "PVTI_claim0102", "use the key"); code != 0 {
		t.Fatalf("a clean note: code %d, stderr %q", code, errb)
	}
}
