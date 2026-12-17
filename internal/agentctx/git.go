package agentctx

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// FileBlob identifies one tracked entry in a git tree by its object SHA and file mode.
type FileBlob struct {
	SHA  string `json:"sha"`
	Mode string `json:"mode"`
}

// ReadLocalTree reads every blob/submodule entry at commit ref in repoDir via `git ls-tree -r -z`.
func ReadLocalTree(ctx context.Context, repoDir, ref string) (map[string]FileBlob, error) {
	cmd := exec.CommandContext(ctx, "git", "ls-tree", "-r", "-z", ref)
	cmd.Dir = repoDir
	cmd.Env = cleanGitEnv(os.Environ())
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git ls-tree %s: %s", ref, msg)
	}
	return parseLsTreeZ(out.Bytes())
}

// ResolveLocalCommit resolves ref to a full 40-char commit SHA in repoDir.
func ResolveLocalCommit(ctx context.Context, repoDir, ref string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--verify", ref+"^{commit}")
	cmd.Dir = repoDir
	cmd.Env = cleanGitEnv(os.Environ())
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git rev-parse %s: %s", ref, msg)
	}
	return strings.TrimSpace(out.String()), nil
}

func parseLsTreeZ(raw []byte) (map[string]FileBlob, error) {
	files := map[string]FileBlob{}
	for _, rec := range bytes.Split(raw, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		meta, pathBytes, ok := bytes.Cut(rec, []byte{'\t'})
		if !ok {
			return nil, fmt.Errorf("malformed git ls-tree record %q", string(rec))
		}
		fields := strings.Fields(string(meta))
		if len(fields) != 3 {
			return nil, fmt.Errorf("malformed git ls-tree metadata %q", string(meta))
		}
		mode, typ, sha := fields[0], fields[1], fields[2]
		if typ == "tree" {
			continue
		}
		files[string(pathBytes)] = FileBlob{SHA: sha, Mode: mode}
	}
	return files, nil
}

func cleanGitEnv(env []string) []string {
	drop := map[string]bool{
		"GIT_DIR": true, "GIT_WORK_TREE": true, "GIT_INDEX_FILE": true,
		"GIT_COMMON_DIR": true, "GIT_OBJECT_DIRECTORY": true, "GIT_PREFIX": true, "GIT_NAMESPACE": true,
	}
	var out []string
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		if !drop[k] {
			out = append(out, e)
		}
	}
	return out
}
