package changes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// fake is a board in memory.
type fake struct {
	items  []board.Item
	n      int
	failOn string // an op ("body", "move"...) that fails
	writes []string
}

func (f *fake) find(id string) *board.Item {
	for i := range f.items {
		if f.items[i].ID == id {
			return &f.items[i]
		}
	}
	panic("no item " + id)
}

func (f *fake) rec(op, id string) error {
	f.writes = append(f.writes, op+" "+id)
	if f.failOn == op {
		return errors.New(op + " refused")
	}
	return nil
}

func (f *fake) Add(_ context.Context, title, body string) (board.Item, error) {
	f.n++
	it := board.Item{ID: fmt.Sprintf("PVTI_new%04d", f.n), Kind: board.KindDraft, Title: title, Body: body, Status: board.Inbox}
	if err := f.rec("add", it.ID); err != nil {
		return board.Item{}, err
	}
	f.items = append(f.items, it)
	return it, nil
}
func (f *fake) Move(_ context.Context, id, st string) (board.Item, error) {
	if err := f.rec("move", id); err != nil {
		return board.Item{}, err
	}
	f.find(id).Status = st
	return *f.find(id), nil
}
func (f *fake) SetTitle(_ context.Context, id, v string) (board.Item, error) {
	if err := f.rec("title", id); err != nil {
		return board.Item{}, err
	}
	f.find(id).Title = v
	return *f.find(id), nil
}
func (f *fake) SetBody(_ context.Context, id, v string) (board.Item, error) {
	if err := f.rec("body", id); err != nil {
		return board.Item{}, err
	}
	f.find(id).Body = v
	return *f.find(id), nil
}
func (f *fake) SetPriority(_ context.Context, id, v string) (board.Item, error) {
	if err := f.rec("priority", id); err != nil {
		return board.Item{}, err
	}
	f.find(id).Priority = v
	return *f.find(id), nil
}
func (f *fake) SetSize(_ context.Context, id, v string) (board.Item, error) {
	if err := f.rec("size", id); err != nil {
		return board.Item{}, err
	}
	f.find(id).Size = v
	return *f.find(id), nil
}

func start() *fake {
	return &fake{items: []board.Item{
		{ID: "PVTI_exportXX", Kind: board.KindDraft, Title: "Add widget export", Body: "Export widgets as CSV.", Status: board.Inbox, Priority: "P1", Size: "M"},
		{ID: "PVTI_cacheYYY", Kind: board.KindDraft, Title: "Fix the stale widget cache", Status: board.Inbox, Priority: "P2"},
		{ID: "PVTI_doneDDDD", Kind: board.KindIssue, Repo: "acme/widgets", Number: 7, Title: "Ship the widget list", Status: board.Done},
		{ID: "PVTI_gatedGGG", Kind: board.KindIssue, Repo: "acme/widgets", Number: 8, Title: "Rotate the signing keys", Status: board.Inbox, Labels: []string{"needs-owner"}},
		{ID: "PVTI_runningR", Kind: board.KindIssue, Repo: "acme/widgets", Number: 9, Title: "Paginate the widget list", Status: board.InProgress, Lane: "1"},
		{ID: "PVTI_readyRRR", Kind: board.KindDraft, Title: "Document the config file", Status: board.Ready},
	}}
}

func (f *fake) env() Env {
	return Env{Items: append([]board.Item(nil), f.items...), Gates: []string{"needs-owner"}, HasPriority: true,
		Priorities: []string{"P0", "P1", "P2", "P3"}, Sizes: []string{"XS", "S", "M", "L", "XL"}}
}

