package main

import (
	"fmt"
	"strings"
)

const (
	squashTitlePRTitle          = "PR_TITLE"
	squashMessageCommitMessages = "COMMIT_MESSAGES"
)

// completeFor reports whether f carries every repository setting doctor needs for method.
// For squash, that includes squash_merge_commit_title and squash_merge_commit_message.
func (f repoFacts) completeFor(method string) bool {
	if !f.complete() {
		return false
	}
	if method == "squash" {
		return f.SquashTitle != nil && f.SquashMessage != nil
	}
	return true
}

// doctorSquashSettings checks, when merge.auto is squash, that the repository's default
// squash commit uses the pull request title (PR_TITLE) and carries the branch's commit
// messages (COMMIT_MESSAGES), so a pull request merged by hand keeps both the conventional
// title and the commits' attribution trailers. A setting GitHub omits is a FAIL.
func doctorSquashSettings(repo, settingsURL string, f repoFacts, line doctorLine) {
	const uiSetting = `Settings → General → Pull Requests → Allow squash merging → Default commit message: choose "Pull request title and commit details"`

	titleRule := repo + " squash commit title is the pull request title"
	switch {
	case f.SquashTitle == nil || strings.TrimSpace(*f.SquashTitle) == "":
		line(false, titleRule,
			"the setting could not be read (squash_merge_commit_title missing from GitHub's answer)\n"+
				uiSetting+" ("+settingsURL+")")
	case *f.SquashTitle != squashTitlePRTitle:
		line(false, fmt.Sprintf("%s (now: %s)", titleRule, *f.SquashTitle),
			uiSetting+" (PR_TITLE + COMMIT_MESSAGES) ("+settingsURL+"), or a squash merge can drop the pull request title")
	default:
		line(true, titleRule+" ("+squashTitlePRTitle+")", "")
	}

	msgRule := repo + " squash commit message carries the commit messages"
	switch {
	case f.SquashMessage == nil || strings.TrimSpace(*f.SquashMessage) == "":
		line(false, msgRule,
			"the setting could not be read (squash_merge_commit_message missing from GitHub's answer)\n"+
				uiSetting+" ("+settingsURL+")")
	case *f.SquashMessage != squashMessageCommitMessages:
		line(false, fmt.Sprintf("%s (now: %s)", msgRule, *f.SquashMessage),
			uiSetting+" (PR_TITLE + COMMIT_MESSAGES) ("+settingsURL+"), or a manual squash merge drops the commits' attribution trailers")
	default:
		line(true, msgRule+" ("+squashMessageCommitMessages+")", "")
	}
}
