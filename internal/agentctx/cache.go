package agentctx

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// CacheFileName is the filename of the agent-context provenance cache inside a project's
// state directory ($XDG_STATE_HOME/hyperion/<project>/agentctx-cache.json).
const CacheFileName = "agentctx-cache.json"

// CacheVersion is incremented when cache semantics change so stale entries are ignored.
const CacheVersion = 1

// Cache stores verified default-branch heads and per-commit provenance verdicts in the
// project's state directory.
type Cache struct {
	Version int                                     `json:"version"`
	Heads   map[string]HeadCache                    `json:"heads,omitempty"`   // "owner/repo@defaultBranch" -> head state
	Commits map[string]map[string]ProvenanceVerdict `json:"commits,omitempty"` // commitSHA -> relPath -> verdict
}

// HeadCache records the last verified default branch head SHA, effective extra globs, and
// every matched agent-context file's blob SHA and mode.
type HeadCache struct {
	HeadSHA     string              `json:"head_sha"`
	Fingerprint string              `json:"fingerprint"`
	Extra       []string            `json:"extra,omitempty"`
	Files       map[string]FileBlob `json:"files,omitempty"`
}

// ProvenanceVerdict records how one file's commit satisfied ADR 0017 ruling 5, along with
// the Git blob SHA of the base CODEOWNERS it was judged against.
type ProvenanceVerdict struct {
	Trusted           bool   `json:"trusted"`
	Method            string `json:"method"` // "reviewed" or "owner_signed"
	CodeownersBlobSHA string `json:"codeowners_blob_sha,omitempty"`
	PRNumber          int    `json:"pr_number,omitempty"`
	Approver          string `json:"approver,omitempty"`
	Signer            string `json:"signer,omitempty"`
}

func newCache() *Cache {
	return &Cache{
		Version: CacheVersion,
		Heads:   map[string]HeadCache{},
		Commits: map[string]map[string]ProvenanceVerdict{},
	}
}

// LoadCache reads a Cache from path. Missing, corrupt, or older-version files return an
// empty Cache (fail-safe: never trust corrupt cache data).
func LoadCache(path string) *Cache {
	if path == "" {
		return newCache()
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return newCache()
		}
		return newCache()
	}
	var c Cache
	if err := json.Unmarshal(b, &c); err != nil || c.Version != CacheVersion {
		return newCache()
	}
	if c.Heads == nil {
		c.Heads = map[string]HeadCache{}
	}
	if c.Commits == nil {
		c.Commits = map[string]map[string]ProvenanceVerdict{}
	}
	return &c
}

// SaveCache writes c atomically to path with mode 0600.
func SaveCache(path string, c *Cache) error {
	if path == "" || c == nil {
		return nil
	}
	c.Version = CacheVersion
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(dir, ".agentctx-cache-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (c *Cache) getCommit(sha, relPath string) (ProvenanceVerdict, bool) {
	byPath, ok := c.Commits[sha]
	if !ok {
		return ProvenanceVerdict{}, false
	}
	v, ok := byPath[relPath]
	return v, ok
}

func (c *Cache) setCommit(sha, relPath string, v ProvenanceVerdict) {
	if !v.Trusted {
		return
	}
	if c.Commits[sha] == nil {
		c.Commits[sha] = map[string]ProvenanceVerdict{}
	}
	c.Commits[sha][relPath] = v
}
