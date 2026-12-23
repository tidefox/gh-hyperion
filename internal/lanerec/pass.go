package lanerec

import "github.com/tidefox/gh-hyperion/internal/journal"

// PassedInClaim returns the entry that shows command has already passed at the commit sha in
// the lane's current claim, so it need not run again. The latest run of exactly that command
// at that commit since the latest claim decides: it must be a pass recorded as not dirty.
// VerdictAt must be pass too, so a later run of another command that did not pass at sha is
// not stepped over. A journal with no claim entry proves nothing.
func PassedInClaim(entries []journal.Entry, sha, command string) (journal.Entry, bool) {
	if command == "" || VerdictAt(entries, sha) != VerdictPass {
		return journal.Entry{}, false
	}
	var latest journal.Entry
	for i := len(entries) - 1; i >= 0; i-- {
		switch e := entries[i]; e.Kind {
		case KindClaim:
			dirty, known := latest.Fields["dirty"].(bool)
			if latest.Kind != KindVerifyPassed || strField(latest.Fields, "state") != VerdictPass || !known || dirty {
				return journal.Entry{}, false
			}
			return latest, true
		case KindVerifyPassed, KindVerifyFailed, KindPrePRFailed:
			// The command is compared whole: one that only resembles another is another.
			if c, _ := e.Fields["command"].(string); latest.Kind == "" && c == command && strField(e.Fields, "sha") == sha {
				latest = e
			}
		}
	}
	return journal.Entry{}, false
}
