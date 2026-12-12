package lane

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
func InstallHooks(ctx context.Context, worktree string, o HookOpts) error {
	if !o.Enabled {
		return nil
	}
	orig, err := Git(ctx, worktree, "rev-parse", "--path-format=absolute", "--git-path", "hooks")
	if err != nil {
		return err
	}
	dir := filepath.Join(worktree, Dir, "hooks")
	if filepath.Clean(orig) == dir {
		return nil // already installed
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	bots := filepath.Join(worktree, Dir, "bots.txt")
	if err := os.WriteFile(bots, []byte("# authors whose commits get the trailer (attribution.bots)\n"+strings.Join(o.Bots, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "stamp"), commitMsgScript, 0o755); err != nil {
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
	fmt.Fprintf(&w, "%s \"$@\" || exit\n", shq(filepath.Join(dir, "stamp")))
	fmt.Fprintf(&w, "if [ -x %[1]s ]; then exec %[1]s \"$@\"; fi\nexit 0\n", shq(filepath.Join(orig, "commit-msg")))
	if err := os.WriteFile(filepath.Join(dir, "commit-msg"), []byte(w.String()), 0o755); err != nil {
		return err
	}
	// Pass the project's other hooks through.
	ents, _ := os.ReadDir(orig)
	sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
	for _, e := range ents {
		n := e.Name()
		if n == "commit-msg" || strings.HasSuffix(n, ".sample") || e.IsDir() {
			continue
		}
		if st, err := os.Stat(filepath.Join(orig, n)); err != nil || st.Mode()&0o111 == 0 {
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

// shq quotes s for a POSIX shell.
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
