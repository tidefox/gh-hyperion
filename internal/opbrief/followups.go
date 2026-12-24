package opbrief

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// maxFollowUps bounds what one lane may suggest.
const maxFollowUps = 10

// FollowUp is work a finished lane saw and left alone, from the Follow-ups section of its pull
// request summary. A model wrote the text: it is a suggestion, and data.
type FollowUp struct {
	ID   string    `json:"id"`   // stays the same while the text does
	Item string    `json:"item"` // the item whose lane wrote it
	PR   int       `json:"pr,omitempty"`
	URL  string    `json:"url,omitempty"`
	Text string    `json:"text"` // one line of markdown
	Time time.Time `json:"time"` // when its lane pushed the summary, UTC
}

// FollowUps lists the suggestions of the project's closed lanes that the operator has neither
// added nor dropped, newest lane first. A lane still running may yet do the work or reword it.
func FollowUps(jr *journal.Journal, project string) ([]FollowUp, error) {
	items, err := jr.Items(project)
	if err != nil {
		return nil, err
	}
	var lanes [][]FollowUp
	for _, item := range items {
		entries, err := jr.Read(project, item)
		if err != nil {
			return nil, err
		}
		if f := itemFollowUps(item, entries); len(f) > 0 {
			lanes = append(lanes, f)
		}
	}
	out := []FollowUp{}
	for len(lanes) > 0 {
		newest := 0
		for i := range lanes {
			if lanes[i][0].Time.After(lanes[newest][0].Time) {
				newest = i
			}
		}
		out = append(out, lanes[newest]...)
		lanes = append(lanes[:newest], lanes[newest+1:]...)
	}
	return out, nil
}

func itemFollowUps(item string, entries []journal.Entry) []FollowUp {
	var open, offered []FollowUp // of the running lane, and of the lanes that closed
	answered := map[string]bool{}
	for _, e := range entries {
		switch e.Kind {
		case lanerec.KindClaim:
			open = nil
		case lanerec.KindPush:
			summary, _ := e.Fields["summary"].(string)
			if summary == "" {
				continue
			}
			open = nil
			url, _ := e.Fields["url"].(string)
			pr, _ := e.Fields["pr"].(float64)
			for _, text := range parseFollowUps(summary) {
				sum := sha256.Sum256([]byte(item + "\n" + text))
				open = append(open, FollowUp{ID: hex.EncodeToString(sum[:4]), Item: item, PR: int(pr), URL: url, Text: text, Time: e.Time.UTC()})
			}
		case lanerec.KindClose:
			offered, open = append(open, offered...), nil
		case lanerec.KindFollowUp:
			id, _ := e.Fields["id"].(string)
			answered[id] = true
		}
	}
	var out []FollowUp
	for _, f := range offered {
		if !answered[f.ID] {
			answered[f.ID] = true // two runs that said the same say it once
			out = append(out, f)
		}
	}
	return out
}

var (
	followHeading = regexp.MustCompile(`(?i)^#{1,6}[ \t]+follow[- ]?ups?[ \t:#]*$`)
	anyHeading    = regexp.MustCompile(`^#{1,6}[ \t]`)
	listItem      = regexp.MustCompile(`^ ?(?:[-*+]|\d{1,2}[.)])[ \t]+(.*)$`)
	nothing       = regexp.MustCompile(`(?i)^(?:none|nothing|n/a)\b[^a-z]*$`)
)

// parseFollowUps returns the list entries under a summary's Follow-ups heading, each as one
// line. A line under an entry that starts no entry of its own goes on with it.
func parseFollowUps(summary string) []string {
	var out []string
	in, item := false, false
	for _, line := range strings.Split(summary, "\n") {
		switch m := listItem.FindStringSubmatch(line); {
		case anyHeading.MatchString(line):
			in, item = followHeading.MatchString(strings.TrimSpace(line)), false
		case !in:
		case strings.TrimSpace(line) == "":
			item = false
		case m != nil:
			out, item = append(out, m[1]), true
		case item:
			out[len(out)-1] += " " + line
		}
	}
	kept := out[:0]
	for _, s := range out {
		if s = strings.Join(strings.Fields(s), " "); s != "" && !nothing.MatchString(s) && len(kept) < maxFollowUps {
			kept = append(kept, s)
		}
	}
	return kept
}
