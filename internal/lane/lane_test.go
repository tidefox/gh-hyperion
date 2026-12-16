package lane

import (
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
)

func block(inner string) string { return "Do it.\n\n```hyperion\n" + inner + "\n```\n\nThanks." }

func TestParseSpec(t *testing.T) {
	for name, tc := range map[string]struct {
		body  string
		want  Spec
		found bool
		err   string
	}{
		"no block":   {body: "just words", found: false},
		"empty body": {body: "", found: false},
		"full": {
			body:  block("type = \"fix\"\npaths = [\"internal/export/\", \"./docs//adapter.md\", \".\"]\nlabels = [\"risk:high\"]\ndone_when = \"it works\""),
			want:  Spec{Type: "fix", Paths: []string{"internal/export", "docs/adapter.md", "."}, Labels: []string{"risk:high"}, DoneWhen: "it works"},
			found: true,
		},
		"empty block": {body: block(""), found: true},
		"tilde fence": {body: "~~~hyperion\npaths = [\"a\"]\n~~~", want: Spec{Paths: []string{"a"}}, found: true},
		"crlf":        {body: "```hyperion\r\npaths = [\"a\"]\r\n```\r\n", want: Spec{Paths: []string{"a"}}, found: true},
		"other fence containing the text is skipped": {
			body: "```toml\n```hyperion\npaths=[\"x\"]\n```\n",
		},
		"example in a longer fence is skipped": {
			body: "````md\n```hyperion\npaths=[\"x\"]\n```\n````\n\n" + block("paths = [\"y\"]"),
			want: Spec{Paths: []string{"y"}}, found: true,
		},
		"unknown key":      {body: block("paht = [\"a\"]"), found: true, err: "unknown key paht"},
		"bad toml":         {body: block("paths = ["), found: true, err: "hyperion block:"},
		"bad type":         {body: block("type = \"wip\""), found: true, err: `type "wip"`},
		"absolute path":    {body: block(`paths = ["/etc"]`), found: true, err: "paths[0]"},
		"parent path":      {body: block(`paths = ["a", "../b"]`), found: true, err: "paths[1]"},
		"glob path":        {body: block(`paths = ["a/*.go"]`), found: true, err: "no globs"},
		"empty path":       {body: block(`paths = [" "]`), found: true, err: "is empty"},
		"empty label":      {body: block(`labels = [""]`), found: true, err: "labels[0]"},
		"two blocks":       {body: block("") + "\n" + block(""), found: true, err: "2 hyperion blocks"},
		"unterminated":     {body: "```hyperion\npaths = [\"a\"]\n", err: "never closed"},
		"info is exact":    {body: "```hyperion-notes\npaths=[\"x\"]\n```\n"},
		"indented fence":   {body: "   ```hyperion\n   paths = [\"a\"]\n   ```", want: Spec{Paths: []string{"a"}}, found: true},
		"four-space block": {body: "    ```hyperion\n    paths = [\"a\"]\n    ```", found: false},
	} {
		got, found, err := ParseSpec(tc.body)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err = %v, want %q", name, err, tc.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if found != tc.found || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v found=%v, want %+v found=%v", name, got, found, tc.want, tc.found)
		}
	}
}

func TestOverlap(t *testing.T) {
	for name, tc := range map[string]struct {
		a, b []string
		want bool
	}{
		"same":                {[]string{"a/b"}, []string{"a/b"}, true},
		"dir contains file":   {[]string{"internal/x"}, []string{"internal/x/y.go"}, true},
		"file inside dir":     {[]string{"internal/x/y.go"}, []string{"internal/x"}, true},
		"sibling prefix":      {[]string{"internal/x"}, []string{"internal/xy"}, false},
		"disjoint":            {[]string{"a", "b"}, []string{"c", "d/e"}, false},
		"one of several":      {[]string{"a", "b/c"}, []string{"x", "b"}, true},
		"whole repo":          {[]string{"."}, []string{"z"}, true},
		"whole repo reversed": {[]string{"z"}, []string{"."}, true},
		"unknown left":        {nil, []string{"a"}, true},
		"unknown right":       {[]string{"a"}, nil, true},
		"both unknown":        {nil, nil, true},
	} {
		if got := Overlap(tc.a, tc.b); got != tc.want {
			t.Errorf("%s: Overlap(%v, %v) = %v", name, tc.a, tc.b, got)
		}
	}
}

