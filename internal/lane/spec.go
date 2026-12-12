// Package lane holds what a lane is made of: the claim's deterministic pick, the worktree
// and its files, the brief, and the harness launch (docs/plan.md, "Workflow of one item").
//
// Everything that decides is plain code over plain data, so a table test can state it. The
// commands in cmd/gh-hyperion only wire it to the board, git and the journal.
package lane

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/tidefox/gh-hyperion/internal/commitmsg"
)

// FenceInfo is the info string of a fenced block in an item's body that Hyperion reads.
const FenceInfo = "hyperion"

// Spec is what the item's body says about the work, in a fenced block whose info string is
// "hyperion" and whose content is TOML (docs/adapter.md, "The item's hyperion block"):
//
//	```hyperion
//	type      = "feat"
//	paths     = ["internal/export/", "docs/export.md"]
//	labels    = ["risk:high"]
//	done_when = "acme export prints a CSV"
//	```
//
// Every key is optional, and a body with no block is a Spec with no keys.
type Spec struct {
	Type     string   `toml:"type" json:"type,omitempty"`           // commit type, and so branch type
	Paths    []string `toml:"paths" json:"paths,omitempty"`         // predicted paths, repository-relative
	Labels   []string `toml:"labels" json:"labels,omitempty"`       // labels a draft will carry; gates read them
	DoneWhen string   `toml:"done_when" json:"done_when,omitempty"` // the check that says the work is done
}

const (
	maxPaths    = 200
	maxLabels   = 50
	maxDoneWhen = 1000
)

var (
	openFence = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})[ \t]*([^`\\s]*)[^`]*$")
	// glob characters would promise a match this code does not make
	globChars = regexp.MustCompile(`[*?\[\]{}\\]`)
)

// ParseSpec reads the hyperion block from an item body. found is false when there is none.
// A second block, an unterminated one, an unknown key or a bad value is an error: a claim
// that cannot read the item's block refuses it rather than guess.
func ParseSpec(body string) (s Spec, found bool, err error) {
	var blocks []string
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		m := openFence.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		fence, info := m[1], m[2]
		closer := regexp.MustCompile("^ {0,3}" + regexp.QuoteMeta(fence[:1]) + "{" + fmt.Sprint(len(fence)) + ",}[ \t]*$")
		j := i + 1
		for ; j < len(lines) && !closer.MatchString(lines[j]); j++ {
		}
		if info == FenceInfo {
			if j == len(lines) {
				return Spec{}, false, errors.New("the hyperion block is never closed")
			}
			blocks = append(blocks, strings.Join(lines[i+1:j], "\n"))
		}
		i = j // fenced code of any other kind is skipped whole
	}
	switch len(blocks) {
	case 0:
		return Spec{}, false, nil
	case 1:
	default:
		return Spec{}, true, fmt.Errorf("the body has %d hyperion blocks; it may have one", len(blocks))
	}
	md, err := toml.Decode(blocks[0], &s)
	if err != nil {
		return Spec{}, true, fmt.Errorf("hyperion block: %w", err)
	}
	if u := md.Undecoded(); len(u) > 0 {
		return Spec{}, true, fmt.Errorf("hyperion block: unknown key %s", u[0])
	}
	if err := s.validate(); err != nil {
		return Spec{}, true, fmt.Errorf("hyperion block: %w", err)
	}
	return s, true, nil
}

func (s *Spec) validate() error {
	if s.Type != "" {
		ok := false
		for _, t := range commitmsg.Types {
			ok = ok || t == s.Type
		}
		if !ok {
			return fmt.Errorf("type %q must be one of %s", s.Type, strings.Join(commitmsg.Types, ", "))
		}
	}
	if len(s.Paths) > maxPaths {
		return fmt.Errorf("paths has %d entries, at most %d", len(s.Paths), maxPaths)
	}
	for i, p := range s.Paths {
		c, err := cleanPath(p)
		if err != nil {
			return fmt.Errorf("paths[%d]: %w", i, err)
		}
		s.Paths[i] = c
	}
	if len(s.Labels) > maxLabels {
		return fmt.Errorf("labels has %d entries, at most %d", len(s.Labels), maxLabels)
	}
	for i, l := range s.Labels {
		if strings.TrimSpace(l) == "" || strings.ContainsAny(l, ",\n\r") {
			return fmt.Errorf("labels[%d]: %q must be a label: not empty, no comma, no newline", i, l)
		}
	}
	if len(s.DoneWhen) > maxDoneWhen {
		return fmt.Errorf("done_when is %d bytes, at most %d", len(s.DoneWhen), maxDoneWhen)
	}
	return nil
}

// cleanPath checks a predicted path and returns it as a clean, slash-separated path with no
// trailing slash. "." is the whole repository.
func cleanPath(p string) (string, error) {
	switch {
	case strings.TrimSpace(p) == "":
		return "", errors.New("is empty")
	case strings.ContainsAny(p, "\x00\n\r") || globChars.MatchString(p):
		return "", fmt.Errorf("%q is not a plain path: no globs, backslashes or control characters", p)
	case strings.HasPrefix(p, "/"):
		return "", fmt.Errorf("%q must be relative to the repository root", p)
	}
	c := path.Clean(p)
	if c == ".." || strings.HasPrefix(c, "../") {
		return "", fmt.Errorf("%q leaves the repository", p)
	}
	return c, nil
}

// Overlap reports whether two sets of predicted paths could touch the same file. A path
// stands for itself and everything below it, so "internal/x" and "internal/x/y.go" overlap
// and "internal/x" and "internal/xy" do not; "." overlaps everything. A set with no paths is
// unknown, not empty: it overlaps everything, so an item nobody has shaped never runs beside
// another lane.
func Overlap(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	for _, x := range a {
		for _, y := range b {
			if x == "." || y == "." || x == y || strings.HasPrefix(x, y+"/") || strings.HasPrefix(y, x+"/") {
				return true
			}
		}
	}
	return false
}
