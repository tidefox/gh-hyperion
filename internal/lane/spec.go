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
	"reflect"
	"regexp"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"

	"github.com/tidefox/gh-hyperion/internal/commitmsg"
)

// FenceInfo is the info string of a fenced block in an item's body that Hyperion reads.
const FenceInfo = "hyperion"

// Item classes for the Ready contract and autonomy gates (docs/adr/0014-proof-and-architecture-gates.md).
const (
	ClassRoutine      = "routine"
	ClassArchitecture = "architecture"
)

// Classes lists the valid values of Spec.Class.
var Classes = []string{ClassRoutine, ClassArchitecture}

// Spec is what the item's body says about the work, in a fenced block whose info string is
// "hyperion" and whose content is TOML (docs/adapter.md, "The item's hyperion block"):
//
//	```hyperion
//	type       = "feat"
//	class      = "routine"
//	acceptance = ["export writes one row per widget"]
//	paths      = ["internal/export/", "docs/export.md"]
//	labels     = ["risk:high"]
//	done_when  = "acme export prints a CSV"
//	depends_on = ["PVTI_xxx"]
//	```
//
// Every key is optional, and a body with no block is a Spec with no keys. Entering Ready or
// being claimed requires the Ready contract (CheckReadyContract).
type Spec struct {
	Type       string   `toml:"type,omitempty" json:"type,omitempty"`               // commit type, and so branch type
	Class      string   `toml:"class,omitempty" json:"class,omitempty"`             // routine or architecture
	Acceptance []string `toml:"acceptance,omitempty" json:"acceptance,omitempty"`   // acceptance criteria
	Paths      []string `toml:"paths,omitempty" json:"paths,omitempty"`             // predicted paths, repository-relative
	Labels     []string `toml:"labels,omitempty" json:"labels,omitempty"`           // labels a draft will carry; gates read them
	DoneWhen   string   `toml:"done_when,omitempty" json:"done_when,omitempty"`     // the check that says the work is done
	ModelClass string   `toml:"model_class,omitempty" json:"model_class,omitempty"` // optional proposed model class: small, medium, or large
	// DependsOn names board items, by item ID, that must be Done before this one is claimed.
	DependsOn []string `toml:"depends_on,omitempty" json:"depends_on,omitempty"`
	// ConflictsWith names board items, by item ID, that this one must never run beside,
	// whatever their paths say. The relation holds from either side.
	ConflictsWith []string `toml:"conflicts_with,omitempty" json:"conflicts_with,omitempty"`
	// Ruling holds an open question awaiting an operator's decision (ADR 0020). An item
	// with a non-empty ruling cannot be claimed or promoted to Ready.
	Ruling string `toml:"ruling,omitempty" json:"ruling,omitempty"`
}

// MaxRuling is the byte limit on Spec.Ruling (ADR 0020).
const MaxRuling = 1000

const (
	maxPaths      = 200
	maxLabels     = 50
	maxDoneWhen   = 1000
	maxRefs       = 50
	maxAcceptance = 50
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
	blocks, _, err := findBlocks(body)
	if err != nil {
		return Spec{}, false, err
	}
	switch len(blocks) {
	case 0:
		return Spec{}, false, nil
	case 1:
	default:
		return Spec{}, true, fmt.Errorf("the body has %d hyperion blocks; it may have one", len(blocks))
	}
	md, err := toml.Decode(blocks[0].content, &s)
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

// fenced is one hyperion block in a body: the lines of its fences and its content.
type fenced struct {
	open, close int // indexes of the opening and the closing fence line
	content     string
}

// findBlocks splits a body into lines (CRLF read as LF) and finds its hyperion blocks. Fenced
// code of any other kind is skipped whole. A hyperion block that is never closed is an error.
func findBlocks(body string) ([]fenced, []string, error) {
	var blocks []fenced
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
				return nil, nil, errors.New("the hyperion block is never closed")
			}
			blocks = append(blocks, fenced{open: i, close: j, content: strings.Join(lines[i+1:j], "\n")})
		}
		i = j // fenced code of any other kind is skipped whole
	}
	return blocks, lines, nil
}

// SetSpec returns body with its hyperion block replaced by one that says s, or with such a
// block added at the end if it has none. The rest of the body is kept as it is, apart from
// line endings, which become LF. The result is read back with ParseSpec and must say
// exactly s: a block that would not is an error, and nothing is returned.
func SetSpec(body string, s Spec) (string, error) {
	blocks, lines, err := findBlocks(body)
	if err != nil {
		return "", err
	}
	if len(blocks) > 1 {
		return "", fmt.Errorf("the body has %d hyperion blocks; it may have one", len(blocks))
	}
	if err := s.validate(); err != nil {
		return "", fmt.Errorf("hyperion block: %w", err)
	}
	var enc strings.Builder
	if err := toml.NewEncoder(&enc).Encode(s); err != nil {
		return "", fmt.Errorf("hyperion block: %w", err)
	}
	fresh := []string{"```" + FenceInfo}
	fresh = append(fresh, strings.Split(strings.TrimRight(enc.String(), "\n"), "\n")...)
	fresh = append(fresh, "```")
	if enc.Len() == 0 {
		fresh = []string{"```" + FenceInfo, "```"}
	}
	var out []string
	if len(blocks) == 1 {
		out = append(append(append(out, lines[:blocks[0].open]...), fresh...), lines[blocks[0].close+1:]...)
	} else {
		out = strings.Split(strings.TrimRight(strings.Join(lines, "\n"), "\n"), "\n")
		if strings.TrimSpace(strings.Join(out, "")) != "" {
			out = append(out, "")
		} else {
			out = nil
		}
		out = append(append(out, fresh...), "")
	}
	res := strings.Join(out, "\n")
	back, found, err := ParseSpec(res)
	if err != nil || !found || !reflect.DeepEqual(normalize(back), normalize(s)) {
		return "", fmt.Errorf("hyperion block: the block written does not read back as the one asked for (%v)", err)
	}
	return res, nil
}

