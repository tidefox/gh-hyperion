// Package attribution checks that commits made by a bot account say which AI tools
// assisted them, and that no sign-off is written into a bot's commit.
//
// The rules, for a commit range:
//   - A commit authored by a bot carries at least one Trailer line in its trailer block,
//     with a value of the form "<harness>:<model>", optionally followed by more words.
//   - A commit authored by a bot carries no Signed-off-by at all: the agent wrote the
//     message, so any sign-off in it was written by the agent, not certified by a human.
//   - No commit carries a Signed-off-by naming a bot email.
package attribution

import (
	"fmt"
	"regexp"
	"strings"
)

// Commit is the part of a commit the check reads.
type Commit struct {
	SHA         string
	AuthorName  string
	AuthorEmail string
	Message     string
}

// Policy says whose commits need a trailer and which trailer counts.
type Policy struct {
	// BotEmails are the author emails of bot accounts. Matched without case.
	BotEmails []string
	// Trailer is the trailer key a bot commit must carry. Empty means DefaultTrailer.
	Trailer string
	// Coauthors are the emails a bot commit may name in Co-authored-by: the supervising
	// human's. Matched without case. Empty means a bot commit names no co-author.
	Coauthors []string
}

// DefaultTrailer names the assisting tool as "<harness>:<model>".
const DefaultTrailer = "Assisted-by"

const (
	signOff  = "Signed-off-by"
	coAuthor = "Co-authored-by"
)

// Violation is one broken rule on one commit.
type Violation struct {
	SHA    string
	Reason string
}

func (v Violation) String() string { return v.SHA + ": " + v.Reason }

// Trailer is one "Key: value" line of a commit's trailer block.
type Trailer struct {
	Key   string
	Value string
}

var (
	trailerLine = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9-]*):[ \t]*(.*)$`)
	toolValue   = regexp.MustCompile(`^[^\s:]+:[^\s:]+(\s+\S+)*$`)
	emailInText = regexp.MustCompile(`<([^<>\s]+)>`)
	blankLines  = regexp.MustCompile(`\n(?:[ \t]*\n)+`)
)

// Trailers returns the trailer block of msg: its last paragraph, if that is not the
// subject and every line in it is a trailer or a continuation of one.
func Trailers(msg string) []Trailer {
	msg = strings.ReplaceAll(msg, "\r\n", "\n")
	paras := blankLines.Split(strings.TrimSpace(msg), -1)
	if len(paras) < 2 {
		return nil
	}
	var out []Trailer
	for _, line := range strings.Split(paras[len(paras)-1], "\n") {
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(out) > 0 {
			out[len(out)-1].Value += " " + strings.TrimSpace(line)
			continue
		}
		m := trailerLine.FindStringSubmatch(line)
		if m == nil {
			return nil
		}
		out = append(out, Trailer{Key: m[1], Value: strings.TrimSpace(m[2])})
	}
	return out
}

// inEarlierParagraph says whether a line of msg that is not in its last paragraph starts
// with key and a colon: the trailer was written but is not where git reads trailers.
func inEarlierParagraph(msg, key string) bool {
	msg = strings.ReplaceAll(msg, "\r\n", "\n")
	paras := blankLines.Split(strings.TrimSpace(msg), -1)
	for _, para := range paras[1:max(len(paras)-1, 1)] {
		for _, line := range strings.Split(para, "\n") {
			if m := trailerLine.FindStringSubmatch(line); m != nil && strings.EqualFold(m[1], key) && m[2] != "" {
				return true
			}
		}
	}
	return false
}

// EmailOf returns the address in "Name <email>", or s itself, trimmed, when it has no angle
// brackets.
func EmailOf(s string) string {
	if m := emailInText.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return strings.TrimSpace(s)
}

// Check returns every violation in commits, in commit order.
func Check(p Policy, commits []Commit) []Violation {
	key := p.Trailer
	if key == "" {
		key = DefaultTrailer
	}
	bots := map[string]bool{}
	for _, e := range p.BotEmails {
		bots[strings.ToLower(strings.TrimSpace(e))] = true
	}
	humans := map[string]bool{}
	for _, e := range p.Coauthors {
		humans[strings.ToLower(strings.TrimSpace(e))] = true
	}
	var out []Violation
	add := func(c Commit, format string, args ...any) {
		out = append(out, Violation{SHA: c.SHA, Reason: fmt.Sprintf(format, args...)})
	}
	for _, c := range commits {
		byBot := bots[strings.ToLower(c.AuthorEmail)]
		tools, malformed, signedByBot, signed := 0, false, false, false
		var others []string
		for _, t := range Trailers(c.Message) {
			switch {
			case strings.EqualFold(t.Key, key):
				if toolValue.MatchString(t.Value) {
					tools++
				} else {
					malformed = true
				}
			case strings.EqualFold(t.Key, signOff):
				signed = true
				if m := emailInText.FindStringSubmatch(t.Value); m != nil && bots[strings.ToLower(m[1])] {
					signedByBot = true
				}
			case strings.EqualFold(t.Key, coAuthor):
				if m := emailInText.FindStringSubmatch(t.Value); m == nil || !humans[strings.ToLower(m[1])] {
					others = append(others, t.Value)
				}
			}
		}
		switch {
		case byBot && malformed:
			add(c, "malformed %s: want %q", key, key+": <harness>:<model>")
		case byBot && tools == 0 && inEarlierParagraph(c.Message, key):
			add(c, "bot-authored commit has no %s trailer in its last paragraph (it is in an earlier paragraph, where git interpret-trailers does not look: a squash merge put another block after it)", key)
		case byBot && tools == 0:
			add(c, "bot-authored commit has no %s trailer", key)
		}
		if byBot && len(others) > 0 {
			add(c, "%s names someone other than the supervising human: %s (name an AI tool in %s)", coAuthor, strings.Join(others, ", "), key)
		}
		switch {
		case signedByBot:
			add(c, "%s names a bot; only a human signs off", signOff)
		case byBot && signed:
			add(c, "%s on a bot-authored commit; the agent may not sign off", signOff)
		}
	}
	return out
}

// Duplicates returns a warning for each trailer line a commit's trailer block repeats
// identically (key compared without case), in commit order. It is not a violation: the
// commit passes Check, but a rebase-merge keeps the repeat and removing it later takes a
// force push, so it is reported before the push.
func Duplicates(commits []Commit) []Violation {
	var out []Violation
	for _, c := range commits {
		seen := map[string]string{} // identity -> the key as first written
		reported := map[string]bool{}
		for _, t := range Trailers(c.Message) {
			id := strings.ToLower(t.Key) + ": " + t.Value
			switch {
			case seen[id] == "":
				seen[id] = t.Key
			case !reported[id]:
				reported[id] = true
				out = append(out, Violation{SHA: c.SHA, Reason: fmt.Sprintf("trailer written twice: %s: %s", seen[id], t.Value)})
			}
		}
	}
	return out
}
