package tui

import (
	"regexp"
	"strings"
)

// What a model writes, as the conversations draw it.

var (
	mdHeading = regexp.MustCompile(`^#{1,6}\s+(.*)$`)
	mdBullet  = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)$`)
	mdSpan    = regexp.MustCompile("`([^`]+)`|\\*\\*([^*]+)\\*\\*")
)

// markdown styles the markdown a model writes most: headings, bullets, fenced and inline code
// and bold, on the background, in lines of at most w cells. The rest is shown as written.
func markdown(t Theme, text string, w int) []string {
	var out []string
	code := false
	spans := func(s string) string {
		return mdSpan.ReplaceAllStringFunc(s, func(m string) string {
			if m[0] == '`' {
				return t.Key.Render(strings.Trim(m, "`"))
			}
			return t.Group.Render(strings.Trim(m, "*"))
		})
	}
	for _, l := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(strings.TrimSpace(l), "```"):
			code = !code
		case code:
			out = append(out, "    "+t.Muted.Render(l))
		case mdHeading.MatchString(l):
			out = append(out, t.Title.Render(mdHeading.FindStringSubmatch(l)[1]))
		case mdBullet.MatchString(l):
			g := mdBullet.FindStringSubmatch(l)
			out = append(out, g[1]+"- "+spans(g[2]))
		default:
			out = append(out, spans(l))
		}
	}
	var lines []string
	for _, l := range out {
		lines = append(lines, wrapText(l, w)...)
	}
	return lines
}
