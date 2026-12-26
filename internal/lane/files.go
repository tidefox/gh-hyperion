package lane

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// The files `hyp claim` writes into a lane's .hyperion directory, named in one place: the
// writers (WriteRecord, WriteBrief, InstallHooks) use these names, and sweep treats exactly
// this set as Hyperion's own when it decides whether a lane's worktree is clean. The harness
// settings are not here: they live in the state directory, not in the worktree.
const (
	// FileGitignore keeps everything in .hyperion out of git, itself included.
	FileGitignore = ".gitignore"
	// FileRecord is the worktree's copy of the lane record, for reading.
	FileRecord = "lane.json"
	// FileBrief is the lane's brief.
	FileBrief = "brief.md"
	// FileBots lists the author emails whose commits the hooks stamp.
	FileBots = "bots.txt"
	// HooksDir holds the hooks the worktree's core.hooksPath points at.
	HooksDir = "hooks"
	// HookStamp is the attribution script the commit-msg hook runs.
	HookStamp = "stamp"
)

// ownFiles are the files directly in .hyperion that claim writes.
var ownFiles = map[string]bool{FileGitignore: true, FileRecord: true, FileBrief: true, FileBots: true}

// gitHooks are the hook names git runs. InstallHooks passes through only the project's hooks
// with these names (another executable in the hooks directory is never run by git), and so
// only these names count as Hyperion's own in HooksDir.
var gitHooks = map[string]bool{
	"applypatch-msg": true, "pre-applypatch": true, "post-applypatch": true,
	"pre-commit": true, "pre-merge-commit": true, "prepare-commit-msg": true,
	"commit-msg": true, "post-commit": true, "pre-rebase": true, "post-checkout": true,
	"post-merge": true, "pre-push": true, "pre-receive": true, "update": true,
	"proc-receive": true, "post-receive": true, "post-update": true,
	"reference-transaction": true, "push-to-checkout": true, "pre-auto-gc": true,
	"post-rewrite": true, "sendemail-validate": true, "fsmonitor-watchman": true,
	"p4-changelist": true, "p4-prepare-changelist": true, "p4-post-changelist": true,
	"p4-pre-submit": true, "post-index-change": true,
}

// StreamExt is a headless lane's stream in the state directory, beside its journal
// (<item>.stream.jsonl): what `claude -p` printed, one turn after another, for viewers. It
// stays after the lane is done, as the journal does, without its partial messages (TrimStream).
const StreamExt = ".stream.jsonl"

// IsOwnFile reports whether rel, a slash-separated path below a worktree's .hyperion
// directory, names a file that `hyp claim` writes there, or the temporary file that a killed
// write of the record left.
func IsOwnFile(rel string) bool {
	rel = filepath.ToSlash(rel)
	if hook, ok := strings.CutPrefix(rel, HooksDir+"/"); ok {
		return hook == HookStamp || gitHooks[hook]
	}
	temp, _ := path.Match(lanerec.TempPattern, rel) // "*" does not cross a "/"
	return temp || ownFiles[rel]
}

// StrayFile looks through worktree's .hyperion directory and returns the first path, relative
// to the worktree, that is not one of Hyperion's own files (see IsOwnFile): another file, a
// symlink, or a directory other than hooks. It is "" when there is none, or no .hyperion.
func StrayFile(worktree string) (string, error) {
	root := filepath.Join(worktree, Dir)
	st, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !st.IsDir() { // a file or a symlink in place of the directory
		return Dir, nil
	}
	var stray string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir() && rel == HooksDir:
			return nil
		case d.Type().IsRegular() && IsOwnFile(rel):
			return nil
		}
		stray = Dir + "/" + rel
		if d.IsDir() {
			stray += "/"
		}
		return fs.SkipAll
	})
	if err != nil {
		return "", fmt.Errorf("read %s: %w", root, err)
	}
	return stray, nil
}
