package tui

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The UI reads the state directory only (ADR 0027, rule 2): it imports neither the board
// client nor the GitHub App, nor anything that talks to a network.
func TestPackageImportsNoGitHubClient(t *testing.T) {
	banned := []string{
		"github.com/tidefox/gh-hyperion/internal/board",
		"github.com/tidefox/gh-hyperion/internal/ghapp",
		"github.com/tidefox/gh-hyperion/internal/push",
		"github.com/tidefox/gh-hyperion/internal/watch",
		"net/http",
	}
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		af, err := parser.ParseFile(fset, f, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range af.Imports {
			p, _ := strconv.Unquote(im.Path.Value)
			for _, b := range banned {
				if p == b {
					t.Errorf("%s imports %s", f, p)
				}
			}
		}
	}
}
