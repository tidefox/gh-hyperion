package repo

import (
	"os"
	"strings"
	"testing"
)

func TestDocsNameForemanLog(t *testing.T) {
	for _, f := range []string{"docs/foreman.md", "docs/exit-test.md"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "foreman.log") {
			t.Errorf("%s must name foreman.log", f)
		}
	}
}
