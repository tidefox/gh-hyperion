package push

// The deny list: words that must never be pushed. It is read on the host, and the branch is
// checked in its stage, so no hook, config, attribute or script of the lane decides what is
// seen. No error or message here holds a word of the list.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/home"
)

// DenyList holds the words. A nil list is a project that does not ask for the check, and
// holds nothing.
type DenyList struct{ words [][]byte }

// LoadDenyList reads the list of h, found as scripts/scrub.sh finds it: HYPERION_DENY, else
// deny.txt in Hyperion's home, else in the old config directory. It is for a project that
// asks for the check, so a list that is missing, cannot be read or holds no word is an error.
func LoadDenyList(h home.Host) (*DenyList, error) {
	path := h.Getenv("HYPERION_DENY")
	if path == "" {
		p, err := h.ConfigFile("deny.txt")
		if err != nil {
			return nil, fmt.Errorf("the deny list cannot be found: %w", err)
		}
		if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("there is no deny list at %s (one word per line, # for comments)", p)
		}
		path = p
	}
	// A relative one would be read from the checkout being pushed.
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("HYPERION_DENY must be an absolute path, not %q", path)
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("the deny list cannot be read: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("the deny list cannot be read: %s is not a regular file", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("the deny list cannot be read: %w", err)
	}
	d := &DenyList{}
	for _, line := range bytes.Split(b, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if t := bytes.TrimSpace(line); len(t) == 0 || t[0] == '#' {
			continue
		}
		d.words = append(d.words, bytes.ToLower(line))
	}
	if len(d.words) == 0 {
		return nil, fmt.Errorf("the deny list %s is empty", path)
	}
	return d, nil
}

// Holds reports whether text holds a word of the list, whatever its case.
func (d *DenyList) Holds(text string) bool {
	if d == nil {
		return false
	}
	low := bytes.ToLower([]byte(text))
	return slices.ContainsFunc(d.words, func(w []byte) bool { return bytes.Contains(low, w) })
}

// DeniedError is a push refused for a word of the deny list. Where says where each hit is,
// never what it is.
type DeniedError struct{ Where []string }

// maxDenied bounds the places an error names.
const maxDenied = 10

func (e *DeniedError) Error() string {
	where := e.Where
	more := ""
	if len(where) > maxDenied {
		where, more = where[:maxDenied], fmt.Sprintf("\n  and %d more", len(e.Where)-maxDenied)
	}
	return "refusing to push, so nothing was pushed: a word of the host's deny list is in:\n  " +
		strings.Join(where, "\n  ") + more + "\nrewrite the commits or the text so that none holds it"
}

// CheckDenied refuses, with a *DeniedError, a staged branch whose commits over branch base on
// url hold a word of d in a message, an author, a committer, a path they add or a line they
// add. Each commit is read by itself, so a word one adds and a later one removes is found: it
// would be pushed. base is read from url and not from the lane's refs, which the lane writes.
func (s *Stage) CheckDenied(ctx context.Context, d *DenyList, url, header, base string) error {
	if d == nil {
		return nil
	}
	clean := Env(os.Environ(), [2]string{"core.quotePath", "false"})
	authed := Env(os.Environ(), auth(header))
	ref := "refs/heads/" + base
	at, err := git(ctx, s.dir, authed, "ls-remote", "--heads", url, ref)
	if err != nil {
		return err
	}
	revs := []string{"rev-list", "refs/heads/" + s.branch}
	if at != "" {
		if _, err := git(ctx, s.dir, authed, "fetch", "--quiet", "--no-tags", url, "+"+ref+":refs/hyp/base"); err != nil {
			return err
		}
		revs = append(revs, "^refs/hyp/base")
	}
	commits, err := git(ctx, s.dir, clean, revs...)
	if err != nil {
		return err
	}
	var where []string
	for _, sha := range strings.Fields(commits) {
		hits, err := s.deniedIn(ctx, d, clean, sha)
		if err != nil {
			return err
		}
		where = append(where, hits...)
	}
	if len(where) > 0 {
		return &DeniedError{Where: where}
	}
	return nil
}

// deniedIn is where commit sha holds a word of d.
func (s *Stage) deniedIn(ctx context.Context, d *DenyList, env []string, sha string) ([]string, error) {
	name := "commit " + sha[:min(len(sha), 12)]
	var where []string
	object, err := git(ctx, s.dir, env, "cat-file", "commit", sha)
	if err != nil {
		return nil, err
	}
	// The whole object, so that no header is missed, without the object names in it: a word
	// of hex digits would be found in them.
	headers, message, _ := strings.Cut(object, "\n\n")
	for _, line := range strings.Split(headers, "\n") {
		if !strings.HasPrefix(line, "tree ") && !strings.HasPrefix(line, "parent ") && d.Holds(line) {
			where = append(where, name+": its author, committer or another header")
			break
		}
	}
	if d.Holds(message) {
		where = append(where, name+": its message")
	}

	// -c shows of a merge only what differs from every parent: what the merge itself wrote,
	// not what it brought in from a commit that is checked, or is in base.
	diff := []string{"diff-tree", "--root", "--no-commit-id", "-r", "-c", "--no-renames"}
	paths, err := git(ctx, s.dir, env, append(slices.Clone(diff), "-z", "--name-only", "--diff-filter=A", sha)...)
	if err != nil {
		return nil, err
	}
	for _, p := range strings.Split(paths, "\x00") {
		if d.Holds(p) {
			where = append(where, name+": the name of a file it adds")
		}
	}
	// --text, or a file with one NUL byte in it would show no lines.
	patch, err := git(ctx, s.dir, env, append(slices.Clone(diff), "-p", "-U0", "--text", "--no-ext-diff", "--no-textconv", sha)...)
	if err != nil {
		return nil, err
	}
	var path string
	parents, seen := 0, false // parents is 0 in a file's header, before its first hunk
	for _, line := range strings.Split(patch, "\n") {
		switch {
		case strings.HasPrefix(line, "diff "):
			path, parents, seen = "", 0, false
		case strings.HasPrefix(line, "@@"):
			parents = len(line) - len(strings.TrimLeft(line, "@")) - 1
		case parents == 0:
			if p, ok := strings.CutPrefix(line, "+++ "); ok {
				path = patchPath(p)
			}
		case !seen && len(line) >= parents && line[:parents] == strings.Repeat("+", parents) && d.Holds(line[parents:]):
			seen = true
			if path == "" || d.Holds(path) {
				where = append(where, name+": a line it adds")
			} else {
				where = append(where, name+": a line it adds to "+strconv.Quote(path))
			}
		}
	}
	return where, nil
}

// patchPath is the path a "+++ " line of a patch names, or "" when it cannot be told.
func patchPath(s string) string {
	s = strings.TrimSuffix(s, "\t") // git ends a name that holds a space with a tab
	if strings.HasPrefix(s, `"`) {
		u, err := strconv.Unquote(s)
		if err != nil {
			return ""
		}
		s = u
	}
	p, _ := strings.CutPrefix(s, "b/")
	return p
}
