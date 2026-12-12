package commitmsg

import (
	"strings"
	"testing"
)

func TestSubject(t *testing.T) {
	ok := []string{
		"feat: add a thing",
		"fix(attribution): find trailers after blank lines",
		"feat(api)!: drop the old flag",
		"docs: ADR 0002",
		"fix: reject harness:model:extra values",
		"ci: pin zizmor",
		`Revert "feat: add a thing"`,
		`Revert "docs: ` + strings.Repeat("a", MaxSubject-len("docs: ")) + `"`,
		"docs: " + strings.Repeat("a", MaxSubject-len("docs: ")),
	}
	for _, s := range ok {
		if err := Subject(s); err != nil {
			t.Errorf("Subject(%q) = %v, want ok", s, err)
		}
	}

	bad := map[string]string{
		"":                             "empty",
		"add a thing":                  "type",
		"Feat: add a thing":            "type",
		"feature: add a thing":         "type",
		"feat:add a thing":             "type",
		"feat: ":                       "type",
		"feat(): add":                  "type",
		"feat(Api): add":               "type",
		"feat: add a thing.":           "period",
		"fixup! feat: add a thing":     "type",
		"squash! feat: add a thing":    "type",
		"feat: ✨ add sparkle":          "emoji",
		"feat: add :sparkles: support": "emoji",
		"docs: " + strings.Repeat("a", MaxSubject): "long",
	}
	for s, want := range bad {
		err := Subject(s)
		if err == nil {
			t.Errorf("Subject(%q) = nil, want error about %s", s, want)
			continue
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Subject(%q) = %q, want it to mention %q", s, err, want)
		}
	}
}

func TestMessage(t *testing.T) {
	good := "feat: add a thing\n\nBody text, plain.\n\nAssisted-by: claude-code:opus\n"
	if err := Message(good); err != nil {
		t.Errorf("Message(good) = %v", err)
	}
	if err := Message("feat: add a thing\n\nNow with \U0001F680 rockets.\n"); err == nil ||
		!strings.Contains(err.Error(), "emoji") {
		t.Errorf("emoji in body: got %v, want emoji error", err)
	}
	if err := Message("feat: add a thing\nsecond line\n"); err == nil ||
		!strings.Contains(err.Error(), "blank line") {
		t.Errorf("no blank line after subject: got %v", err)
	}
	// Non-emoji symbols and other scripts are fine.
	if err := Message("docs: arrows -> and →, café, © 2026\n"); err != nil {
		t.Errorf("plain unicode: %v", err)
	}
}

func TestStrip(t *testing.T) {
	got := Strip("\n\nfeat: add\r\n\nBody.\n# Please enter a message\n#\tmore\n")
	if want := "feat: add\n\nBody.\n"; got != want {
		t.Errorf("Strip = %q, want %q", got, want)
	}
}
