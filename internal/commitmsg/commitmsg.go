// Package commitmsg checks the form of a commit message, the same way for humans and agents:
//
//   - The subject is a conventional commit, "<type>(<scope>)!: <summary>", or a revert git
//     wrote itself. fixup! and squash! commits are squashed before review, not merged.
//   - The subject is at most MaxSubject characters and does not end with a period.
//   - A blank line separates the subject from the body.
//   - No emoji anywhere: not as characters, not as :shortcodes: in the subject.
package commitmsg

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// MaxSubject is the longest subject line allowed, in characters.
const MaxSubject = 256

// Types are the conventional-commit types allowed in a subject.
var Types = []string{"feat", "fix", "docs", "test", "refactor", "perf", "build", "ci", "chore", "revert"}

var (
	conventional = regexp.MustCompile(`^(` + strings.Join(Types, "|") + `)(\([a-z0-9][a-z0-9-]*\))?!?: \S`)
	gitRevert    = regexp.MustCompile(`^Revert ".+"$`)
	shortcode    = regexp.MustCompile(`(^|\s):[a-z0-9_+-]+:(\s|$)`)
)

// Subject checks a commit's first line.
func Subject(s string) error {
	switch {
	case strings.TrimSpace(s) == "":
		return errors.New("empty subject")
	case hasEmoji(s) || shortcode.MatchString(s):
		return errors.New("emoji in subject")
	case gitRevert.MatchString(s):
		return nil // git wrote it; it can run past MaxSubject when the reverted subject was long
	case utf8.RuneCountInString(s) > MaxSubject:
		return fmt.Errorf("subject too long: %d characters, at most %d", utf8.RuneCountInString(s), MaxSubject)
	case !conventional.MatchString(s):
		return fmt.Errorf("subject is not \"<type>(<scope>): <summary>\"; type is one of %s", strings.Join(Types, ", "))
	case strings.HasSuffix(s, "."):
		return errors.New("subject ends with a period")
	}
	return nil
}

// Message checks a whole commit message.
func Message(msg string) error {
	msg = strings.ReplaceAll(msg, "\r\n", "\n")
	subject, rest, _ := strings.Cut(msg, "\n")
	if err := Subject(subject); err != nil {
		return err
	}
	if rest != "" && strings.TrimSpace(strings.SplitN(rest, "\n", 2)[0]) != "" {
		return errors.New("no blank line after the subject")
	}
	if hasEmoji(rest) {
		return errors.New("emoji in body")
	}
	return nil
}

// Strip is a message as git will record it from the file an editor leaves: comment lines
// (starting with #) removed, and blank lines before the subject.
func Strip(msg string) string {
	var keep []string
	for _, l := range strings.Split(strings.ReplaceAll(msg, "\r\n", "\n"), "\n") {
		if !strings.HasPrefix(l, "#") {
			keep = append(keep, l)
		}
	}
	return strings.TrimLeft(strings.Join(keep, "\n"), "\n")
}

// hasEmoji reports whether s holds a pictographic emoji or an emoji presentation selector.
// Arrows, math, currency and other plain symbols are not emoji.
func hasEmoji(s string) bool {
	for _, r := range s {
		switch {
		case r >= 0x1F000 && r <= 0x1FAFF, // pictographs, emoticons, transport, flags
			r >= 0x2600 && r <= 0x27BF, // miscellaneous symbols, dingbats
			r == 0xFE0F,                // emoji presentation selector
			r >= 0x2B50 && r <= 0x2B55: // stars and circles
			return true
		}
	}
	return false
}