func decode(t *testing.T, s string) Set {
	t.Helper()
	set, err := Decode([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func build(t *testing.T, f *fake, s string) (*Plan, error) {
	t.Helper()
	return Build(f.env(), decode(t, s))
}

func refused(t *testing.T, f *fake, s, want string) {
	t.Helper()
	p, err := build(t, f, s)
	if err == nil {
		t.Fatalf("a set that should be refused for %q was accepted:\n%s", want, strings.Join(p.Diff(), "\n"))
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error = %v\nwant it to say %q", err, want)
	}
}

func spec(t *testing.T, it board.Item) lane.Spec {
	t.Helper()
	s, _, err := lane.ParseSpec(it.Body)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func byTitle(f *fake, title string) board.Item {
	for _, it := range f.items {
		if it.Title == title {
			return it
		}
	}
	panic("no item titled " + title)
}

// The done-when of the item: one session, one confirmation, and the board ends in that state.
func TestConversationEndsInTheAskedState(t *testing.T) {
	f := start()
	p, err := build(t, f, `{"changes": [
	  {"op": "split", "item": "PVTI_exportXX", "parts": [
	     {"key": "csv", "title": "Write widgets as CSV"}, {"key": "cli", "title": "Add the export command", "priority": "p0"}]},
	  {"op": "edit", "item": "PVTI_cacheYYY", "priority": "p0"},
	  {"op": "add", "key": "z", "title": "Warm the cache on start", "priority": "P1", "size": "s"},
	  {"op": "block", "item": "z", "by": "PVTI_cacheYYY"}
	]}`)
	if err != nil {
		t.Fatal(err)
	}
	dry := p.Apply(context.Background(), f, true)
	if len(f.writes) != 0 || len(dry) == 0 {
		t.Fatalf("a dry run wrote %v, and listed %d acts", f.writes, len(dry))
	}
	for _, a := range p.Apply(context.Background(), f, false) {
		if !a.Done || a.Error != "" {
			t.Fatalf("act %+v", a)
		}
	}
	y := byTitle(f, "Fix the stale widget cache")
	z := byTitle(f, "Warm the cache on start")
	csv, cli := byTitle(f, "Write widgets as CSV"), byTitle(f, "Add the export command")
	x := byTitle(f, "Add widget export")
	if y.Priority != "P0" {
		t.Errorf("Y priority = %q", y.Priority)
	}
	if z.Priority != "P1" || z.Size != "S" || z.Status != board.Inbox || strings.Join(spec(t, z).DependsOn, ",") != y.ID {
		t.Errorf("Z = %+v", z)
	}
	if cli.Priority != "P0" || csv.Priority != "P1" {
		t.Errorf("parts' priorities: csv %q (the parent's), cli %q", csv.Priority, cli.Priority)
	}
	// Links both ways: the parent waits for its parts and names them; each part names the parent.
	if got := spec(t, x).DependsOn; len(got) != 2 || got[0] != csv.ID || got[1] != cli.ID {
		t.Errorf("parent waits on %v", got)
	}
	if !strings.Contains(x.Body, "Split into: "+csv.ID) || !strings.Contains(csv.Body, "Split from: PVTI_exportXX (Add widget export)") {
		t.Errorf("links: parent %q, part %q", x.Body, csv.Body)
	}
	if x.Status != board.Inbox || !strings.HasPrefix(x.Body, "Export widgets as CSV.") {
		t.Errorf("the parent = %q in %s", x.Body, x.Status)
	}
}

func TestSplitCloseMovesTheParentToDone(t *testing.T) {
	f := start()
	p, err := build(t, f, `{"changes": [{"op": "split", "close": true, "item": "PVTI_exportXX", "parts": [{"title": "Write widgets as CSV"}, {"title": "Add the export command"}]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	p.Apply(context.Background(), f, false)
	x := byTitle(f, "Add widget export")
	if x.Status != board.Done || len(spec(t, x).DependsOn) != 0 || !strings.Contains(x.Body, "Split into: PVTI_new0001 (Write widgets as CSV), PVTI_new0002") {
		t.Errorf("parent = %s %q", x.Status, x.Body)
	}
}

func TestBlockAndUnblockEditTheBlockAndKeepTheText(t *testing.T) {
	f := start()
	p, err := build(t, f, `{"changes": [{"op": "block", "item": "PVTI_exportXX", "by": "PVTI_cacheYYY"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	p.Apply(context.Background(), f, false)
	x := f.items[0]
	if !strings.HasPrefix(x.Body, "Export widgets as CSV.") || strings.Join(spec(t, x).DependsOn, ",") != "PVTI_cacheYYY" {
		t.Fatalf("body = %q", x.Body)
	}
	if _, err := build(t, f, `{"changes": [{"op": "block", "item": "PVTI_exportXX", "by": "PVTI_cacheYYY"}]}`); err == nil || !strings.Contains(err.Error(), "already waits") {
		t.Errorf("a second block: %v", err)
	}
	p, err = build(t, f, `{"changes": [{"op": "unblock", "item": "PVTI_exportXX", "by": "PVTI_cacheYYY"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	p.Apply(context.Background(), f, false)
	if got := spec(t, f.items[0]).DependsOn; len(got) != 0 {
		t.Errorf("still waits on %v", got)
	}
	refused(t, f, `{"changes": [{"op": "unblock", "item": "PVTI_exportXX", "by": "PVTI_cacheYYY"}]}`, "does not wait on")
}

func TestRefusals(t *testing.T) {
	f := start()
	for name, tc := range map[string]struct{ set, want string }{
		"blocker is Done":    {`{"op": "block", "item": "PVTI_exportXX", "by": "#7"}`, "already Done"},
		"blocker is missing": {`{"op": "block", "item": "PVTI_exportXX", "by": "PVTI_nothing000"}`, "no item"},
		"unknown key":        {`{"op": "block", "item": "PVTI_exportXX", "by": "nope"}`, `"nope" is not the key`},
		"itself":             {`{"op": "block", "item": "PVTI_exportXX", "by": "PVTI_exportXX"}`, "cannot wait on itself"},
		"running item":       {`{"op": "edit", "item": "#9", "priority": "P0"}`, "in lane 1"},
		"done item":          {`{"op": "edit", "item": "#7", "title": "Renamed"}`, "only an Inbox or Ready item"},
		"bad priority":       {`{"op": "edit", "item": "PVTI_exportXX", "priority": "P9"}`, "not one of P0, P1, P2, P3"},
		"bad size":           {`{"op": "add", "title": "T", "size": "huge"}`, "not one of XS"},
		"empty edit":         {`{"op": "edit", "item": "PVTI_exportXX"}`, "at least one of"},
		"newline title":      {`{"op": "add", "title": "a\nb"}`, "one line"},
		"one part":           {`{"op": "split", "item": "PVTI_exportXX", "parts": [{"title": "only"}]}`, "2 to 8 parts"},
		"duplicate key":      {`{"op": "add", "key": "a", "title": "One"}, {"op": "add", "key": "a", "title": "Two"}`, `key "a" is used twice`},
		"bad key":            {`{"op": "add", "key": "PVTI_x", "title": "One"}`, "must be lowercase"},
		"nothing changes":    {`{"op": "edit", "item": "PVTI_exportXX", "priority": "P1"}`, "changes nothing"},
		"bad block":          {`{"op": "edit", "item": "PVTI_exportXX", "body": "x\n` + "```hyperion\\nbogus = 1\\n```" + `"}`, "unknown key"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, f, `{"changes": [`+tc.set+`]}`, tc.want) })
	}
}

func TestCycleIsRefused(t *testing.T) {
	f := start()
	refused(t, f, `{"changes": [
	  {"op": "block", "item": "PVTI_exportXX", "by": "PVTI_cacheYYY"},
	  {"op": "block", "item": "PVTI_cacheYYY", "by": "PVTI_exportXX"}]}`, "the blocks form a cycle: PVTI_")
	// A cycle through an item the set adds.
	refused(t, f, `{"changes": [
	  {"op": "add", "key": "a", "title": "Alpha thing"}, {"op": "add", "key": "b", "title": "Beta thing"},
	  {"op": "block", "item": "a", "by": "b"}, {"op": "block", "item": "b", "by": "a"}]}`, "the blocks form a cycle: a")
	// A cycle through a block the board already holds.
	f.items[0].Body = "x\n\n```hyperion\ndepends_on = [\"PVTI_cacheYYY\"]\n```\n"
	refused(t, f, `{"changes": [{"op": "block", "item": "PVTI_cacheYYY", "by": "PVTI_exportXX"}]}`, "the blocks form a cycle")
	// A parent whose part waits on the parent.
	refused(t, f, `{"changes": [{"op": "split", "item": "PVTI_cacheYYY", "parts": [{"key": "p", "title": "Part one"}, {"title": "Part two"}]},
	  {"op": "block", "item": "PVTI_cacheYYY", "by": "PVTI_cacheYYY"}]}`, "cannot wait on itself")
}

func TestBodyBlockMayNotNameADoneBlocker(t *testing.T) {
	f := start()
	refused(t, f, `{"changes": [{"op": "add", "title": "New thing", "body": "x\n`+"```hyperion\\ndepends_on = [\\\"PVTI_doneDDDD\\\"]\\n```"+`"}]}`, "already Done")
}

func TestPromotionNeedsTheOperatorsWordAndNoGate(t *testing.T) {
	f := start()
	refused(t, f, `{"changes": [{"op": "promote", "item": "PVTI_exportXX", "said": "  "}]}`, "needs `said`")
	refused(t, f, `{"changes": [{"op": "promote", "item": "#8", "said": "ship it"}]}`, `human gate "needs-owner"`)
	refused(t, f, `{"changes": [{"op": "promote", "item": "PVTI_readyRRR", "said": "ship it"}]}`, "only an Inbox item is promoted")
	// A new item whose block carries a gate label is as gated as one on the board.
	refused(t, f, `{"changes": [{"op": "add", "key": "g", "title": "Gated thing", "body": "x\n`+"```hyperion\\nlabels = [\\\"needs-owner\\\"]\\n```"+`"},
	  {"op": "promote", "item": "g", "said": "yes"}]}`, "human gate")
	f.items[0].Body = "Export widgets as CSV.\n\n```hyperion\nclass = \"routine\"\nacceptance = [\"export writes one row per widget\"]\npaths = [\"internal/export\"]\ndone_when = \"go test ./internal/export\"\n```\n"
	p, err := build(t, f, `{"changes": [{"op": "promote", "item": "PVTI_exportXX", "said": "make export ready"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if d := strings.Join(p.Diff(), "\n"); !strings.Contains(d, `status: Inbox -> Ready (the operator said: "make export ready")`) {
		t.Errorf("diff = %s", d)
	}
	p.Apply(context.Background(), f, false)
	if f.items[0].Status != board.Ready {
		t.Errorf("status = %s", f.items[0].Status)
	}
}

// A body is a channel for labels, and a label is a human gate: no act may open or close one.
func TestAnEditCannotTakeAnItemOutFromUnderAHumanGate(t *testing.T) {
	f := start()
	gated := "Rotate them.\n\n```hyperion\nlabels = [\"needs-owner\"]\n```\n"
	f.items[0].Body = gated
	for name, set := range map[string]string{
		"edit then promote":  `{"op": "edit", "item": "PVTI_exportXX", "body": "Rotate them soon."}, {"op": "promote", "item": "PVTI_exportXX", "said": "go"}`,
		"promote then edit":  `{"op": "promote", "item": "PVTI_exportXX", "said": "go"}, {"op": "edit", "item": "PVTI_exportXX", "body": "Rotate them soon."}`,
		"an empty block":     `{"op": "edit", "item": "PVTI_exportXX", "body": "Rotate them.\n\n` + "```hyperion\\n```" + `"}`,
		"a block of its own": `{"op": "edit", "item": "PVTI_exportXX", "body": "x\n\n` + "```hyperion\\ntype = \\\"fix\\\"\\n```" + `"}`,
	} {
		t.Run(name, func(t *testing.T) { refused(t, f, `{"changes": [`+set+`]}`, "human gate") })
	}
	// And the other way: a body that adds a gate to an item that had none.
	refused(t, start(), `{"changes": [{"op": "edit", "item": "PVTI_exportXX", "body": "x\n\n`+"```hyperion\\nlabels = [\\\"needs-owner\\\"]\\n```"+`"}]}`, "human gate")
	// An edit that keeps the gate is fine, and so is one that leaves the block as it is.
	if _, err := build(t, f, `{"changes": [{"op": "edit", "item": "PVTI_exportXX", "priority": "P0"}]}`); err != nil {
		t.Errorf("a priority edit of a gated item: %v", err)
	}
	if _, err := build(t, f, `{"changes": [{"op": "edit", "item": "PVTI_exportXX", "body": "Rotate them soon.\n\n`+"```hyperion\\nlabels = [\\\"needs-owner\\\"]\\n```"+`"}]}`); err != nil {
		t.Errorf("an edit that keeps the gate: %v", err)
	}
	// A gate on the issue itself, not in a block, is held by the labels the board reports.
	g := start()
	g.items[0].Labels = []string{"needs-owner"}
	refused(t, g, `{"changes": [{"op": "promote", "item": "PVTI_exportXX", "said": "go"}]}`, "human gate")
}

func TestNothingMovesWithoutAPromotion(t *testing.T) {
	f := start()
	p, err := build(t, f, `{"changes": [{"op": "edit", "item": "PVTI_exportXX", "title": "Export widgets as CSV"}, {"op": "add", "title": "Brand new"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	p.Apply(context.Background(), f, false)
	for _, w := range f.writes {
		if strings.HasPrefix(w, "move") {
			t.Errorf("wrote %q", w)
		}
	}
}

func TestDuplicateTitleIsFlagged(t *testing.T) {
	f := start()
	p, err := build(t, f, `{"changes": [{"op": "add", "title": "feat(widgets): add the widget export"},
	  {"op": "edit", "item": "PVTI_cacheYYY", "title": "Fix stale widget cache"}, {"op": "add", "title": "Rotate keys on a schedule"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(p.Warnings, "\n")
	if !strings.Contains(got, `"feat(widgets): add the widget export" looks like "Add widget export"`) {
		t.Errorf("no warning for the added title: %q", got)
	}
	if strings.Contains(got, "Rotate keys") || strings.Contains(got, "Fix stale widget cache") {
		t.Errorf("a title that is not a duplicate was flagged (or the item against itself): %q", got)
	}
	// Two new titles of the set that match each other are flagged once.
	p, err = build(t, f, `{"changes": [{"op": "add", "title": "Print widgets as a table"}, {"op": "add", "title": "Print the widgets as table"}]}`)
	if err != nil || len(p.Warnings) != 1 {
		t.Errorf("warnings = %v, %v", p.Warnings, err)
	}
	// A warning does not stop the set: it is the diff's last lines.
	if d := p.Diff(); !strings.HasPrefix(d[len(d)-1], "! possible duplicate") {
		t.Errorf("diff = %v", d)
	}
}

func TestApplyStopsAtTheFirstFailedWrite(t *testing.T) {
	f := start()
	f.failOn = "priority"
	p, err := build(t, f, `{"changes": [{"op": "edit", "item": "PVTI_exportXX", "priority": "P0", "title": "Export as CSV"}, {"op": "edit", "item": "PVTI_cacheYYY", "priority": "P0"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	acts := p.Apply(context.Background(), f, false)
	last := acts[len(acts)-1]
	if last.Error != "priority refused" || last.Done {
		t.Errorf("last act = %+v", last)
	}
	if strings.Join(f.writes, ";") != "title PVTI_exportXX;priority PVTI_exportXX" {
		t.Errorf("writes = %v", f.writes)
	}
}

func TestTextsAreWhatWillBeWritten(t *testing.T) {
	f := start()
	p, err := build(t, f, `{"changes": [{"op": "add", "key": "z", "title": "Warm cache", "body": "Warm it."},
	  {"op": "block", "item": "z", "by": "PVTI_cacheYYY"}, {"op": "edit", "item": "PVTI_exportXX", "priority": "P0"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	titles, bodies := p.Texts()
	if len(titles) != 1 || titles[0] != "Warm cache" || len(bodies) != 1 || !strings.Contains(bodies[0], `depends_on = ["PVTI_cacheYYY"]`) {
		t.Errorf("titles %q, bodies %q", titles, bodies)
	}
}

func TestDecodeIsStrict(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"unknown field":   {`{"changes": [{"op": "add", "title": "t", "labels": ["x"]}]}`, "unknown field"},
		"status":          {`{"changes": [{"op": "edit", "item": "#1", "status": "Done"}]}`, "unknown field"},
		"top-level extra": {`{"changes": [{"op": "add", "title": "t"}], "note": "x"}`, "unknown field"},
		"not this act's":  {`{"changes": [{"op": "block", "item": "a", "by": "b", "said": "x"}]}`, `block takes no "said"`},
		"unknown op":      {`{"changes": [{"op": "delete", "item": "a"}]}`, `unknown op "delete"`},
		"empty":           {`{"changes": []}`, "1 to 50 changes"},
		"trailing text":   {`{"changes": [{"op": "add", "title": "t"}]} x`, "text after"},
		"not json":        {`add`, "not valid"},
		"too many":        {`{"changes": [` + strings.Repeat(`{"op": "add", "title": "t"},`, 50) + `{"op": "add", "title": "t"}]}`, "1 to 50 changes"},
	} {
		if _, err := Decode([]byte(tc.in)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", name, err, tc.want)
		}
	}
}

func TestSchemaCopyMatches(t *testing.T) {
	b, err := os.ReadFile("../../schema/board-changes.json")
	if err != nil || !bytes.Equal(b, Schema) {
		t.Errorf("schema/board-changes.json differs from internal/changes/schema.json (%v)", err)
	}
}

func TestSimilar(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"Add widget export", "feat(widgets): add the widget export", true}, // the scope is an extra word, 3 of 4 shared
		{"Add widget export", "feat: Add the Widget export!", true},
		{"shape the board from a planner conversation", "Shape the board from a conversation", true},
		{"Fix the stale widget cache", "Fix the widget cache", true},
		{"Fix the widget cache", "Fix the widget list", false},
		{"", "x", false},
	} {
		if got := similar(tc.a, tc.b); got != tc.want {
			t.Errorf("similar(%q, %q) = %v", tc.a, tc.b, got)
		}
	}
}
