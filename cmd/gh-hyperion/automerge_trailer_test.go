package main

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/attribution"
	"github.com/tidefox/gh-hyperion/internal/ghapp"
)

// The squash body is one trailer block with no blank line in it, so that appended to the
// headline it is the message's last paragraph and git reads every line of it as a trailer.
func TestSquashBodyIsOneFinalTrailerBlock(t *testing.T) {
	attr := adapter.Attribution{HumanCoauthor: "Dana <dana@example.com>"}
	commits := []ghapp.PRCommit{
		{SHA: "1", Message: "feat: one\n\nAssisted-by: claude-code:model-x\nCo-authored-by: Dana <dana@example.com>\n"},
		{SHA: "2", Message: "fix: two\n\nAssisted-by: agy:model-y\nCo-authored-by: Dana <dana@example.com>\n"},
		{SHA: "3", Message: "fix: three\n\nAssisted-by: claude-code:model-x\n"},
	}
	body := squashBody(commits, attr)
	if strings.Contains(body, "\n\n") || strings.HasSuffix(body, "\n") {
		t.Fatalf("body is not one block: %q", body)
	}
	msg := "feat: a widget (#7)\n\n" + body
	var tools, coauthors []string
	for _, tr := range attribution.Trailers(msg) {
		switch tr.Key {
		case "Assisted-by":
			tools = append(tools, tr.Value)
		case "Co-authored-by":
			coauthors = append(coauthors, tr.Value)
		}
	}
	if got := strings.Join(tools, ","); got != "claude-code:model-x,agy:model-y" {
		t.Errorf("Assisted-by in the final block = %q", got)
	}
	if len(coauthors) != 1 {
		t.Errorf("Co-authored-by in the final block = %q, want the human once", coauthors)
	}
}

// No AI tool, and not the App either, is written as a co-author in the body hyp arms with.
func TestSquashBodyNamesNoBotAsCoauthor(t *testing.T) {
	commits := []ghapp.PRCommit{{
		SHA: "1",
		Message: "feat: one\n\nAssisted-by: claude-code:model-x\n" +
			"Co-authored-by: Claude <noreply@example.com>\n" +
			"Co-authored-by: acme-app[bot] <1+acme-app[bot]@users.noreply.github.com>\n",
	}}
	body := squashBody(commits, adapter.Attribution{HumanCoauthor: "Dana <dana@example.com>"})
	if strings.Contains(body, "Co-authored-by") {
		t.Fatalf("body names a co-author that is not the supervising human: %q", body)
	}
	if body != "Assisted-by: claude-code:model-x" {
		t.Fatalf("body = %q", body)
	}
}
