package agentctx

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"
)

// CodeownersPaths are the locations GitHub searches for CODEOWNERS, in order of precedence.
var CodeownersPaths = []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"}

// Owner is a single GitHub user or organization team named in CODEOWNERS.
type Owner struct {
	Login string // direct user login (without leading '@')
	Org   string // organization login when Team is non-empty
	Team  string // team slug (without '@org/')
}

// IsTeam reports whether this owner is an organization team (@org/team).
func (o Owner) IsTeam() bool { return o.Org != "" && o.Team != "" }

type codeownersRule struct {
	patSegs   []string
	dirOnly   bool
	dirPrefix bool
	owners    []Owner
}

// Codeowners is a parsed GitHub CODEOWNERS file at a specific commit.
type Codeowners struct {
	Present bool
	BlobSHA string
	rules   []codeownersRule
}

// GitBlobSHA computes the Git blob object SHA-1 for data.
func GitBlobSHA(data []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// ParseCodeowners parses GitHub CODEOWNERS content into rules and computes its Git blob SHA.
func ParseCodeowners(data []byte) *Codeowners {
	co := &Codeowners{
		Present: true,
		BlobSHA: GitBlobSHA(data),
	}
	clean := bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	for _, line := range strings.Split(string(clean), "\n") {
		line = strings.TrimRight(line, "\r")
		line = strings.TrimLeft(line, " \t")
		if line == "" || line[0] == '#' || line[0] == '!' {
			continue
		}
		pat, rest := splitCodeownersPattern(line)
		if pat == "" {
			continue
		}
		var owners []Owner
		for _, tok := range strings.Fields(rest) {
			if strings.HasPrefix(tok, "#") {
				break
			}
			if ow, ok := parseOwnerToken(tok); ok {
				owners = append(owners, ow)
			}
		}
		if r, ok := compileCodeownersRule(pat, owners); ok {
			co.rules = append(co.rules, r)
		}
	}
	return co
}

func parseOwnerToken(tok string) (Owner, bool) {
	if !strings.HasPrefix(tok, "@") {
		// Email owners cannot be matched to a GitHub login directly.
		return Owner{}, false
	}
	body := tok[1:]
	if body == "" {
		return Owner{}, false
	}
	if org, team, ok := strings.Cut(body, "/"); ok {
		if org == "" || team == "" || strings.Contains(team, "/") {
			return Owner{}, false
		}
		return Owner{Org: org, Team: team}, true
	}
	return Owner{Login: body}, true
}

// HasOwners reports whether CODEOWNERS defines at least one rule with an owner.
func (c *Codeowners) HasOwners() bool {
	if c == nil || !c.Present {
		return false
	}
	for _, r := range c.rules {
		if len(r.owners) > 0 {
			return true
		}
	}
	return false
}

// OwnersFor returns the owners from the last matching rule for relPath (GitHub precedence).
// A matching rule with no owners clears earlier owners and returns nil.
func (c *Codeowners) OwnersFor(relPath string) []Owner {
	if c == nil || !c.Present || len(c.rules) == 0 {
		return nil
	}
	p := strings.TrimPrefix(strings.TrimPrefix(relPath, "./"), "/")
	if p == "" {
		return nil
	}
	segs := strings.Split(p, "/")
	var owners []Owner
	for _, r := range c.rules {
		if r.matches(segs) {
			owners = r.owners
		}
	}
	return owners
}

func splitCodeownersPattern(line string) (pat, rest string) {
	escaped := false
	for i := 0; i < len(line); i++ {
		if escaped {
			escaped = false
			continue
		}
		switch line[i] {
		case '\\':
			escaped = true
		case ' ', '\t':
			return line[:i], line[i:]
		}
	}
	return line, ""
}

func compileCodeownersRule(pat string, owners []Owner) (codeownersRule, bool) {
	dirOnly := false
	if endsWithUnescapedSlash(pat) {
		dirOnly = true
		pat = pat[:len(pat)-1]
	}
	if pat == "" {
		return codeownersRule{}, false
	}
	anchored := strings.Contains(pat, "/")
	pat = strings.TrimPrefix(pat, "/")
	if pat == "" {
		return codeownersRule{}, false
	}
	var segs []string
	for _, s := range strings.Split(pat, "/") {
		if s != "" {
			segs = append(segs, s)
		}
	}
	if len(segs) == 0 {
		return codeownersRule{}, false
	}
	if !anchored {
		segs = append([]string{"**"}, segs...)
	}
	last := segs[len(segs)-1]
	dirPrefix := !dirOnly && !hasUnescapedWildcard(last)
	return codeownersRule{patSegs: segs, dirOnly: dirOnly, dirPrefix: dirPrefix, owners: owners}, true
}

func endsWithUnescapedSlash(s string) bool {
	if !strings.HasSuffix(s, "/") {
		return false
	}
	bs := 0
	for i := len(s) - 2; i >= 0 && s[i] == '\\'; i-- {
		bs++
	}
	return bs%2 == 0
}

func hasUnescapedWildcard(s string) bool {
	escaped := false
	for i := 0; i < len(s); i++ {
		if escaped {
			escaped = false
			continue
		}
		switch s[i] {
		case '\\':
			escaped = true
		case '*', '?':
			return true
		}
	}
	return false
}

func (r codeownersRule) matches(segs []string) bool {
	if r.dirOnly {
		for k := 1; k < len(segs); k++ {
			if matchCodeownersSegments(r.patSegs, segs[:k]) {
				return true
			}
		}
		return false
	}
	if r.dirPrefix {
		for k := 1; k <= len(segs); k++ {
			if matchCodeownersSegments(r.patSegs, segs[:k]) {
				return true
			}
		}
		return false
	}
	return matchCodeownersSegments(r.patSegs, segs)
}

func matchCodeownersSegments(pat, segs []string) bool {
	m, n := len(pat), len(segs)
	dp := make([][]bool, m+1)
	for i := range dp {
		dp[i] = make([]bool, n+1)
	}
	dp[0][0] = true
	for i := 0; i < m; i++ {
		if pat[i] == "**" {
			trailing := i == m-1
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
			if dp[i][j] && matchCodeownersSeg(pat[i], segs[j]) {
				dp[i+1][j+1] = true
			}
		}
	}
	return dp[m][n]
}

type coSegTok struct {
	kind byte // 0=literal, '*', '?'
	r    rune
}

func matchCodeownersSeg(pat, seg string) bool {
	var toks []coSegTok
	for i := 0; i < len(pat); {
		r, w := utf8.DecodeRuneInString(pat[i:])
		i += w
		switch r {
		case '\\':
			if i < len(pat) {
				nr, nw := utf8.DecodeRuneInString(pat[i:])
				i += nw
				toks = append(toks, coSegTok{r: nr})
			} else {
				toks = append(toks, coSegTok{r: r})
			}
		case '*':
			toks = append(toks, coSegTok{kind: '*'})
		case '?':
			toks = append(toks, coSegTok{kind: '?'})
		default:
			toks = append(toks, coSegTok{r: r})
		}
	}
	rs := []rune(seg)
	m, n := len(toks), len(rs)
	dp := make([][]bool, m+1)
	for i := range dp {
		dp[i] = make([]bool, n+1)
	}
	dp[0][0] = true
	for i := 0; i < m; i++ {
		switch toks[i].kind {
		case '*':
			for j := 0; j <= n; j++ {
				if dp[i][j] {
					for k := j; k <= n; k++ {
						dp[i+1][k] = true
					}
					break
				}
			}
		case '?':
			for j := 0; j < n; j++ {
				if dp[i][j] {
					dp[i+1][j+1] = true
				}
			}
		default:
			for j := 0; j < n; j++ {
				if dp[i][j] && toks[i].r == rs[j] {
					dp[i+1][j+1] = true
				}
			}
		}
	}
	return dp[m][n]
}