func TestSlugAndType(t *testing.T) {
	for title, want := range map[string]string{
		"Add widget export":                 "add-widget-export",
		"fix(board): Handle 404s!":          "handle-404s",
		"  Weird   spacing -- and_symbols ": "weird-spacing-and-symbols",
		"":                                  "item",
		"!!!":                               "item",
		"feat: ":                            "item",
		"Ünïcode only":                      "n-code-only",
		strings.Repeat("a", 60):             strings.Repeat("a", MaxSlug),
		"one two three four five six seven eight nine ten": "one-two-three-four-five-six-seven-eight",
	} {
		if got := Slug(title); got != want {
			t.Errorf("Slug(%q) = %q, want %q", title, got, want)
		}
	}
	for _, tc := range []struct {
		title string
		spec  Spec
		want  string
	}{
		{"Add things", Spec{}, "feat"},
		{"fix(board): a", Spec{}, "fix"},
		{"FIX: a", Spec{}, "fix"},
		{"fix: a", Spec{Type: "docs"}, "docs"},
		{"wip: a", Spec{}, "feat"},
	} {
		if got := TypeOf(tc.title, tc.spec); got != tc.want {
			t.Errorf("TypeOf(%q, %+v) = %q, want %q", tc.title, tc.spec, got, tc.want)
		}
	}
	if got := WorktreePath("/src/acme-widgets", "../acme-widgets-{slug}", "feat", "x"); got != "/src/acme-widgets-x" {
		t.Errorf("worktree = %q", got)
	}
	if got := WorktreePath("/src/p", "/wt/{type}-{slug}", "fix", "x"); got != "/wt/fix-x" {
		t.Errorf("worktree = %q", got)
	}
	if got := Branch("fix", "x"); got != "fix/x" {
		t.Errorf("branch = %q", got)
	}
}

func TestPriorityRank(t *testing.T) {
	order := []string{"P0", "High", "Medium", "low", "P12", "whatever", ""}
	for i := 1; i < len(order); i++ {
		if PriorityRank(order[i-1]) >= PriorityRank(order[i]) {
			t.Errorf("%q should rank before %q (%d, %d)", order[i-1], order[i], PriorityRank(order[i-1]), PriorityRank(order[i]))
		}
	}
	if PriorityRank("P2") != 2 || PriorityRank("urgent") != 0 || PriorityRank("3") != 3 {
		t.Error("ranks of P2, urgent, 3")
	}
}

func ready(id, prio, created, body string, labels ...string) board.Item {
	return board.Item{ID: id, Kind: board.KindDraft, Title: "Item " + id, Body: body, Status: board.Ready, Priority: prio, Created: created, Labels: labels}
}

func running(id, lane, body string) board.Item {
	return board.Item{ID: id, Kind: board.KindIssue, Title: "Running " + id, Body: body, Status: board.InProgress, Lane: lane, Repo: "acme/widgets", Number: 7}
}

var paths = func(p ...string) string { return block(`paths = ["` + strings.Join(p, `", "`) + `"]`) }

func TestPickOrder(t *testing.T) {
	items := []board.Item{
		ready("c", "P1", "2026-01-03T00:00:00Z", ""),
		ready("b", "P1", "2026-01-02T00:00:00Z", ""),
		ready("a", "P0", "2026-01-09T00:00:00Z", ""),
		ready("z", "", "2026-01-01T00:00:00Z", ""),
		{ID: "inbox", Kind: board.KindDraft, Status: board.Inbox, Priority: "P0"},
	}
	p, err := Pick(PickInput{Items: items, MaxLanes: 1})
	if err != nil || p.Item.ID != "a" || p.Slot != "1" {
		t.Fatalf("pick = %+v, %v", p.Item, err)
	}
	// Same priority: the first on the board, whatever the age or the ID.
	p, _ = Pick(PickInput{Items: items[:2], MaxLanes: 1})
	if p.Item.ID != "c" {
		t.Errorf("board order first: %s", p.Item.ID)
	}
	tie := []board.Item{ready("y", "P1", "2026-01-01T00:00:00Z", ""), ready("x", "P1", "2026-01-01T00:00:00Z", "")}
	if p, _ = Pick(PickInput{Items: tie, MaxLanes: 1}); p.Item.ID != "y" {
		t.Errorf("tie: %s", p.Item.ID)
	}
}

