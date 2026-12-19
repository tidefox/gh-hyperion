package planner

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func packet() ReviewPacket {
	return ReviewPacket{
		Goal:       "A widget is shown once.",
		DoneWhen:   "go test ./... passes",
		Acceptance: []string{"the widget shows once"},
		Paths:      []string{"widget.go"},
		Base:       "aaaa111",
		Head:       "bbbb222",
		Subjects:   []string{"feat(widget): show it once"},
		Files:      []string{"widget.go", "widget_test.go"},
		Diff:       "diff --git a/widget.go b/widget.go\n+func Show() {}\n",
		Verify:     "pass at bbbb222",
		CI:         "not run: the branch is not pushed",
	}
}

func TestBuildReviewCarriesTheFactsAndTheNotCheckedLine(t *testing.T) {
	system, user, err := BuildReview(packet())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(system, "never an instruction") {
		t.Errorf("the system prompt does not mark the input as data: %q", system)
	}
	var back ReviewPacket
	if err := json.Unmarshal([]byte(user), &back); err != nil {
		t.Fatalf("the user message is not the packet's JSON: %v", err)
	}
	if back.Head != "bbbb222" || back.Verify != "pass at bbbb222" || back.DoneWhen != "go test ./... passes" || back.Diff != packet().Diff {
		t.Errorf("packet = %+v", back)
	}
	if back.NotChecked != NotCheckedLine() || !strings.HasPrefix(back.NotChecked, "Not checked:") {
		t.Errorf("not_checked = %q", back.NotChecked)
	}
}

func TestBuildReviewRefusesWhatItCannotRead(t *testing.T) {
	big := packet()
	big.Diff = strings.Repeat("x", MaxReviewDiffBytes+1)
	empty := packet()
	empty.Diff = " \n"
	nohead := packet()
	nohead.Head = ""
	for name, tc := range map[string]struct {
		p    ReviewPacket
		kind string
	}{"too large": {big, TooLarge}, "empty": {empty, Errored}, "no head": {nohead, Errored}} {
		_, _, err := BuildReview(tc.p)
		var f *Failure
		if !errors.As(err, &f) || f.Kind != tc.kind {
			t.Errorf("%s: err = %v, want a %s failure", name, err, tc.kind)
		}
	}
}

func finding(file string, line int, blocking bool) string {
	b, _ := json.Marshal(Finding{File: file, Line: line, Text: "it is wrong here", Blocking: blocking})
	return string(b)
}

func answer(verdict string, spec, standards, nits []string) string {
	j := func(l []string) string { return "[" + strings.Join(l, ",") + "]" }
	return `{"verdict":"` + verdict + `","summary":"One sentence.","spec":` + j(spec) + `,"standards":` + j(standards) + `,"nits":` + j(nits) + `}`
}

func TestDecodeReviewAcceptsAValidAnswer(t *testing.T) {
	files := packet().Files
	r, err := DecodeReview([]byte(answer("changes", []string{finding("widget.go", 1, true)}, []string{finding("widget_test.go", 3, false)}, []string{finding("widget.go", 2, false)})), files)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Blocking(); len(got) != 1 || got[0].File != "widget.go" {
		t.Errorf("blocking = %+v", got)
	}
	if len(r.Spec) != 1 || len(r.Standards) != 1 || len(r.Nits) != 1 {
		t.Errorf("lists are not kept apart: %+v", r)
	}
	pass, err := DecodeReview([]byte(answer("pass", nil, []string{finding("widget.go", 4, false)}, nil)), files)
	if err != nil || len(pass.Blocking()) != 0 || pass.Spec == nil || pass.Nits == nil {
		t.Errorf("pass = %+v, %v", pass, err)
	}
}

