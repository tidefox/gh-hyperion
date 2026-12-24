package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/adapter"
)

const initUsage = `  gh-hyperion init [-C dir]
      Writes a starter .hyperion.toml at the root of dir's git repository, the main checkout's
      from a linked worktree, and says which values to fill in (docs/adapter.md). It never
      overwrites: with something already at that path, or outside a git repository, it writes
      nothing and exits 1. It creates no board and no GitHub App.`

// repoRoot is where a repository's adapter goes: the first directory from dir's place in the
// main checkout upward that holds .git, as adapter.Find has it. ok is false outside git.
func repoRoot(dir string) (root string, ok bool, err error) {
	d, err := filepath.Abs(mainCheckoutDir(dir))
	if err != nil {
		return "", false, err
	}
	for {
		_, err := os.Lstat(filepath.Join(d, ".git"))
		if err == nil {
			return d, true, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", false, nil
		}
		d = parent
	}
}

var notInName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// starterName is dir as a project.name: a directory may be called what a project may not.
func starterName(dir string) string {
	name := strings.TrimLeft(notInName.ReplaceAllString(filepath.Base(dir), "-"), "._-")
	if len(name) > 100 {
		name = name[:100]
	}
	if name == "" {
		return "project"
	}
	return name
}

// starterAdapter is the text of a new adapter. It passes hyp adapter check as it is, so what
// must be filled in holds a stand-in: a board that is nobody's and a verify that fails.
func starterAdapter(name string) string {
	return `# Hyperion's adapter for this project. Every key is described in docs/adapter.md of
# gh-hyperion. Check the file with: hyp adapter check

[project]
name = "` + name + `"
# FILL IN FIRST: the GitHub Project that is the board, as "owner/number".
board = "fill-in-the-owner/1"
# The branch a lane starts from.
base = "origin/main"

[commands]
# FILL IN: the command that must pass before a lane's work is done, such as "make test".
# It fails until you do.
verify = "echo 'fill in commands.verify in .hyperion.toml' >&2; exit 1"

[gates]
# Labels of items the foreman never advances by itself.
human = ["needs:human"]
`
}

// writeStarter writes a new adapter in root. Whatever is at its path already, a dangling
// symlink included, is left as it is.
func writeStarter(root string, stdout io.Writer) error {
	path := filepath.Join(root, adapter.FileName)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s already exists; it is left as it is", printable(path))
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(starterAdapter(starterName(root)))
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(path) // it is new, and half a file
		return err
	}
	fmt.Fprintf(stdout, `wrote %s

Fill in, in this order:
  1. project.board    the GitHub Project, as "owner/number"; hyp creates no board here
  2. commands.verify  the command that must pass; the starter's always fails
  3. project.base     if lanes do not start from origin/main

Then: hyp adapter check, commit the file, and run hyp.
`, printable(path))
	return nil
}

func initCmd(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("init", flag.ContinueOnError)
	fl.SetOutput(stderr)
	dir := fl.String("C", ".", "a directory in the repository")
	if err := fl.Parse(args); err != nil || fl.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+initUsage)
		return 2
	}
	root, ok, err := repoRoot(*dir)
	if err == nil && !ok {
		err = fmt.Errorf("%s is not in a git repository; nothing was written", printable(*dir))
	}
	if err == nil {
		err = writeStarter(root, stdout)
	}
	if err != nil {
		fmt.Fprintln(stderr, "init:", err)
		return 1
	}
	return 0
}

// offerStarter is bare hyp on a terminal, in a repository without an adapter: it says so and
// writes one only on a yes.
func offerStarter(root string, stdout, stderr io.Writer) int {
	fmt.Fprintf(stdout, "There is no %s in %s.\n\nWrite a starter file there? [y/N] ", adapter.FileName, printable(root))
	yes, err := readYes(trustIn)
	if !yes {
		fmt.Fprintln(stdout, "no")
		if err != nil {
			fmt.Fprintln(stderr, "hyp:", err)
		} else {
			fmt.Fprintln(stderr, "hyp: nothing was written; hyp init writes it later")
		}
		return 1
	}
	fmt.Fprintln(stdout, "yes")
	if err := writeStarter(root, stdout); err != nil {
		fmt.Fprintln(stderr, "hyp:", err)
		return 1
	}
	return 0
}
