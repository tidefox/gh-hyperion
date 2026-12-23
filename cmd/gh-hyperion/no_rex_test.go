package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Rex is removed (docs/adr/0035-remove-rex-now.md). A Go program runs it only by naming it in a
// string: the program of exec.Command, the first word of an argv, or a shell command line.
var runsRex = regexp.MustCompile("(^|[\\s;&|(/\"'`=])rex($|[\\s\"'`;&|)])")

// rexStrings says where a Go source names the rex command in a string.
func rexStrings(fset *token.FileSet, f *ast.File) []string {
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		if s, err := strconv.Unquote(lit.Value); err == nil && runsRex.MatchString(s) {
			out = append(out, fset.Position(lit.Pos()).String()+": "+lit.Value)
		}
		return true
	})
	return out
}

func TestNoGoCodeRunsRex(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	files := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != root && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		// This file names what it looks for.
		if d.IsDir() || !strings.HasSuffix(path, ".go") || d.Name() == "no_rex_test.go" {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		files++
		for _, at := range rexStrings(fset, f) {
			t.Errorf("Rex is removed (ADR 0035), and this names the command: %s", at)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 100 {
		t.Fatalf("looked at %d Go files only: the walk does not cover the repository", files)
	}
}

func TestTheRexCheckSeesEachWayOfRunningIt(t *testing.T) {
	src := `package x

var (
	_ = exec.Command("rex", "block", "list")
	_ = []string{"/usr/local/bin/rex", "do"}
	_ = exec.Command("sh", "-c", "cd /tmp && rex attach")
	_ = "docs/adr/0034-foreman-and-lanes-without-rex.md"
	_ = "a regex, and T-Rex"
)
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, at := range rexStrings(fset, f) {
		n, err := strconv.Atoi(strings.Split(at, ":")[1])
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, n)
	}
	if want := []int{4, 5, 6}; !slices.Equal(lines, want) {
		t.Fatalf("found lines %v, want %v", lines, want)
	}
}