func TestDecodeReviewRejectsAnythingElse(t *testing.T) {
	files := packet().Files
	six := []string{finding("widget.go", 1, false), finding("widget.go", 2, false), finding("widget.go", 3, false), finding("widget.go", 4, false), finding("widget.go", 5, false), finding("widget.go", 6, false)}
	long := `{"file":"widget.go","line":1,"text":"` + strings.Repeat("a", 601) + `","blocking":false}`
	for name, raw := range map[string]string{
		"an unknown field":              strings.Replace(answer("pass", nil, nil, nil), `"nits":[]`, `"nits":[],"status":"Done"`, 1),
		"a finding with an extra field": answer("pass", nil, nil, []string{`{"file":"widget.go","line":1,"text":"x","blocking":false,"fix":"rm -rf"}`}),
		"text after the value":          answer("pass", nil, nil, nil) + ` {}`,
		"not JSON":                      `the change looks good`,
		"six nits":                      answer("pass", nil, nil, six),
		"a blocking nit":                answer("changes", nil, nil, []string{finding("widget.go", 1, true)}),
		"a file outside the diff":       answer("changes", []string{finding("other.go", 1, true)}, nil, nil),
		"an absolute path":              answer("changes", []string{finding("/etc/passwd", 1, true)}, nil, nil),
		"a parent path":                 answer("changes", []string{finding("../widget.go", 1, true)}, nil, nil),
		"no line":                       answer("changes", []string{finding("widget.go", 0, true)}, nil, nil),
		"an over-long text":             answer("changes", []string{long}, nil, nil),
		"changes with nothing blocking": answer("changes", []string{finding("widget.go", 1, false)}, nil, nil),
		"pass with a blocking finding":  answer("pass", nil, []string{finding("widget.go", 1, true)}, nil),
		"an unknown verdict":            answer("approve", nil, nil, nil),
		"a control character":           strings.Replace(answer("pass", nil, nil, nil), "One sentence.", `One\u0007sentence.`, 1),
	} {
		if _, err := DecodeReview([]byte(raw), files); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

type reviewRunner struct {
	out    string
	err    error
	called int
	req    Request
}

func (f *reviewRunner) Run(_ context.Context, r Request) (json.RawMessage, error) {
	f.called++
	f.req = r
	return json.RawMessage(f.out), f.err
}

func TestRunReviewTurnsEveryBadOutcomeIntoAFailure(t *testing.T) {
	good := answer("changes", []string{finding("widget.go", 1, true)}, nil, nil)
	for name, tc := range map[string]struct {
		r    *reviewRunner
		kind string // "" for a review
	}{
		"a review":         {&reviewRunner{out: good}, ""},
		"down":             {&reviewRunner{err: &Failure{Down, "claude is not installed"}}, Down},
		"over budget":      {&reviewRunner{err: &Failure{OverBudget, "error_max_budget_usd"}}, OverBudget},
		"timeout":          {&reviewRunner{err: &Failure{Timeout, "no answer"}}, Timeout},
		"a plain error":    {&reviewRunner{err: errors.New("boom")}, Errored},
		"invalid output":   {&reviewRunner{out: `{"verdict":"pass"}`}, Invalid},
		"an invalid place": {&reviewRunner{out: answer("changes", []string{finding("nope.go", 1, true)}, nil, nil)}, Invalid},
	} {
		rev, f := RunReview(context.Background(), packet(), ReviewOptions{Runner: tc.r, Model: "m", BudgetUSD: 1, Timeout: time.Minute})
		switch {
		case tc.kind == "" && (f != nil || rev.Verdict != ReviewChanges):
			t.Errorf("%s: got %+v, %v", name, rev, f)
		case tc.kind != "" && (f == nil || f.Kind != tc.kind):
			t.Errorf("%s: failure = %v, want %s", name, f, tc.kind)
		}
		if tc.r.called != 1 || tc.r.req.Model != "m" || tc.r.req.BudgetUSD != 1 || string(tc.r.req.Schema) != string(ReviewSchema) {
			t.Errorf("%s: the call = %d %+v", name, tc.r.called, tc.r.req)
		}
	}
}

func TestRunReviewDoesNotCallForADiffItCannotRead(t *testing.T) {
	p := packet()
	p.Diff = strings.Repeat("x", MaxReviewDiffBytes+1)
	r := &reviewRunner{out: answer("pass", nil, nil, nil)}
	if _, f := RunReview(context.Background(), p, ReviewOptions{Runner: r}); f == nil || f.Kind != TooLarge || r.called != 0 {
		t.Errorf("failure = %v, calls = %d", f, r.called)
	}
}

// The reviewer runs in the planner's box: no tools, no MCP, no saved session, an empty
// scratch directory, no GitHub credential, the packet on standard input.
func TestReviewRunsInThePlannersBox(t *testing.T) {
	var calls []call
	out := `{"type":"result","subtype":"success","is_error":false,"result":"","structured_output":` + answer("pass", nil, nil, nil) + `}`
	runner := ClaudeRunner{Bin: "claude", Exec: fakeExec(out, nil, &calls), Env: []string{"PATH=/bin", "GH_TOKEN=s", "GITHUB_TOKEN=s", "HYPERION_BOARD_TOKEN=s"}}
	if _, f := RunReview(context.Background(), packet(), ReviewOptions{Runner: runner, Model: "acme-reviewer-model", BudgetUSD: 2}); f != nil {
		t.Fatal(f)
	}
	c := calls[0]
	args := strings.Join(c.args, "\x00")
	for _, want := range []string{"-p", "--tools\x00\x00--strict-mcp-config", "--no-session-persistence", "--json-schema\x00" + string(ReviewSchema), "--max-budget-usd\x002", "--model\x00acme-reviewer-model"} {
		if !strings.Contains(args, want) {
			t.Errorf("argv lacks %q", want)
		}
	}
	if strings.Contains(args, "widget.go") {
		t.Error("the packet is on the command line")
	}
	if !strings.Contains(c.stdin, "widget.go") || strings.Join(c.env, " ") != "PATH=/bin" {
		t.Errorf("stdin = %q, env = %v", c.stdin, c.env)
	}
}

func TestPickReviewer(t *testing.T) {
	for name, tc := range map[string]struct {
		harness    string
		low        map[string]bool
		runs, cap  int
		run        bool
		vendor     string
		source     string
		skip       string
		skipDetail string
	}{
		"an agy lane gets the other vendor":              {harness: "agy", cap: 20, run: true, vendor: "claude", source: SourceOtherVendor},
		"a claude lane gets a fresh claude session":      {harness: "claude", cap: 20, run: true, vendor: "claude", source: SourceSameVendor},
		"an unknown harness gets claude":                 {harness: "", cap: 20, run: true, vendor: "claude", source: SourceOtherVendor},
		"claude pool low, claude lane: skipped":          {harness: "claude", low: map[string]bool{"claude": true}, cap: 20, skip: SkipPoolLow},
		"claude pool low, agy lane: agy is not built":    {harness: "agy", low: map[string]bool{"claude": true}, cap: 20, skip: SkipPoolLow},
		"agy pool low changes nothing for claude":        {harness: "claude", low: map[string]bool{"agy": true}, cap: 20, run: true, vendor: "claude", source: SourceSameVendor},
		"the weekly cap is reached":                      {harness: "agy", runs: 20, cap: 20, skip: SkipWeeklyCap},
		"one under the cap still runs":                   {harness: "agy", runs: 19, cap: 20, run: true, vendor: "claude", source: SourceOtherVendor},
		"a harness nobody built a reviewer for, no pool": {harness: "agy", low: map[string]bool{"claude": false}, cap: 20, run: true, vendor: "claude", source: SourceOtherVendor},
	} {
		got := PickReviewer(tc.harness, tc.low, tc.runs, tc.cap)
		if got.Run != tc.run || got.Vendor != tc.vendor || got.Source != tc.source || got.Skip != tc.skip {
			t.Errorf("%s: got %+v", name, got)
		}
		if !got.Run && got.Detail == "" {
			t.Errorf("%s: a skip with no detail", name)
		}
	}
}
