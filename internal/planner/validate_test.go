package planner

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
)

func item(id, status, title, body string, labels ...string) board.Item {
	return board.Item{ID: id, Kind: board.KindDraft, Title: title, Body: body, Status: status, Labels: labels, Created: "2026-12-01T09:00:00Z"}
}

func input() Input {
	return Input{
		Items: []board.Item{
			item("A", board.Inbox, "Add export", "Export widgets."),
			item("B", board.Ready, "Fix sort", "Sorting is wrong.\n\n```hyperion\npaths = [\"internal/sort\"]\n```\n"),
			item("G", board.Inbox, "Rotate keys", "Rotate the signing keys.", "risk:high"),
			item("H", board.Ready, "Gated ready", "Already moved by a person.", "risk:high"),
			item("R", board.InProgress, "Running work", ""),
			item("D", board.Done, "Finished work", ""),
		},
		Gates: []string{"risk:high", "needs:human"},
		Sizes: []string{"S", "M", "L"},
		Tree:  testTree(),
	}
}

// testTree is the repository of the fixtures, at project.base.
func testTree() Tree {
	return Tree{"docs": true, "docs/guide.md": false, "internal": true, "internal/export": true,
		"internal/export/csv.go": false, "internal/sort": true, "go.mod": false}
}

func shape(id string) ItemShape {
	return ItemShape{ID: id, Size: "m", Type: "feat", Paths: []string{"internal/export/", "docs/export.md"}, DoneWhen: "acme export prints CSV"}
}

// good is a proposal that passes against input().
func good() Proposal {
	return Proposal{Order: []string{"B", "H", "A"}, Items: []ItemShape{shape("A")}}
}

func TestValidateAcceptsAGoodProposal(t *testing.T) {
	p, err := Validate(input(), good())
	if err != nil {
		t.Fatal(err)
	}
	if p.Source != "planner" || len(p.Shapes) != 1 || p.Shapes[0].Size != "M" || p.Shapes[0].Spec.Paths[0] != "internal/export" {
		t.Errorf("plan = %+v", p)
	}
	if strings.Join(p.Order, ",") != "B,H,A" {
		t.Errorf("order = %v", p.Order)
	}
}

