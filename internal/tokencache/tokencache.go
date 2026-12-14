// Package tokencache keeps App installation tokens for a short while, so that a process
// that asks for one on every git or gh call (`hyp credential`, `hyp token`) does not mint a
// new one each time. It is the only place a token is written to disk
// (docs/adr/0012-host-app-identity.md): a file per entry, in a private directory, mode 0600,
// replaced whole, never read when it is readable by anyone else, and dropped before the
// token's expiry by a margin. A token is never inspected: not its prefix, not its length.
package tokencache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Margin is how long before a token's expiry the cache stops serving it. GitHub's installation
// tokens last an hour, so a token minted now is served for about fifty minutes, and a caller
// never gets one that expires while its push runs.
const Margin = 10 * time.Minute

// Cache is a directory of cached tokens.
type Cache struct {
	Dir string
	Now func() time.Time // time.Now when nil
}

// Default is the cache of this user: $XDG_RUNTIME_DIR/hyperion-tokens (a tmpfs the system
// empties at logout) when the variable names a directory, else hyperion/tokens under the
// user's cache directory.
func Default() (*Cache, error) {
	if rt := os.Getenv("XDG_RUNTIME_DIR"); rt != "" && filepath.IsAbs(rt) {
		if fi, err := os.Stat(rt); err == nil && fi.IsDir() {
			return &Cache{Dir: filepath.Join(rt, "hyperion-tokens")}, nil
		}
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("token cache: %w", err)
	}
	return &Cache{Dir: filepath.Join(base, "hyperion", "tokens")}, nil
}

func (c *Cache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Key names one entry from the parts that make a token differ: the App, the API it was
// minted against, the repository and the permissions asked for.
func Key(app, api, repo string, perms map[string]string) string {
	var ps []string
	for k, v := range perms {
		ps = append(ps, k+"="+v)
	}
	sort.Strings(ps)
	return strings.Join([]string{app, api, repo, strings.Join(ps, ",")}, "\n")
}

func (c *Cache) path(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(c.Dir, hex.EncodeToString(sum[:])+".json")
}

type entry struct {
	Token   string    `json:"token"`
	Expires time.Time `json:"expires"`
}

// Get returns the cached token for key, if there is one that stays valid for Margin more. A
// file that anyone but its owner can read, that does not parse or that has expired is removed
// and is a miss: a cache that cannot be trusted is not an error, it is empty.
func (c *Cache) Get(key string) (string, bool) {
	p := c.path(key)
	fi, err := os.Lstat(p)
	if err != nil {
		return "", false
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 {
		os.Remove(p)
		return "", false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", false
	}
	var e entry
	if json.Unmarshal(b, &e) != nil || e.Token == "" || !c.now().Add(Margin).Before(e.Expires) {
		os.Remove(p)
		return "", false
	}
	return e.Token, true
}

// Put keeps token until expires (less Margin). A zero or past expiry is not kept: no entry
// is better than one the cache would never serve. The file appears whole or not at all.
func (c *Cache) Put(key, token string, expires time.Time) error {
	if token == "" || !c.now().Add(Margin).Before(expires) {
		return nil
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return fmt.Errorf("token cache: %w", err)
	}
	// MkdirAll leaves an existing directory as it is: make sure it is private.
	if err := os.Chmod(c.Dir, 0o700); err != nil {
		return fmt.Errorf("token cache: %w", err)
	}
	b, err := json.Marshal(entry{Token: token, Expires: expires})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.Dir, ".tmp-*") // created with mode 0600
	if err != nil {
		return fmt.Errorf("token cache: %w", err)
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("token cache: %w", err)
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return fmt.Errorf("token cache: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("token cache: %w", err)
	}
	if err := os.Rename(tmp.Name(), c.path(key)); err != nil {
		return fmt.Errorf("token cache: %w", err)
	}
	return nil
}

// Delete drops the entry for key, such as a token GitHub just refused: the next Get is a
// miss and the caller mints a new one instead of serving the same token again.
func (c *Cache) Delete(key string) error {
	if err := os.Remove(c.path(key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("token cache: %w", err)
	}
	return nil
}
