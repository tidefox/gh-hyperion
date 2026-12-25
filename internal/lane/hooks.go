package lane

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
)

// commitMsgScript is scripts/commit-msg, the hook that stamps the attribution trailer; a
// test keeps the two in step.
//
//go:embed commit-msg
var commitMsgScript []byte

// HookOpts is the project's attribution policy, as the hooks need it.
type HookOpts struct {
	Enabled       bool     // adapter attribution.enabled; false installs nothing
	Trailer       string   // attribution.trailer
	Bots          []string // attribution.bots: author emails whose commits are stamped
	HumanCoauthor string   // attribution.human_coauthor: "Name <email>", or ""
	Hyp           string   // path of this binary, which the hook runs for the commit-message check; "" skips it
}

// InstallHooks gives a lane's worktree its own commit-msg hook, which refuses a message that
// fails the form check (so a lane learns of a long subject when it commits, not at push),
// stamps the trailer from HYPERION_HARNESS and HYPERION_MODEL (set when the harness starts)
// and then runs the project's own commit-msg hook, if it has one. The check at push stays
// the one that holds.
//
// Hooks belong to the whole repository, so the lane's hook cannot go in the shared hooks
// directory without changing every other worktree. It goes in .hyperion/hooks, and the
// worktree's own config points core.hooksPath there (extensions.worktreeConfig, which git
// reads per worktree). That hides the project's other hooks, so each of them is passed
// through by a one-line script. A project with attribution turned off keeps its hooks as
// they are.
//
// A lane clone has hooks of its own, and a sandbox does not show the main checkout's: the
// project's hooks are copied into the clone, and the lane's commit-msg hook goes there too,
// where a sandbox shows it read only.
func InstallHooks(ctx context.Context, worktree string, o HookOpts) error {
	source, clone := clonedir.Source(worktree)
	if !o.Enabled && !clone {
		return nil
	}
	from := worktree
	if clone {
		from = source
	}
	orig, err := Git(ctx, from, "rev-parse", "--path-format=absolute", "--git-path", "hooks")
	if err != nil {
		return err
	}
	dir := filepath.Join(worktree, Dir, HooksDir)
	bots := filepath.Join(worktree, Dir, FileBots)
	own := filepath.Join(orig, "commit-msg") // the project's commit-msg hook, which the lane's runs last
	if clone {
		dir = filepath.Join(worktree, ".git", "hooks")
		bots = filepath.Join(dir, "hyperion-bots.txt")
		own = filepath.Join(dir, "commit-msg.project")
	}
	if filepath.Clean(orig) == dir {
		return nil // already installed
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if clone {
		if err := copyHooks(orig, dir, o.Enabled); err != nil {
			return err
		}
		if !o.Enabled {
			return nil
		}
	}
	if err := os.WriteFile(bots, []byte("# authors whose commits get the trailer (attribution.bots)\n"+strings.Join(o.Bots, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, HookStamp), commitMsgScript, 0o755); err != nil {
		return err
	}
	var w strings.Builder
	w.WriteString("#!/bin/sh\n# Written by hyp claim. Stamps the attribution trailer, then runs the project's own hook.\n")
	fmt.Fprintf(&w, "HYPERION_BOTS_FILE=${HYPERION_BOTS_FILE:-%s}\nexport HYPERION_BOTS_FILE\n", shq(bots))
	fmt.Fprintf(&w, "HYPERION_TRAILER=${HYPERION_TRAILER:-%s}\nexport HYPERION_TRAILER\n", shq(o.Trailer))
	if o.HumanCoauthor != "" {
		fmt.Fprintf(&w, "HYPERION_HUMAN_COAUTHOR=${HYPERION_HUMAN_COAUTHOR:-%s}\nexport HYPERION_HUMAN_COAUTHOR\n", shq(o.HumanCoauthor))
	}
	if o.Hyp != "" {
		fmt.Fprintf(&w, "HYPERION_HYP=${HYPERION_HYP:-%s}\nexport HYPERION_HYP\n", shq(o.Hyp))
	}
	fmt.Fprintf(&w, "%s \"$@\" || exit\n", shq(filepath.Join(dir, HookStamp)))
	fmt.Fprintf(&w, "if [ -x %[1]s ]; then exec %[1]s \"$@\"; fi\nexit 0\n", shq(own))
	if err := os.WriteFile(filepath.Join(dir, "commit-msg"), []byte(w.String()), 0o755); err != nil {
		return err
	}
	if clone {
		return nil
	}
	// Pass the project's other hooks through.
	for _, n := range projectHooks(orig) {
		if n == "commit-msg" {
			continue
		}
		pass := fmt.Sprintf("#!/bin/sh\n# Written by hyp claim: the project's own %s hook.\nexec %s \"$@\"\n", n, shq(filepath.Join(orig, n)))
		if err := os.WriteFile(filepath.Join(dir, n), []byte(pass), 0o755); err != nil {
			return err
		}
	}
	if _, err := Git(ctx, worktree, "config", "extensions.worktreeConfig", "true"); err != nil {
		return err
	}
	_, err = Git(ctx, worktree, "config", "--worktree", "core.hooksPath", dir)
	return err
}

// projectHooks names the executable git hooks in dir, sorted.
func projectHooks(dir string) []string {
	ents, _ := os.ReadDir(dir)
	var names []string
	for _, e := range ents {
		n := e.Name()
		if !gitHooks[n] || e.IsDir() {
			continue
		}
		if st, err := os.Stat(filepath.Join(dir, n)); err != nil || !st.Mode().IsRegular() || st.Mode()&0o111 == 0 {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// copyHooks copies the project's hooks in orig, following links, into a lane clone's hooks
// directory dir. With chained, commit-msg is put aside for the lane's own hook to run.
func copyHooks(orig, dir string, chained bool) error {
	for _, n := range projectHooks(orig) {
		b, err := os.ReadFile(filepath.Join(orig, n))
		if err != nil {
			return err
		}
		if n == "commit-msg" && chained {
			n = "commit-msg.project"
		}
		if err := os.WriteFile(filepath.Join(dir, n), b, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// shq quotes s for a POSIX shell.
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
