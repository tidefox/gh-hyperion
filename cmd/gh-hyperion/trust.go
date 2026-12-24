package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/term"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/trust"
)

// trustIn is where the answer is read from; tests replace it.
var trustIn io.Reader = os.Stdin

// trusted says whether the repository of the adapter at adapterPath has had a yes, and asks
// for one on the terminal when it has not (docs/adr/0037-open-as-an-app.md). The caller has
// checked that there is a terminal. On false the command starts nothing and exits 1; the
// reason has been printed.
func trusted(a *adapter.Adapter, adapterPath string, stdout, stderr io.Writer) bool {
	fail := func(err error) bool {
		fmt.Fprintln(stderr, "trust:", err)
		return false
	}
	root := filepath.Dir(adapterPath)
	repo, err := trust.Find(context.Background(), root)
	if err != nil {
		return fail(err)
	}
	dir, err := home.Dir(append(repo.Checkouts, root)...)
	if err != nil {
		return fail(err)
	}
	store := trust.Store{Dir: dir}
	yes, err := store.Trusted(repo)
	if err != nil {
		fmt.Fprintf(stderr, "trust: cannot read the trust file, so this folder counts as not trusted: %v\n", err)
	}
	if yes {
		return true
	}
	writeTrustQuestion(stdout, a, adapterPath, repo)
	yes, err = readYes(trustIn)
	if !yes {
		fmt.Fprintln(stdout, "no")
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(stderr, "trust: not trusted; nothing was saved or started")
		return false
	}
	fmt.Fprintln(stdout, "yes")
	aside, err := store.Add(repo)
	if aside != "" {
		fmt.Fprintf(stderr, "trust: the trust file that could not be read is now %q\n", aside)
	}
	if err != nil {
		return fail(fmt.Errorf("cannot save the yes, so nothing was started: %w", err))
	}
	return true
}

// writeTrustQuestion shows what a yes would let run.
func writeTrustQuestion(w io.Writer, a *adapter.Adapter, adapterPath string, repo trust.Repo) {
	line := func(name, value string) { fmt.Fprintf(w, "  %-11s %s\n", name+":", printable(value)) }
	fmt.Fprint(w, "hyp has not been told to trust this folder.\n\n")
	line("folder", repo.Path)
	if repo.Origin != "" {
		line("remote", repo.Origin)
	}
	if filepath.Dir(adapterPath) != repo.Path {
		line("adapter", adapterPath)
	}
	line("project", a.Project.Name)
	line("board", a.Project.Board)
	fmt.Fprintf(w, "\nCommands in %s, which hyp and its lanes run:\n", adapter.FileName)
	c := a.Commands
	for _, v := range []struct{ name, command string }{
		{"verify", c.Verify}, {"pre_pr", c.PrePR}, {"scan", c.Scan}, {"deliver", c.Deliver}, {"cleanup", c.Cleanup},
	} {
		if v.command != "" {
			line(v.name, v.command)
		}
	}
	for _, allowed := range c.LaneAllow {
		line("lane_allow", allowed)
	}
	fmt.Fprint(w, "\nTrust this repository and go on? [y/N] ")
}

// printable is s with what a terminal would act on, or not show, written as an escape.
func printable(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && n == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case !unicode.IsPrint(r):
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
		default:
			b.WriteRune(r)
		}
		i += n
	}
	return b.String()
}

// readYes reads one key: y is yes; n, Enter, Esc, Ctrl+C, Ctrl+D and the end of the input
// are no; any other key is waited past. A terminal is read raw, so that no Enter is needed
// and Esc and Ctrl+C arrive as keys.
func readYes(in io.Reader) (bool, error) {
	if f, ok := in.(*os.File); ok && term.IsTerminal(f.Fd()) {
		old, err := term.MakeRaw(f.Fd())
		if err != nil {
			return false, fmt.Errorf("cannot read a key: %w", err)
		}
		defer term.Restore(f.Fd(), old)
	}
	key := make([]byte, 1)
	for {
		n, err := in.Read(key)
		if n == 1 {
			switch key[0] {
			case 'y', 'Y':
				return true, nil
			case 'n', 'N', '\r', '\n', 0x1b, 0x03, 0x04:
				return false, nil
			}
		}
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("cannot read a key: %w", err)
		}
	}
}
