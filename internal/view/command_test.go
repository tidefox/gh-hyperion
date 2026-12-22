package view

import (
	"slices"
	"testing"
)

func TestParseCommand(t *testing.T) {
	const verify = "go vet ./... && go test ./..."
	for _, c := range []struct {
		line     string
		work     string
		commits  bool
		verifies bool
		parts    []string
	}{
		{"cd /w && grep -rn 'func List' internal | head -5", WorkRead, false, false, []string{"grep -rn _ internal", "head -5"}},
		{"go vet ./... && go test ./... 2>&1 | tail", WorkTest, false, true, []string{"go vet ./...", "go test ./...", "tail"}},
		{"go test ./widgets", WorkTest, false, false, []string{"go test ./widgets"}},
		{`git add -A && git commit -m "fix: a; b"`, WorkRun, true, false, []string{"git add -A", "git commit -m _"}},
	} {
		got := ParseCommand(c.line)
		if got.Work != c.work || got.Commits != c.commits || got.Verifies(verify) != c.verifies || !slices.Equal(got.Parts, c.parts) {
			t.Errorf("%q: %+v, verifies %v", c.line, got, got.Verifies(verify))
		}
	}
}
