package attribution

import (
	"strings"
	"testing"
)

// A squash merge that GitHub finishes with its own Co-authored-by block leaves Assisted-by
// in the paragraph before the last, where git interpret-trailers does not look. The report
// says where the trailer is, so the person reading it does not have to guess.
func TestCheckSaysWhenTrailerSitsInAnEarlierParagraph(t *testing.T) {
	const bot = "acme-bot@example.com"
	p := Policy{BotEmails: []string{bot}}
	squash := Commit{
		SHA: "aaaa", AuthorEmail: bot,
		Message: "chore: raise the ceiling (#4)\n\nAssisted-by: claude-code:model-x\n\n" +
			"Co-authored-by: Acme Bot <acme-bot@example.com>\n",
	}
	got := Check(p, []Commit{squash})
	var missing, coauthor bool
	for _, v := range got {
		switch {
		case strings.Contains(v.Reason, "no Assisted-by trailer"):
			missing = true
			if !strings.Contains(v.Reason, "earlier paragraph") {
				t.Errorf("reason does not say the trailer is in an earlier paragraph: %q", v.Reason)
			}
		case strings.Contains(v.Reason, "Co-authored-by"):
			coauthor = true
		}
	}
	if !missing || !coauthor {
		t.Fatalf("want a missing-trailer and a co-author violation, got %v", got)
	}

	plain := Commit{SHA: "bbbb", AuthorEmail: bot, Message: "chore: nothing (#5)\n"}
	for _, v := range Check(p, []Commit{plain}) {
		if strings.Contains(v.Reason, "earlier paragraph") {
			t.Errorf("a commit with no trailer anywhere must not claim one exists: %q", v.Reason)
		}
	}
}

func TestCheckPassesASquashWithOneFinalBlock(t *testing.T) {
	const bot = "acme-bot@example.com"
	p := Policy{BotEmails: []string{bot}, Coauthors: []string{"dana@example.com"}}
	c := Commit{
		SHA: "cccc", AuthorEmail: bot,
		Message: "feat: add a widget (#6)\n\nAssisted-by: claude-code:model-x\nCo-authored-by: Dana <dana@example.com>\n",
	}
	if got := Check(p, []Commit{c}); len(got) != 0 {
		t.Fatalf("unexpected violations: %v", got)
	}
}
