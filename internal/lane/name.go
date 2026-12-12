package lane

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/commitmsg"
)

// DefaultType is the branch type of an item that names none.
const DefaultType = "feat"

// MaxSlug is the longest slug, in characters.
const MaxSlug = 40

var (
	titlePrefix = regexp.MustCompile(`^(` + strings.Join(commitmsg.Types, "|") + `)(\([^)]*\))?!?:\s*`)
	nonSlug     = regexp.MustCompile(`[^a-z0-9]+`)
)

// Slug turns an item's title into the lowercase, hyphenated part of its branch name, without
// a conventional-commit prefix: "fix(board): Handle 404s" is "handle-404s".
func Slug(title string) string {
	title = strings.ToLower(strings.TrimSpace(title))
	title = titlePrefix.ReplaceAllString(title, "")
	s := strings.Trim(nonSlug.ReplaceAllString(title, "-"), "-")
	if len(s) > MaxSlug {
		s = s[:MaxSlug]
		// cut at a word boundary when there is one past the first third
		if i := strings.LastIndexByte(s, '-'); i > MaxSlug/3 {
			s = s[:i]
		}
		s = strings.Trim(s, "-")
	}
	if s == "" {
		return "item"
	}
	return s
}

// TypeOf is the branch type: the block's type, else the title's conventional-commit type,
// else DefaultType.
func TypeOf(title string, s Spec) string {
	if s.Type != "" {
		return s.Type
	}
	if m := titlePrefix.FindStringSubmatch(strings.ToLower(strings.TrimSpace(title))); m != nil {
		return m[1]
	}
	return DefaultType
}

// Branch is a lane's branch name.
func Branch(typ, slug string) string { return typ + "/" + slug }

// WorktreePath expands the adapter's worktree template for a lane. A relative template is
// relative to root, the directory holding the adapter.
func WorktreePath(root, template, typ, slug string) string {
	p := strings.NewReplacer("{type}", typ, "{slug}", slug).Replace(template)
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	return filepath.Clean(p)
}