// normalize makes nil and empty lists equal, for comparing two specs.
func normalize(s Spec) Spec {
	for _, l := range []*[]string{&s.Acceptance, &s.Paths, &s.Labels, &s.DependsOn, &s.ConflictsWith} {
		if len(*l) == 0 {
			*l = nil
		}
	}
	return s
}

// WithoutSpec returns body with its hyperion block removed, which is the part of an item a
// person wrote; a body that cannot be read is returned as it is.
func WithoutSpec(body string) string {
	blocks, lines, err := findBlocks(body)
	if err != nil || len(blocks) == 0 {
		return body
	}
	var out []string
	last := 0
	for _, b := range blocks {
		out = append(out, lines[last:b.open]...)
		last = b.close + 1
	}
	out = append(out, lines[last:]...)
	return strings.Join(out, "\n")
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
	if s.Class != "" {
		ok := false
		for _, c := range Classes {
			ok = ok || c == s.Class
		}
		if !ok {
			return fmt.Errorf("class %q must be one of %s", s.Class, strings.Join(Classes, ", "))
		}
	}
	if len(s.Acceptance) > maxAcceptance {
		return fmt.Errorf("acceptance has %d entries, at most %d", len(s.Acceptance), maxAcceptance)
	}
	for i, a := range s.Acceptance {
		if strings.TrimSpace(a) == "" {
			return fmt.Errorf("acceptance[%d]: is empty", i)
		}
		if len(a) > maxDoneWhen {
			return fmt.Errorf("acceptance[%d]: is %d bytes, at most %d", i, len(a), maxDoneWhen)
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
	if strings.ContainsRune(s.Ruling, '\x00') {
		return errors.New("ruling must not contain NUL bytes")
	}
	if len(s.Ruling) > MaxRuling {
		return fmt.Errorf("ruling is %d bytes, at most %d", len(s.Ruling), MaxRuling)
	}
	if s.ModelClass != "" {
		canon, ok := IsModelClass(s.ModelClass)
		if !ok {
			return fmt.Errorf("model_class %q must be one of %s", s.ModelClass, strings.Join(ModelClasses, ", "))
		}
		s.ModelClass = canon
	}
	for key, refs := range map[string][]string{"depends_on": s.DependsOn, "conflicts_with": s.ConflictsWith} {
		if len(refs) > maxRefs {
			return fmt.Errorf("%s has %d entries, at most %d", key, len(refs), maxRefs)
		}
		for i, r := range refs {
			if r == "" || len(r) > 200 || strings.ContainsFunc(r, unicode.IsSpace) || strings.ContainsAny(r, "\x00\"`") {
				return fmt.Errorf("%s[%d]: %q must be a board item ID", key, i, r)
			}
		}
	}
	return nil
}

// ReadyContractMissing returns the Ready contract fields missing from s and size
// (docs/plan.md, "The Ready contract"): acceptance, paths, done_when, size and class.
// An empty slice means the item satisfies the contract.
func ReadyContractMissing(s Spec, size string) []string {
	var missing []string
	hasAcceptance := false
	for _, a := range s.Acceptance {
		if strings.TrimSpace(a) != "" {
			hasAcceptance = true
			break
		}
	}
	if !hasAcceptance {
		missing = append(missing, "acceptance")
	}
	hasPath := false
	for _, p := range s.Paths {
		if strings.TrimSpace(p) != "" {
			hasPath = true
			break
		}
	}
	if !hasPath {
		missing = append(missing, "paths")
	}
	if strings.TrimSpace(s.DoneWhen) == "" {
		missing = append(missing, "done_when")
	}
	if strings.TrimSpace(size) == "" {
		missing = append(missing, "size")
	}
	if s.Class != ClassRoutine && s.Class != ClassArchitecture {
		missing = append(missing, "class")
	}
	return missing
}

// CheckReadyContract checks that s and size satisfy the Ready contract and returns an error
// naming every missing field, or nil when all hold.
func CheckReadyContract(s Spec, size string) error {
	missing := ReadyContractMissing(s, size)
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("Ready contract missing: %s", strings.Join(missing, ", "))
}

// CleanPath checks a predicted path by the rules a claim reads it by, and returns it as a
// clean, slash-separated path with no trailing slash; "." is the whole repository. Anything
// that proposes paths (the planner) checks them here.
func CleanPath(p string) (string, error) { return cleanPath(p) }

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
