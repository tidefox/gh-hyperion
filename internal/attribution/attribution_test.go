package attribution

import (
	"strings"
	"testing"
)

const bot = "acme-bot@example.com"

func policy() Policy {
	return Policy{BotEmails: []string{bot}, Coauthors: []string{"dana@example.com"}}
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name   string
		email  string
		msg    string
		reason string // substring of the one expected violation; empty means none
	}{
		{"bot without trailer", bot,
			"feat: add widget\n\nBody text.\n",
			"no Assisted-by"},
		{"bot with trailer", bot,
			"feat: add widget\n\nBody text.\n\nAssisted-by: claude-code:claude-opus-5-5\n",
			""},
		{"bot with two tools", bot,
			"feat: add widget\n\nAssisted-by: claude-code:claude-opus-5-5\nAssisted-by: agy:gemini-4-neon-high\n",
			""},
		{"bot email matched without case", "Acme-Bot@Example.com",
			"feat: add widget\n",
			"no Assisted-by"},
		{"human without trailer", "dana@example.com",
			"fix: typo\n",
			""},
		{"trailer key without case", bot,
			"feat: add widget\n\nassisted-by: claude-code:claude-opus-5-5\n",
			""},
		{"trailer in body does not count", bot,
			"feat: add widget\n\nAssisted-by: claude-code:claude-opus-5-5\nwas tried here.\n\nMore text.\n",
			"no Assisted-by"},
		{"subject alone is not a trailer block", bot,
			"Assisted-by: claude-code:claude-opus-5-5\n",
			"no Assisted-by"},
		{"value without model", bot,
			"feat: add widget\n\nAssisted-by: claude-code\n",
			"malformed"},
		{"bot signs off", bot,
			"feat: add widget\n\nAssisted-by: claude-code:claude-opus-5-5\nSigned-off-by: Acme Bot <acme-bot@example.com>\n",
			"Signed-off-by"},
		{"bot signs off a human commit", "dana@example.com",
			"fix: typo\n\nSigned-off-by: Acme Bot <ACME-BOT@example.com>\n",
			"Signed-off-by"},
		{"human signs off a bot commit", bot,
			"feat: add widget\n\nAssisted-by: claude-code:claude-opus-5-5\nSigned-off-by: Dana <dana@example.com>\n",
			"Signed-off-by"},
		{"human signs off own commit", "dana@example.com",
			"fix: typo\n\nSigned-off-by: Dana <dana@example.com>\n",
			""},
		{"other trailers alongside", bot,
			"feat: add widget\n\nAssisted-by: claude-code:claude-opus-5-5\nCo-authored-by: Dana <dana@example.com>\nReviewed-by: Lee <lee@example.com>\n",
			""},
		{"supervising human matched without case", bot,
			"feat: add widget\n\nAssisted-by: claude-code:claude-opus-5-5\nco-authored-by: Dana <Dana@Example.com>\n",
			""},
		{"AI tool as co-author of a bot commit", bot,
			"feat: add widget\n\nAssisted-by: claude-code:claude-opus-5-5\nCo-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>\nCo-authored-by: Dana <dana@example.com>\n",
			"Co-authored-by names someone other than the supervising human: Claude Opus 5.5 <noreply@anthropic.com>"},
		{"two others named in one violation", bot,
			"feat: add widget\n\nAssisted-by: claude-code:claude-opus-5-5\nCo-authored-by: Tool A <a@example.com>\nCo-authored-by: Tool B <b@example.com>\n",
			"Tool A <a@example.com>, Tool B <b@example.com>"},
		{"co-author without an email", bot,
			"feat: add widget\n\nAssisted-by: claude-code:claude-opus-5-5\nCo-authored-by: Claude\n",
			"Co-authored-by names someone other than the supervising human: Claude"},
		{"human commit may name any co-author", "dana@example.com",
			"fix: typo\n\nCo-authored-by: Claude Opus 5.5 <noreply@anthropic.com>\n",
			""},
		{"blank lines with spaces before trailers", bot,
			"feat: add widget\n \nBody.\n\t\nAssisted-by: claude-code:claude-opus-5-5\n",
			""},
		{"crlf line ends", bot,
			"feat: add widget\r\n\r\nAssisted-by: claude-code:claude-opus-5-5\r\n",
			""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Check(policy(), []Commit{{SHA: "abc123", AuthorEmail: c.email, Message: c.msg}})
			if c.reason == "" {
				if len(got) != 0 {
					t.Fatalf("want no violation, got %+v", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("want one violation containing %q, got %+v", c.reason, got)
			}
			if got[0].SHA != "abc123" || !strings.Contains(got[0].Reason, c.reason) {
				t.Fatalf("want violation on abc123 containing %q, got %+v", c.reason, got[0])
			}
		})
	}
}

func TestNoSupervisingHuman(t *testing.T) {
	p := Policy{BotEmails: []string{bot}}
	c := Commit{SHA: "a", AuthorEmail: bot, Message: "x\n\nAssisted-by: tool:model\nCo-authored-by: Dana <dana@example.com>\n"}
	if got := Check(p, []Commit{c}); len(got) != 1 || !strings.Contains(got[0].Reason, "Co-authored-by") {
		t.Fatalf("with no supervising human, any co-author of a bot commit is a violation; got %+v", got)
	}
}

func TestCustomTrailer(t *testing.T) {
	p := Policy{BotEmails: []string{bot}, Trailer: "Generated-by"}
	ok := Commit{SHA: "a", AuthorEmail: bot, Message: "x\n\nGenerated-by: tool:model\n"}
	bad := Commit{SHA: "b", AuthorEmail: bot, Message: "x\n\nAssisted-by: tool:model\n"}
	got := Check(p, []Commit{ok, bad})
	if len(got) != 1 || got[0].SHA != "b" {
		t.Fatalf("want one violation on b, got %+v", got)
	}
}
