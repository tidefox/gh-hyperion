package lane

import (
	"regexp"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func layoutInput(operator bool) BriefInput {
	in := briefInput()
	in.Spec.Goal = "Export widgets as CSV"
	in.Spec.Why = "Operators import the table."
	in.Spec.Acceptance = []string{"export writes one row per widget", "  "}
	in.Spec.OutOfScope = []string{"JSON export"}
	in.Spec.Pointers = []string{"docs/export.md"}
	in.Limits = BriefLimits{LaneTurnMinutes: 30, CIMinutes: 45, CIStartMinutes: 10, Wakes: 2, ReviewRounds: 2}
	if operator {
		in.Lane.Mode = lanerec.ModeOperator
	}
	return in
}

// section returns the text of the "## name" section, up to the next heading or the end.
func section(t *testing.T, brief, name string) string {
	t.Helper()
	head := "\n## " + name + "\n"
	i := strings.Index(brief, head)
	if i < 0 {
		t.Fatalf("brief has no %q section:\n%s", name, brief)
	}
	rest := brief[i+len(head):]
	if j := strings.Index(rest, "\n## "); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func TestBriefLayoutContractRulesLimitsEndOfTurn(t *testing.T) {
	for _, operator := range []bool{false, true} {
		in := layoutInput(operator)
		in.Journal = []journal.Entry{
			entry(KindClaim, 0, map[string]any{"lane": "1"}),
			entry(KindFailure, 1, map[string]any{"reason": "verify failed", "output": "boom"}),
		}
		got := Brief(in)
		order := []string{
			"## Goal\n", "## Why\n", "## Acceptance\n", "## Done when\n", "## Out of scope\n", "## Pointers\n",
			"## Rules of this lane\n", "## Limits of this lane\n", "## End of turn\n",
		}
		prev := -1
		for _, h := range order {
			idx := strings.Index(got, "\n"+h)
			if idx < 0 {
				t.Fatalf("operator=%v: brief lacks %q:\n%s", operator, h, got)
			}
			if idx <= prev {
				t.Errorf("operator=%v: %q is out of order:\n%s", operator, h, got)
			}
			prev = idx
		}
		// What happened before comes after the limits, and the end-of-turn line is last.
		for _, h := range []string{"## History\n", "## Last failure\n"} {
			if idx := strings.Index(got, "\n"+h); idx < strings.Index(got, "\n## Limits of this lane\n") {
				t.Errorf("operator=%v: %q comes before the limits:\n%s", operator, h, got)
			}
		}
		if strings.Index(got, "\n## End of turn\n") < strings.Index(got, "\n## Last failure\n") || strings.Contains(section(t, got, "End of turn"), "\n## ") {
			t.Errorf("operator=%v: the end-of-turn line is not last:\n%s", operator, got)
		}
		if !strings.Contains(section(t, got, "Acceptance"), "- export writes one row per widget\n") {
			t.Errorf("operator=%v: acceptance not listed:\n%s", operator, got)
		}
		if strings.Contains(section(t, got, "Acceptance"), "- \n") {
			t.Errorf("operator=%v: a blank acceptance entry is listed", operator)
		}
	}
}

func TestBriefEndOfTurnLineSaysHowToEndATurn(t *testing.T) {
	auto := section(t, Brief(layoutInput(false)), "End of turn")
	for _, want := range []string{"end your turn", "Hyperion pushes the branch", "wakes you with the result", "stuck"} {
		if !strings.Contains(auto, want) {
			t.Errorf("automated end of turn lacks %q: %q", want, auto)
		}
	}
	op := section(t, Brief(layoutInput(true)), "End of turn")
	for _, want := range []string{"End your turn", "CI is green", "stuck"} {
		if !strings.Contains(op, want) {
			t.Errorf("operator end of turn lacks %q: %q", want, op)
		}
	}
	if strings.Contains(op, "Hyperion pushes") {
		t.Errorf("operator-run end of turn says Hyperion pushes: %q", op)
	}
}

func TestBriefLimitsStateDeadlinesCapsAndWhatNotToTouch(t *testing.T) {
	auto := section(t, Brief(layoutInput(false)), "Limits of this lane")
	for _, want := range []string{
		"Stay inside the predicted paths", "`.github/workflows/`", "Do not merge, approve",
		"10 minutes to start and 45 minutes to finish", "cut off after 30 minutes", "2 tries",
		"at most 2 times for one kind of failure", "at most 2 rounds",
	} {
		if !strings.Contains(auto, want) {
			t.Errorf("limits lack %q:\n%s", want, auto)
		}
	}
	// Nothing wakes an operator-run lane, and no hook bounds its turn.
	op := section(t, Brief(layoutInput(true)), "Limits of this lane")
	for _, not := range []string{"wakes you", "cut off", "tries"} {
		if strings.Contains(op, not) {
			t.Errorf("operator-run limits say %q:\n%s", not, op)
		}
	}
	for _, want := range []string{"`.github/workflows/`", "45 minutes to finish", "at most 2 rounds"} {
		if !strings.Contains(op, want) {
			t.Errorf("operator-run limits lack %q:\n%s", want, op)
		}
	}
	// A number the input leaves out has no line.
	bare := layoutInput(false)
	bare.Limits = BriefLimits{}
	got := section(t, Brief(bare), "Limits of this lane")
	for _, not := range []string{"minutes", "wakes you", "rounds"} {
		if strings.Contains(got, not) {
			t.Errorf("limits with no numbers say %q:\n%s", not, got)
		}
	}
	if !strings.Contains(got, "`.github/workflows/`") {
		t.Errorf("limits lost what not to touch:\n%s", got)
	}
}

var (
	codeSpan = regexp.MustCompile("`[^`]*`")
	shouting = regexp.MustCompile(`\b[A-Z]{3,}\b`)
)

func TestBriefRulesUseNoCapitalsOrEmphasis(t *testing.T) {
	for _, operator := range []bool{false, true} {
		got := Brief(layoutInput(operator))
		for _, name := range []string{"Rules of this lane", "Limits of this lane", "End of turn"} {
			text := codeSpan.ReplaceAllString(section(t, got, name), "")
			for _, bad := range []string{"**", "__", "!", "<b>", "<strong>"} {
				if strings.Contains(text, bad) {
					t.Errorf("operator=%v: %q uses emphasis %q:\n%s", operator, name, bad, text)
				}
			}
			// API is a name, not stress; anything else in capitals is.
			if m := shouting.FindString(strings.ReplaceAll(text, "API", "Api")); m != "" {
				t.Errorf("operator=%v: %q shouts %q:\n%s", operator, name, m, text)
			}
		}
	}
}

func TestBriefOperatorNoteHasItsOwnSection(t *testing.T) {
	in := layoutInput(false)
	without := Brief(in)
	if strings.Contains(without, "## Operator note") {
		t.Errorf("a brief with no note has the section:\n%s", without)
	}

	// White space is no note: the brief is the same as with none.
	in.OperatorNote = " \n\t "
	if got := Brief(in); got != without {
		t.Errorf("a white-space note changed the brief:\n%s", got)
	}

	in.OperatorNote = "Start with the CSV writer.\nLeave the docs for later."
	got := Brief(in)
	note := section(t, got, "Operator note")
	if !strings.Contains(note, "Start with the CSV writer.\nLeave the docs for later.") {
		t.Errorf("the note is not in its section: %q", note)
	}
	// It follows the contract and comes before the rules.
	i, c, r := strings.Index(got, "\n## Operator note\n"), strings.Index(got, "\n## Pointers\n"), strings.Index(got, "\n## Rules of this lane\n")
	if !(c < i && i < r) {
		t.Errorf("the note is not between the contract and the rules (%d, %d, %d):\n%s", c, i, r, got)
	}
}
