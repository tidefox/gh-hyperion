// Package agentctx verifies that a lane's agent-context files match the reviewed default
// branch on GitHub and have trusted provenance (docs/adr/0017-agent-context-trust.md).
package agentctx

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// builtInGlobs is the built-in set of repository-relative globs for files that coding
// harnesses read as instructions at session start, plus each supported harness's known paths
// (claude, agy). Adapters may add globs through [context] extra, never remove any here.
var builtInGlobs = []string{
	// Hyperion and cross-harness context files.
	".hyperion.toml",
	"**/AGENTS.md",
	"**/AGENTS.override.md",
	".agents/**",
	".mcp.json",

	// Claude Code (claude).
	"**/CLAUDE.md",
	"**/CLAUDE.local.md",
	".claude/**",
	".claude-plugin/**",

	// Antigravity (agy).
	"**/GEMINI.md",
	".gemini/**",
	".antigravity/**",
	".agent/**",
}

// BuiltInGlobs returns a copy of Hyperion's built-in agent-context glob list.
func BuiltInGlobs() []string {
	out := make([]string, len(builtInGlobs))
	copy(out, builtInGlobs)
	return out
}

type compiledGlob struct {
	raw     string
	segs    []string
	dirOnly bool
}

// Matcher reports whether a repository-relative path is an agent-context file.
type Matcher struct {
	globs       []compiledGlob
	fingerprint string
}

// NewMatcher builds a Matcher from the built-in globs plus extra globs from the default
// branch's adapter. Extra globs can only add to the set, never remove or negate any built-in
// glob.
func NewMatcher(extra []string) (*Matcher, error) {
	all := make([]string, 0, len(builtInGlobs)+len(extra))
	all = append(all, builtInGlobs...)
	for _, g := range extra {
		if err := ValidateGlob(g); err != nil {
			return nil, err
		}
		all = append(all, g)
	}
	compiled := make([]compiledGlob, 0, len(all))
	for _, g := range all {
		cg, err := compileGlob(g)
		if err != nil {
			return nil, err
		}
		compiled = append(compiled, cg)
	}
	return &Matcher{
		globs:       compiled,
		fingerprint: fingerprintGlobs(all),
	}, nil
}

// ValidateGlob checks a single repository-relative extra glob.
func ValidateGlob(g string) error {
	if strings.TrimSpace(g) == "" || strings.ContainsAny(g, "\r\n\x00") || strings.TrimSpace(g) != g {
		return fmt.Errorf("agent-context glob %q must be single-line without leading or trailing spaces", g)
	}
	if strings.HasPrefix(g, "!") {
		return fmt.Errorf("agent-context glob %q cannot negate built-in globs", g)
	}
	if filepath.IsAbs(g) || strings.HasPrefix(g, "/") || strings.HasPrefix(g, "\\") {
		return fmt.Errorf("agent-context glob %q must be relative to the repository root", g)
	}
	for _, seg := range strings.Split(filepath.ToSlash(g), "/") {
		if seg == ".." {
			return fmt.Errorf("agent-context glob %q must stay inside the repository root ('..' is not allowed)", g)
		}
	}
	if _, err := compileGlob(g); err != nil {
		return err
	}
	return nil
}

func compileGlob(raw string) (compiledGlob, error) {
	dirOnly := strings.HasSuffix(raw, "/")
	pat := strings.TrimSuffix(raw, "/")
	if pat == "" {
		return compiledGlob{}, fmt.Errorf("agent-context glob %q is empty", raw)
	}
	var segs []string
	for _, s := range strings.Split(pat, "/") {
		if s == "" || s == "." {
			continue
		}
		if s != "**" {
			if _, err := path.Match(s, ""); err != nil {
				return compiledGlob{}, fmt.Errorf("agent-context glob %q: %w", raw, err)
			}
		}
		segs = append(segs, s)
	}
	if len(segs) == 0 {
		return compiledGlob{}, fmt.Errorf("agent-context glob %q is empty", raw)
	}
	if dirOnly {
		segs = append(segs, "**")
	}
	return compiledGlob{raw: raw, segs: segs, dirOnly: dirOnly}, nil
}

func fingerprintGlobs(globs []string) string {
	sorted := make([]string, len(globs))
	copy(sorted, globs)
	sort.Strings(sorted)
	h := sha256.New()
	for _, g := range sorted {
		h.Write([]byte(g))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Fingerprint returns a stable digest of the matcher's effective glob set.
func (m *Matcher) Fingerprint() string { return m.fingerprint }

// Match reports whether relPath (slash-separated, relative to repository root) matches any
// built-in or extra agent-context glob.
func (m *Matcher) Match(relPath string) bool {
	p := strings.TrimPrefix(strings.TrimPrefix(relPath, "./"), "/")
	if p == "" {
		return false
	}
	segs := strings.Split(p, "/")
	for _, g := range m.globs {
		if matchGlobSegments(g.segs, segs) {
			return true
		}
	}
	return false
}

// matchGlobSegments matches path segments against glob segments supporting "**" across zero
// or more directories, except a trailing "/**" requires at least one segment inside the
// directory (matching files under that directory).
func matchGlobSegments(pat, segs []string) bool {
	m, n := len(pat), len(segs)
	dp := make([][]bool, m+1)
	for i := range dp {
		dp[i] = make([]bool, n+1)
	}
	dp[0][0] = true
	for i := 0; i < m; i++ {
		if pat[i] == "**" {
			trailing := i == m-1 && m > 1
			for j := 0; j <= n; j++ {
				if !dp[i][j] {
					continue
				}
				start := j
				if trailing {
					start = j + 1
				}
				for k := start; k <= n; k++ {
					dp[i+1][k] = true
				}
			}
			continue
		}
		for j := 0; j < n; j++ {
			if !dp[i][j] {
				continue
			}
			ok, err := path.Match(pat[i], segs[j])
			if err == nil && ok {
				dp[i+1][j+1] = true
			}
		}
	}
	return dp[m][n]
}