func TestLessIsPriorityThenAgeThenID(t *testing.T) {
	items := []board.Item{
		ready("n", "P1", "", ""),
		ready("y", "P1", "2026-01-01T00:00:00Z", ""),
		ready("x", "P1", "2026-01-01T00:00:00Z", ""),
		ready("c", "P1", "2026-01-03T00:00:00Z", ""),
		ready("a", "P0", "2026-01-09T00:00:00Z", ""),
		ready("z", "", "2026-01-01T00:00:00Z", ""),
	}
	sort.SliceStable(items, func(i, j int) bool { return Less(items[i], items[j]) })
	var got []string
	for _, it := range items {
		got = append(got, it.ID)
	}
	if want := []string{"a", "x", "y", "c", "n", "z"}; !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestPickHonoursDependsOnAndConflictsWith(t *testing.T) {
	dep := board.Item{ID: "dep", Kind: board.KindIssue, Title: "Dep", Status: board.InReview, Repo: "acme/widgets", Number: 3}
	waits := ready("w", "P0", "2026-01-01T00:00:00Z", block(`depends_on = ["dep"]`))
	free := ready("f", "P2", "2026-01-02T00:00:00Z", block(`paths = ["a"]`))
	p, err := Pick(PickInput{Items: []board.Item{dep, waits, free}, MaxLanes: 1})
	if err != nil || p.Item.ID != "f" || len(p.Skipped) != 1 || !strings.Contains(p.Skipped[0].Reason, "depends on acme/widgets#3") {
		t.Fatalf("plan = %+v, %v", p, err)
	}
	// Done, or gone from the board, no longer holds it back.
	dep.Status = board.Done
	if p, _ = Pick(PickInput{Items: []board.Item{dep, waits, free}, MaxLanes: 1}); p.Item.ID != "w" {
		t.Errorf("a finished dependency still waits: %s", p.Item.ID)
	}
	if p, _ = Pick(PickInput{Items: []board.Item{waits, free}, MaxLanes: 1}); p.Item.ID != "w" {
		t.Errorf("a missing dependency waits: %s", p.Item.ID)
	}

	// A conflict holds from either side, whatever the paths say.
	run := running("r", "1", block(`paths = ["z"]`))
	for name, items := range map[string][]board.Item{
		"claimed names running": {ready("c1", "", "", block("paths = [\"a\"]\nconflicts_with = [\"r\"]")), run},
		"running names claimed": {ready("c2", "", "", block(`paths = ["a"]`)), running("r", "1", block("paths = [\"z\"]\nconflicts_with = [\"c2\"]"))},
	} {
		_, err := Pick(PickInput{Items: items, MaxLanes: 2})
		var none *NoneError
		if !errors.As(err, &none) || !strings.Contains(none.Skipped[0].Reason, "conflicts with lane 1") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := Pick(PickInput{Items: []board.Item{ready("c3", "", "", block(`paths = ["a"]`)), run}, MaxLanes: 2}); err != nil {
		t.Errorf("no conflict, disjoint paths: %v", err)
	}
}

func TestPickRefusals(t *testing.T) {
	gated := ready("g", "P0", "2026-01-01T00:00:00Z", "", "Risk:High")
	inBlock := ready("h", "P0", "2026-01-01T00:00:00Z", block(`labels = ["needs:human"]`))
	plain := ready("p", "P2", "2026-01-02T00:00:00Z", "")
	gates := []string{"needs:human", "risk:high"}

	// Gated items are passed over unless attended; the reasons are kept.
	p, err := Pick(PickInput{Items: []board.Item{gated, inBlock, plain}, MaxLanes: 1, Gates: gates})
	if err != nil || p.Item.ID != "p" || len(p.Skipped) != 2 || !strings.Contains(p.Skipped[0].Reason, `human-gated by "Risk:High"`) ||
		!strings.Contains(p.Skipped[1].Reason, "needs:human") {
		t.Fatalf("plan = %+v, %v", p, err)
	}
	p, err = Pick(PickInput{Items: []board.Item{gated, inBlock, plain}, MaxLanes: 1, Gates: gates, Attended: true})
	if err != nil || p.Item.ID != "g" {
		t.Fatalf("attended plan = %+v, %v", p.Item, err)
	}

	// Nothing claimable: a NoneError that says why.
	_, err = Pick(PickInput{Items: []board.Item{gated}, MaxLanes: 1, Gates: gates})
	var none *NoneError
	if !asNone(err, &none) || len(none.Skipped) != 1 || !strings.Contains(err.Error(), "human-gated") {
		t.Fatalf("error = %v", err)
	}
	if _, err = Pick(PickInput{Items: nil, MaxLanes: 1}); err == nil || !strings.Contains(err.Error(), "no item is Ready") {
		t.Fatalf("empty board: %v", err)
	}

	// A bad block is a skip, not a crash.
	bad := ready("bad", "P0", "2026-01-01T00:00:00Z", block("nope = 1"))
	if p, err = Pick(PickInput{Items: []board.Item{bad, plain}, MaxLanes: 1}); err != nil || p.Item.ID != "p" || !strings.Contains(p.Skipped[0].Reason, "unknown key") {
		t.Fatalf("plan = %+v, %v", p, err)
	}

	// Pull requests and redacted items are never claimed.
	pr := ready("pr", "P0", "2026-01-01T00:00:00Z", "")
	pr.Kind = board.KindPullRequest
	if _, err = Pick(PickInput{Items: []board.Item{pr}, MaxLanes: 1}); err == nil || !strings.Contains(err.Error(), "pull_request cannot be worked") {
		t.Fatalf("pr: %v", err)
	}

	// Untrusted authors are passed over before their body is parsed, and Only refuses too.
	untrusted := ready("u", "P0", "2026-01-01T00:00:00Z", block("nope = 1"))
	untrusted.Author = "stranger"
	trusted := ready("t", "P1", "2026-01-02T00:00:00Z", "")
	trusted.Author = "acme"
	check := func(it board.Item) string {
		if it.Author != "acme" {
			return "author " + it.Author + " is not trusted"
		}
		return ""
	}
	if p, err = Pick(PickInput{Items: []board.Item{untrusted, trusted}, MaxLanes: 1, AllowAuthor: check}); err != nil ||
		p.Item.ID != "t" || len(p.Skipped) != 1 || p.Skipped[0].Reason != "author stranger is not trusted" {
		t.Fatalf("allow author: plan = %+v, %v", p, err)
	}
	if _, err = Pick(PickInput{Items: []board.Item{untrusted, trusted}, MaxLanes: 1, Only: "u", AllowAuthor: check}); err == nil ||
		!strings.Contains(err.Error(), "author stranger is not trusted") {
		t.Fatalf("only untrusted: %v", err)
	}
}

func asNone(err error, target **NoneError) bool {
	n, ok := err.(*NoneError)
	if ok {
		*target = n
	}
	return ok
}

func TestPickLaneLimitAndSlots(t *testing.T) {
	a := ready("a", "P0", "2026-01-01T00:00:00Z", paths("x"))
	run1 := running("r1", "1", paths("y"))
	run2 := running("r2", "2", paths("z"))

	if _, err := Pick(PickInput{Items: []board.Item{a, run1}, MaxLanes: 1}); err == nil || !strings.Contains(err.Error(), "1 of 1 lanes are running") ||
		!strings.Contains(err.Error(), "lane 1: acme/widgets#7") {
		t.Fatalf("full: %v", err)
	}
	// The lowest free slot, not the next number.
	p, err := Pick(PickInput{Items: []board.Item{a, run1}, MaxLanes: 3})
	if err != nil || p.Slot != "2" {
		t.Fatalf("slot = %q, %v", p.Slot, err)
	}
	p, _ = Pick(PickInput{Items: []board.Item{a, run2}, MaxLanes: 3})
	if p.Slot != "1" {
		t.Errorf("slot = %q, want 1", p.Slot)
	}
	// A lane named by something that is not a number holds no number.
	odd := running("r3", "alpha", paths("q"))
	if p, _ = Pick(PickInput{Items: []board.Item{a, odd}, MaxLanes: 2}); p.Slot != "1" {
		t.Errorf("slot = %q", p.Slot)
	}
	// Two lanes with the same number do not leave the pick without a slot.
	dup := running("r4", "1", paths("w"))
	if p, err = Pick(PickInput{Items: []board.Item{a, run1, dup}, MaxLanes: 3}); err != nil || p.Slot != "2" {
		t.Errorf("slot = %q, %v", p.Slot, err)
	}
	// More running lanes than a narrowed width still refuses cleanly.
	if _, err := Pick(PickInput{Items: []board.Item{a, run1, run2}, MaxLanes: 1}); err == nil || !strings.Contains(err.Error(), "2 of 1 lanes are running") {
		t.Fatalf("over narrowed width: %v", err)
	}
	// A non-positive width is refused.
	if _, err := Pick(PickInput{Items: []board.Item{a}, MaxLanes: 0}); err == nil || !strings.Contains(err.Error(), "at least 1") {
		t.Fatalf("zero max lanes: %v", err)
	}
}

func TestResolveMaxLanes(t *testing.T) {
	// Precedence: flag > env > adapter.
	got, err := ResolveMaxLanes(0, false, "", 4)
	if err != nil || got != (EffectiveMaxLanes{Value: 4, Ceiling: 4, Source: MaxLanesAdapter}) {
		t.Fatalf("adapter default: %+v, %v", got, err)
	}
	got, err = ResolveMaxLanes(0, false, " 2 ", 4)
	if err != nil || got != (EffectiveMaxLanes{Value: 2, Ceiling: 4, Source: MaxLanesEnvSrc}) {
		t.Fatalf("env override: %+v, %v", got, err)
	}
	got, err = ResolveMaxLanes(3, true, "2", 4)
	if err != nil || got != (EffectiveMaxLanes{Value: 3, Ceiling: 4, Source: MaxLanesFlag}) {
		t.Fatalf("flag beats env: %+v, %v", got, err)
	}
	// Valid flag wins even when env is above the project's ceiling or malformed.
	got, err = ResolveMaxLanes(2, true, "9", 4)
	if err != nil || got != (EffectiveMaxLanes{Value: 2, Ceiling: 4, Source: MaxLanesFlag}) {
		t.Fatalf("flag beats high env: %+v, %v", got, err)
	}
	got, err = ResolveMaxLanes(1, true, "nope", 4)
	if err != nil || got != (EffectiveMaxLanes{Value: 1, Ceiling: 4, Source: MaxLanesFlag}) {
		t.Fatalf("flag beats bad env: %+v, %v", got, err)
	}
	// Whitespace-only env falls through to the adapter.
	got, err = ResolveMaxLanes(0, false, "   ", 3)
	if err != nil || got != (EffectiveMaxLanes{Value: 3, Ceiling: 3, Source: MaxLanesAdapter}) {
		t.Fatalf("blank env: %+v, %v", got, err)
	}

	// Refusals: above ceiling (names both numbers), below floor of 1, non-integer env.
	for name, tc := range map[string]struct {
		flagVal int
		flagSet bool
		envVal  string
		ceiling int
		wants   []string
	}{
		"flag above ceiling": {5, true, "", 2, []string{"--max-lanes", "5", "2", "project.max_lanes"}},
		"env above ceiling":  {0, false, "5", 2, []string{MaxLanesEnv, "5", "2", "project.max_lanes"}},
		"flag zero":          {0, true, "2", 4, []string{"--max-lanes", "at least 1", "0"}},
		"flag negative":      {-1, true, "", 4, []string{"--max-lanes", "at least 1", "-1"}},
		"env zero":           {0, false, "0", 4, []string{MaxLanesEnv, "at least 1", "0"}},
		"env negative":       {0, false, "-2", 4, []string{MaxLanesEnv, "at least 1", "-2"}},
		"env non-integer":    {0, false, "two", 4, []string{MaxLanesEnv, "integer", "two"}},
		"bad ceiling":        {0, false, "", 0, []string{"project.max_lanes", "at least 1", "0"}},
	} {
		_, err := ResolveMaxLanes(tc.flagVal, tc.flagSet, tc.envVal, tc.ceiling)
		if err == nil {
			t.Errorf("%s: expected error", name)
			continue
		}
		for _, want := range tc.wants {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: error %q missing %q", name, err, want)
			}
		}
	}
}

func TestPickPathOverlap(t *testing.T) {
	over := ready("o", "P0", "2026-01-01T00:00:00Z", paths("internal/board/github.go"))
	free := ready("f", "P2", "2026-01-02T00:00:00Z", paths("docs"))
	run := running("r", "1", paths("internal/board"))

	p, err := Pick(PickInput{Items: []board.Item{over, free, run}, MaxLanes: 2})
	if err != nil || p.Item.ID != "f" || len(p.Skipped) != 1 || !strings.Contains(p.Skipped[0].Reason, "its paths overlap lane 1") {
		t.Fatalf("plan = %+v, %v", p, err)
	}
	// An item that predicts nothing may overlap anything, so it waits for a free board.
	unshaped := ready("u", "P0", "2026-01-01T00:00:00Z", "")
	_, err = Pick(PickInput{Items: []board.Item{unshaped, run}, MaxLanes: 2})
	if err == nil || !strings.Contains(err.Error(), "predicts no paths") {
		t.Fatalf("unshaped: %v", err)
	}
	// ...and a running lane that predicts nothing blocks everything.
	_, err = Pick(PickInput{Items: []board.Item{free, running("r", "1", "no block")}, MaxLanes: 2})
	if err == nil || !strings.Contains(err.Error(), "that lane predicts no paths") {
		t.Fatalf("unshaped lane: %v", err)
	}
	// With nothing running, an unshaped item is fine.
	if p, err = Pick(PickInput{Items: []board.Item{unshaped}, MaxLanes: 2}); err != nil || p.Item.ID != "u" {
		t.Fatalf("alone: %v", err)
	}
	// A running lane whose block is broken counts as unknown paths.
	_, err = Pick(PickInput{Items: []board.Item{free, running("r", "1", block("bad = 1"))}, MaxLanes: 2})
	if err == nil {
		t.Fatal("a broken lane block let a claim through")
	}
}

func TestPickOnly(t *testing.T) {
	a := ready("PVTI_aaaaaaaa1", "P0", "2026-01-01T00:00:00Z", "")
	b := ready("PVTI_bbbbbbbb2", "P2", "2026-01-02T00:00:00Z", "", "needs:human")
	inbox := board.Item{ID: "PVTI_cccccccc3", Kind: board.KindDraft, Status: board.Inbox, Title: "x"}
	in := PickInput{Items: []board.Item{a, b, inbox}, MaxLanes: 1, Gates: []string{"needs:human"}}

	in.Only = "PVTI_bbbbbbbb"
	if _, err := Pick(in); err == nil || !strings.Contains(err.Error(), "human-gated") {
		t.Errorf("gated: %v", err)
	}
	in.Attended = true
	if p, err := Pick(in); err != nil || p.Item.ID != b.ID {
		t.Errorf("attended: %v", err)
	}
	in.Only = "PVTI_cccccccc3"
	if _, err := Pick(in); err == nil || !strings.Contains(err.Error(), "Inbox, not Ready") {
		t.Errorf("inbox: %v", err)
	}
	in.Only = "PVTI_zzzzzzzz"
	if _, err := Pick(in); err == nil || !strings.Contains(err.Error(), "no item") {
		t.Errorf("unknown: %v", err)
	}
}

func TestGated(t *testing.T) {
	gates := []string{"needs:human", "risk:high"}
	for name, tc := range map[string]struct {
		it   board.Item
		want string
	}{
		"none":              {board.Item{Body: "plain"}, ""},
		"issue label":       {board.Item{Labels: []string{"bug", "Risk:High"}}, "Risk:High"},
		"block label":       {board.Item{Body: block(`labels = ["needs:human"]`)}, "needs:human"},
		"other labels":      {board.Item{Labels: []string{"bug"}, Body: block(`labels = ["docs"]`)}, ""},
		"unreadable block":  {board.Item{Body: block(`labels = [`)}, "(unreadable hyperion block)"},
		"unknown key block": {board.Item{Body: block(`lables = ["x"]`)}, "(unreadable hyperion block)"},
	} {
		if got := Gated(tc.it, gates); got != tc.want {
			t.Errorf("%s: Gated = %q, want %q", name, got, tc.want)
		}
	}
}

func TestSetSpec(t *testing.T) {
	spec := Spec{Type: "feat", Paths: []string{"internal/export", "docs"}, Labels: []string{"risk:high"}, DoneWhen: "acme export prints \"CSV\"\nand exits 0", DependsOn: []string{"PVTI_a"}, ConflictsWith: []string{"PVTI_b"}}
	for name, tc := range map[string]struct{ body, want string }{
		"no block":    {"Export widgets.", "Export widgets.\n\n```hyperion\n"},
		"empty body":  {"", "```hyperion\n"},
		"block":       {"Intro.\n\n```hyperion\npaths = [\"old\"]\n```\n\nOutro.\n", "Intro.\n\n```hyperion\n"},
		"crlf":        {"Intro.\r\n\r\n```hyperion\r\npaths = [\"old\"]\r\n```\r\n", "Intro.\n\n```hyperion\n"},
		"other fence": {"```go\nx := 1\n```\n", "```go\nx := 1\n```\n\n```hyperion\n"},
	} {
		got, err := SetSpec(tc.body, spec)
		if err != nil || !strings.HasPrefix(got, tc.want) || !strings.HasSuffix(got, "```\n") && !strings.Contains(got, "Outro.") {
			t.Fatalf("%s: %q, %v", name, got, err)
		}
		back, found, err := ParseSpec(got)
		if err != nil || !found || !reflect.DeepEqual(back, spec) {
			t.Errorf("%s: read back %+v, %v", name, back, err)
		}
		if strings.Count(got, "```hyperion") != 1 {
			t.Errorf("%s: %q", name, got)
		}
	}
	// The text around the block survives.
	got, _ := SetSpec("Intro.\n\n```hyperion\npaths = [\"old\"]\n```\n\nOutro.\n", spec)
	if !strings.HasPrefix(got, "Intro.\n\n```hyperion\n") || !strings.HasSuffix(got, "```\n\nOutro.\n") {
		t.Errorf("around the block: %q", got)
	}
	// An empty spec still writes a block that reads back.
	if got, err := SetSpec("x", Spec{}); err != nil || !strings.Contains(got, "```hyperion\n```") {
		t.Errorf("empty spec: %q, %v", got, err)
	}
	for name, tc := range map[string]struct {
		body string
		spec Spec
		want string
	}{
		"two blocks":    {"```hyperion\n```\n```hyperion\n```\n", Spec{}, "2 hyperion blocks"},
		"never closed":  {"```hyperion\npaths = []\n", Spec{}, "never closed"},
		"bad path":      {"x", Spec{Paths: []string{"/etc"}}, "relative"},
		"bad reference": {"x", Spec{DependsOn: []string{"has space"}}, "board item ID"},
	} {
		if _, err := SetSpec(tc.body, tc.spec); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestWithoutSpec(t *testing.T) {
	if got := WithoutSpec("A.\n\n```hyperion\npaths = [\"x\"]\n```\n\nB."); got != "A.\n\n\nB." {
		t.Errorf("got %q", got)
	}
	for _, body := range []string{"plain", "```hyperion\nnever", "```go\n```hyperion\n```\n"} {
		if WithoutSpec(body) != body {
			t.Errorf("%q changed", body)
		}
	}
}

func TestLaneEnvDropsCredentialsAndGitPointers(t *testing.T) {
	in := []string{"PATH=/bin", "GITHUB_TOKEN=x", "HYPERION_APP_KEY=/k", "HYPERION_APP_ID=1", "GH_TOKEN=y", "GIT_DIR=/elsewhere", "HOME=/h", "HYPERION_MODEL=m"}
	got := strings.Join(LaneEnv(in), " ")
	if got != "PATH=/bin HOME=/h HYPERION_MODEL=m" {
		t.Errorf("LaneEnv = %q", got)
	}
}
