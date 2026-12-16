package attribution

import (
	"strings"
	"testing"
)

func TestDuplicates(t *testing.T) {
	tool := "Assisted-by: claude-code:claude-opus-5-5"
	human := "Co-authored-by: Dana <dana@example.com>"
	cases := []struct {
		name string
		msg  string
		want []string // substrings, one per warning
	}{
		{"none", "feat: x\n\n" + tool + "\n" + human + "\n", nil},
		{"adjacent repeat", "feat: x\n\n" + tool + "\n" + tool + "\n", []string{"Assisted-by"}},
		{"repeat with a line between", "feat: x\n\n" + human + "\n" + tool + "\n" + human + "\n", []string{"Co-authored-by"}},
		{"key without case", "feat: x\n\n" + human + "\nco-authored-by: Dana <dana@example.com>\n", []string{"Co-authored-by"}},
		{"two tools differ", "feat: x\n\n" + tool + "\nAssisted-by: agy:gemini-4-neon-high\n", nil},
		{"two repeats", "feat: x\n\n" + tool + "\n" + tool + "\n" + human + "\n" + human + "\n", []string{"Assisted-by", "Co-authored-by"}},
		{"repeat in the body is not a trailer", "feat: x\n\n" + tool + "\n" + tool + "\n\nMore.\n", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Duplicates([]Commit{{SHA: "abc", AuthorEmail: bot, Message: c.msg}})
			if len(got) != len(c.want) {
				t.Fatalf("got %+v, want %d warnings", got, len(c.want))
			}
			for i, w := range c.want {
				if got[i].SHA != "abc" || !strings.Contains(got[i].Reason, w) {
					t.Errorf("warning %d: %+v, want %q", i, got[i], w)
				}
			}
		})
	}
}
