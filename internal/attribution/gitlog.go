package attribution

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
)

// With -z, git ends each record with NUL, which a commit message cannot hold. Hash, name
// and email cannot hold a newline, so they take the first three lines; the rest is the message.
const logFormat = "%H%n%an%n%ae%n%B"

// Log reads the non-merge commits in base..head from the git repository in dir.
func Log(dir, base, head string) ([]Commit, error) {
	return logRevs(dir, base+".."+head)
}

// Unpushed reads the non-merge commits of head that no ref of the named remote holds, as far
// as the repository in dir knows: what a push of head would add.
func Unpushed(dir, head, remote string) ([]Commit, error) {
	return logRevs(dir, head, "--not", "--remotes="+remote)
}

func logRevs(dir string, revs ...string) ([]Commit, error) {
	args := append([]string{"log", "-z", "--no-merges", "--format=" + logFormat}, revs...)
	cmd := exec.Command("git", clonedir.Args(dir, append(args, "--")...)...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git log %s: %v: %s", strings.Join(revs, " "), err, strings.TrimSpace(stderr.String()))
	}
	var commits []Commit
	for _, rec := range strings.Split(string(out), "\x00") {
		if rec == "" {
			continue
		}
		f := strings.SplitN(rec, "\n", 4)
		if len(f) != 4 {
			return nil, fmt.Errorf("git log: unexpected record %q", rec)
		}
		commits = append(commits, Commit{SHA: f[0], AuthorName: f[1], AuthorEmail: f[2], Message: f[3]})
	}
	return commits, nil
}
