package adapter

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestContextExtraDefault(t *testing.T) {
	a, err := Parse([]byte(minimal), "/work/acme-widgets/.hyperion.toml")
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Context.Extra) != 0 || a.Context.Extra == nil {
		t.Fatalf("Context.Extra = %#v, want empty non-nil slice", a.Context.Extra)
	}
}

func TestContextExtraValidAndErrors(t *testing.T) {
	text := minimal + "\n[context]\nextra = [\"docs/agent-rules/**\", \"*.prompt.md\", \"prompts/system.txt\"]\n"
	a, err := Parse([]byte(text), "/work/acme-widgets/.hyperion.toml")
	if err != nil {
		t.Fatalf("valid context.extra rejected: %v", err)
	}
	want := []string{"docs/agent-rules/**", "*.prompt.md", "prompts/system.txt"}
	if !slices.Equal(a.Context.Extra, want) {
		t.Fatalf("Context.Extra = %q, want %q", a.Context.Extra, want)
	}

	bad := []struct {
		name string
		val  string
		key  string
		want string
	}{
		{"empty item", `[""]`, "context.extra[0]", "single-line"},
		{"whitespace item", `["   "]`, "context.extra[0]", "single-line"},
		{"leading space", `[" AGENTS.md"]`, "context.extra[0]", "single-line"},
		{"trailing space", `["AGENTS.md "]`, "context.extra[0]", "single-line"},
		{"multiline", `["a\nb"]`, "context.extra[0]", "single-line"},
		{"negation", `["!AGENTS.md"]`, "context.extra[0]", "leading '!'"},
		{"absolute", `["/etc/rules.md"]`, "context.extra[0]", "relative glob"},
		{"leading backslash", `["\\rules.md"]`, "context.extra[0]", "relative glob"},
		{"parent traversal", `["../rules.md"]`, "context.extra[0]", "relative glob"},
		{"nested parent traversal", `["docs/../rules/**"]`, "context.extra[0]", "relative glob"},
		{"bad glob syntax", `["docs/[unclosed"]`, "context.extra[0]", "invalid glob"},
		{"duplicate", `["docs/**", "docs/**"]`, "context.extra[1]", "duplicate"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			doc := minimal + "\n[context]\nextra = " + tc.val + "\n"
			_, err := Parse([]byte(doc), "/work/acme-widgets/.hyperion.toml")
			var es *Errors
			if !errors.As(err, &es) {
				t.Fatalf("got %v, want *Errors", err)
			}
			found := false
			for _, p := range es.List {
				if p.Key == tc.key && strings.Contains(p.Msg, tc.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("no error for %q containing %q in:\n%v", tc.key, tc.want, err)
			}
		})
	}
}

func TestContextExtraSchemaAgreement(t *testing.T) {
	base := docsExample(t)
	cases := []struct {
		val   any
		valid bool
	}{
		{strs(), true},
		{strs("docs/agent-rules/**", "*.prompt.md"), true},
		{strs(""), false},
		{strs("   "), false},
		{strs(" foo"), false},
		{strs("foo "), false},
		{strs("!AGENTS.md"), false},
		{strs("/AGENTS.md"), false},
		{strs(`\AGENTS.md`), false},
		{strs("a\nb"), false},
		{strs("docs/**", "docs/**"), false},
		{"docs/**", false},
	}
	for _, c := range cases {
		agree(t, "context.extra", edit(base, "context.extra", c.val, false), c.valid)
	}
	agree(t, "context.unknown", edit(base, "context.unknown", strs("x"), false), false)
}