func TestValidateRejects(t *testing.T) {
	type mod func(p *Proposal)
	for name, tc := range map[string]struct {
		mod  mod
		want string
	}{
		"unknown item shaped":         {func(p *Proposal) { p.Items = append(p.Items, shape("ZZ")) }, "items[1] (ZZ): not an Inbox or Ready item"},
		"running item shaped":         {func(p *Proposal) { p.Items = append(p.Items, shape("R")) }, "items[1] (R): not an Inbox or Ready item"},
		"unknown item ordered":        {func(p *Proposal) { p.Order = append(p.Order, "ZZ") }, `order[3]: "ZZ" is not an Inbox or Ready item`},
		"item shaped twice":           {func(p *Proposal) { p.Items = append(p.Items, shape("A")) }, "shaped twice"},
		"item ordered twice":          {func(p *Proposal) { p.Order = append(p.Order, "A") }, "listed twice"},
		"order lacks a ready item":    {func(p *Proposal) { p.Order = []string{"B", "A"} }, "order lacks H"},
		"order lacks a shaped item":   {func(p *Proposal) { p.Order = []string{"B", "H"} }, "order lacks A"},
		"order has an unshaped item":  {func(p *Proposal) { p.Order = []string{"B", "H", "A", "G"} }, `"G" is not Ready and is not being shaped`},
		"gated item made ready":       {func(p *Proposal) { p.Items = append(p.Items, shape("G")); p.Order = append(p.Order, "G") }, "human-gated item (risk:high)"},
		"size not offered":            {func(p *Proposal) { p.Items[0].Size = "XL" }, `size "XL" is not one of S, M, L`},
		"type unknown":                {func(p *Proposal) { p.Items[0].Type = "wip" }, `type "wip"`},
		"no paths":                    {func(p *Proposal) { p.Items[0].Paths = nil }, "no paths"},
		"absolute path":               {func(p *Proposal) { p.Items[0].Paths = []string{"/etc/passwd"} }, "relative to the repository root"},
		"path leaves the repo":        {func(p *Proposal) { p.Items[0].Paths = []string{"a/../../b"} }, "leaves the repository"},
		"glob path":                   {func(p *Proposal) { p.Items[0].Paths = []string{"internal/**/*.go"} }, "not a plain path"},
		"duplicate path":              {func(p *Proposal) { p.Items[0].Paths = []string{"docs", "./docs/"} }, "listed twice"},
		"missing directory":           {func(p *Proposal) { p.Items[0].Paths = []string{"src/"} }, `items[0] (A): paths[0]: the directory "src" does not exist at project.base`},
		"missing directory, no slash": {func(p *Proposal) { p.Items[0].Paths = []string{"src/main.go"} }, `"src/main.go" does not exist at project.base and neither does its directory "src"`},
		"missing nested directory":    {func(p *Proposal) { p.Items[0].Paths = []string{"internal/nothere/x.go"} }, `neither does its directory "internal/nothere"`},
		"file named as a directory":   {func(p *Proposal) { p.Items[0].Paths = []string{"go.mod/"} }, `"go.mod/" is a file, not a directory`},
		"new file under a file":       {func(p *Proposal) { p.Items[0].Paths = []string{"go.mod/x"} }, `neither does its directory "go.mod"`},
		"no done_when":                {func(p *Proposal) { p.Items[0].DoneWhen = "  " }, "done_when"},
		"depends on unknown":          {func(p *Proposal) { p.Items[0].DependsOn = []string{"ZZ"} }, `depends_on[0]: "ZZ" is not a live item`},
		"depends on finished":         {func(p *Proposal) { p.Items[0].DependsOn = []string{"D"} }, `"D" is not a live item`},
		"depends on itself":           {func(p *Proposal) { p.Items[0].DependsOn = []string{"A"} }, "cannot name itself"},
		"conflicts twice":             {func(p *Proposal) { p.Items[0].ConflictsWith = []string{"R", "R"} }, "listed twice"},
		"order before dependency":     {func(p *Proposal) { p.Items[0].DependsOn = []string{"B"}; p.Order = []string{"A", "B", "H"} }, "puts A before B"},
		"split shaped too":            {func(p *Proposal) { p.Splits = []SplitIdea{split("A")} }, "also shaped"},
		"split of unknown item":       {func(p *Proposal) { p.Splits = []SplitIdea{split("ZZ")} }, "splits[0] (ZZ): not an Inbox or Ready"},
		"split with one part":         {func(p *Proposal) { s := split("G"); s.Parts = s.Parts[:1]; p.Splits = []SplitIdea{s} }, "2 to 8 parts"},
		"item held twice": {func(p *Proposal) {
			p.Splits = []SplitIdea{split("G")}
			p.Questions = []QuestionFor{{ID: "G", Question: "why?"}}
		}, "held twice"},
		"empty question": {func(p *Proposal) { p.Questions = []QuestionFor{{ID: "G", Question: " "}} }, "needs text"},
	} {
		p := good()
		tc.mod(&p)
		_, err := Validate(input(), p)
		var ve *ValidationError
		if err == nil || !asValidation(err, &ve) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

func TestValidateAcceptsPathsThatExistOrAreNewFilesInADirectoryThatDoes(t *testing.T) {
	p := good()
	// A directory with and without its slash, a file, a new file beside it, a new file at the
	// root, and the whole repository.
	p.Items[0].Paths = []string{"internal/export/", "internal/sort", "docs/guide.md", "docs/new.md", "NOTES.md", "."}
	plan, err := Validate(input(), p)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(plan.Shapes[0].Spec.Paths, ","); got != "internal/export,internal/sort,docs/guide.md,docs/new.md,NOTES.md,." {
		t.Errorf("paths = %s", got)
	}
}

func TestValidateReportsEveryMissingPath(t *testing.T) {
	p := good()
	p.Items[0].Paths = []string{"src/", "docs", "lib/x.go"}
	_, err := Validate(input(), p)
	ve, _ := err.(*ValidationError)
	if ve == nil || len(ve.Problems) != 2 || !strings.Contains(ve.Problems[0], "paths[0]") || !strings.Contains(ve.Problems[1], "paths[2]") {
		t.Fatalf("err = %v", err)
	}
}

func TestValidateRejectsAShapedItemWhenTheTreeIsUnknown(t *testing.T) {
	in := input()
	in.Tree = nil
	_, err := Validate(in, good())
	if err == nil || !strings.Contains(err.Error(), "project.base could not be read") {
		t.Fatalf("err = %v", err)
	}
	// With nothing to shape there is no path to check.
	if _, err := Validate(in, Proposal{Order: []string{"B", "H"}}); err != nil {
		t.Fatal(err)
	}
}

func asValidation(err error, out **ValidationError) bool {
	ve, ok := err.(*ValidationError)
	*out = ve
	return ok
}

func split(id string) SplitIdea {
	return SplitIdea{ID: id, Reason: "about 900 lines", Parts: []Part{{Title: "Part one", Summary: "a"}, {Title: "Part two", Summary: "b"}}}
}

func TestValidateReportsEveryProblemAndAcceptsNothing(t *testing.T) {
	p := good()
	p.Items[0].Size, p.Items[0].Type = "XXL", "wip"
	p.Order = append(p.Order, "ZZ")
	_, err := Validate(input(), p)
	ve, _ := err.(*ValidationError)
	if ve == nil || len(ve.Problems) != 3 {
		t.Fatalf("err = %v", err)
	}
}

func TestValidateSplitsAndQuestionsAreHeldNotApplied(t *testing.T) {
	p := good()
	p.Splits = []SplitIdea{split("G")}
	p.Questions = []QuestionFor{{ID: "B", Question: "Which sort order?"}}
	plan, err := Validate(input(), p)
	if err != nil || len(plan.Holds) != 2 || plan.Holds[0].Kind != "split" || len(plan.Holds[0].Parts) != 2 || plan.Holds[1].Kind != "question" {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	// A Ready item with a question stays in the order, and stays Ready.
	if strings.Join(plan.Order, ",") != "B,H,A" {
		t.Errorf("order = %v", plan.Order)
	}
}

func TestValidateGatedReadyItemMayBeShapedButNotMoved(t *testing.T) {
	p := good()
	p.Items = append(p.Items, shape("H"))
	if _, err := Validate(input(), p); err != nil {
		t.Errorf("shaping a gated item that is already Ready: %v", err)
	}
}

func TestValidateGateReadFromTheItemsOwnBlock(t *testing.T) {
	in := input()
	in.Items[0].Body = "Export.\n\n```hyperion\nlabels = [\"needs:human\"]\n```\n"
	if _, err := Validate(in, good()); err == nil || !strings.Contains(err.Error(), "human-gated item (needs:human)") {
		t.Errorf("err = %v", err)
	}
	// A block nobody can read fails closed.
	in.Items[0].Body = "```hyperion\nnever closed"
	if _, err := Validate(in, good()); err == nil || !strings.Contains(err.Error(), "human-gated") {
		t.Errorf("unreadable block: %v", err)
	}
}

func TestValidateDependencyCycles(t *testing.T) {
	in := input()
	// B (Ready) already depends on A in its block; A may not depend on B.
	in.Items[1].Body = "x\n\n```hyperion\npaths = [\"internal/sort\"]\ndepends_on = [\"A\"]\n```\n"
	p := good()
	p.Items[0].DependsOn = []string{"B"}
	p.Order = []string{"A", "B", "H"}
	if _, err := Validate(in, p); err == nil || !strings.Contains(err.Error(), "dependencies form a cycle: A -> B -> A") {
		t.Errorf("err = %v", err)
	}
	// The person's keys win over the planner's, so a cycle is judged on what will stand.
	in.Items[0].Body = "Export.\n\n```hyperion\ndepends_on = [\"R\"]\n```\n"
	if _, err := Validate(in, p); err != nil {
		t.Errorf("a planner dependency the block overrides still counted: %v", err)
	}
}

func TestValidateWithoutASizeField(t *testing.T) {
	in := input()
	in.Sizes = nil
	p := good()
	p.Items[0].Size = "anything"
	plan, err := Validate(in, p)
	if err != nil || plan.Shapes[0].Size != "" {
		t.Errorf("plan = %+v, %v", plan, err)
	}
}

func TestValidateLimits(t *testing.T) {
	p := good()
	for i := 0; i < maxListed; i++ {
		p.Order = append(p.Order, "A")
	}
	if _, err := Validate(input(), p); err == nil || !strings.Contains(err.Error(), "order has") {
		t.Errorf("err = %v", err)
	}
}

func TestDecodeIsStrict(t *testing.T) {
	ok := `{"order":["I1"],"items":[],"splits":[],"questions":[]}`
	if _, err := Decode([]byte(ok)); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{
		"labels field":  `{"order":[],"items":[{"id":"I1","labels":["x"]}],"splits":[],"questions":[]}`,
		"status field":  `{"order":[],"items":[],"splits":[],"questions":[],"status":"Ready"}`,
		"trailing text": ok + ` and then some`,
		"two values":    ok + ok,
		"not json":      `Sure! Here is the plan`,
		"wrong type":    `{"order":"I1"}`,
		"oversize":      strings.Repeat(" ", maxProposal+1),
	} {
		if _, err := Decode([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Decode([]byte(`{"order":[],"items":[{"id":"I1","labels":["x"]}]}`)); err == nil || !strings.Contains(err.Error(), "labels") {
		t.Errorf("a labels field is not named in the error: %v", err)
	}
}

// The schema and the Go types name the same fields, and the schema forbids any other.
func TestSchemaMatchesTheTypes(t *testing.T) {
	var s map[string]any
	if err := json.Unmarshal(Schema, &s); err != nil {
		t.Fatal(err)
	}
	checkObject(t, "proposal", s, Proposal{})
	props := s["properties"].(map[string]any)
	checkObject(t, "items", props["items"].(map[string]any)["items"].(map[string]any), ItemShape{})
	checkObject(t, "splits", props["splits"].(map[string]any)["items"].(map[string]any), SplitIdea{})
	checkObject(t, "parts", props["splits"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["parts"].(map[string]any)["items"].(map[string]any), Part{})
	checkObject(t, "questions", props["questions"].(map[string]any)["items"].(map[string]any), QuestionFor{})
	for _, bad := range []string{"status", "labels", "gate"} {
		if strings.Contains(string(Schema), `"`+bad+`"`) {
			t.Errorf("the schema mentions %q: a proposal must have no way to ask for it", bad)
		}
	}
}

// checkObject checks that a schema object lists, and requires, exactly the JSON fields of v,
// and allows no others.
func checkObject(t *testing.T, name string, schema map[string]any, v any) {
	t.Helper()
	if schema["additionalProperties"] != false {
		t.Errorf("%s: additionalProperties is not false", name)
	}
	var fields []string
	rt := reflect.TypeOf(v)
	for i := 0; i < rt.NumField(); i++ {
		tag, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
		fields = append(fields, tag)
	}
	var props, req []string
	for k := range schema["properties"].(map[string]any) {
		props = append(props, k)
	}
	for _, k := range schema["required"].([]any) {
		req = append(req, k.(string))
	}
	sort.Strings(fields)
	sort.Strings(props)
	sort.Strings(req)
	if !reflect.DeepEqual(fields, props) || !reflect.DeepEqual(fields, req) {
		t.Errorf("%s: struct fields %v, schema properties %v, required %v", name, fields, props, req)
	}
}

func TestSchemaCopyIsIdentical(t *testing.T) {
	b, err := os.ReadFile("../../schema/planner.json")
	if err != nil || !bytes.Equal(b, Schema) {
		t.Errorf("schema/planner.json differs from internal/planner/schema.json (%v)", err)
	}
}
