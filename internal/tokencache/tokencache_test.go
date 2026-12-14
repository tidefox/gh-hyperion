package tokencache

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const tok = "ghs_cached_not_real"

var t0 = time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)

func newCache(t *testing.T) (*Cache, *time.Time) {
	t.Helper()
	now := t0
	return &Cache{Dir: filepath.Join(t.TempDir(), "tokens"), Now: func() time.Time { return now }}, &now
}

func TestPutGetServesUntilTheMargin(t *testing.T) {
	c, now := newCache(t)
	key := Key("1", "https://api.github.com", "acme/widgets", map[string]string{"contents": "write"})
	if _, ok := c.Get(key); ok {
		t.Fatal("hit on an empty cache")
	}
	if err := c.Put(key, tok, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, ok := c.Get(key); !ok || got != tok {
		t.Fatalf("Get = %q, %v", got, ok)
	}
	*now = t0.Add(49 * time.Minute)
	if _, ok := c.Get(key); !ok {
		t.Fatal("miss at 49 minutes of a one-hour token")
	}
	*now = t0.Add(51 * time.Minute)
	if _, ok := c.Get(key); ok {
		t.Fatal("served a token with less than the margin left")
	}
	if entries, _ := os.ReadDir(c.Dir); len(entries) != 0 {
		t.Fatalf("the expired entry is still on disk: %v", entries)
	}
}

func TestKeyTellsApartRepositoriesPermissionsAndApps(t *testing.T) {
	a := Key("1", "api", "acme/widgets", map[string]string{"contents": "write", "metadata": "read"})
	for name, other := range map[string]string{
		"repository":  Key("1", "api", "acme/other", map[string]string{"contents": "write", "metadata": "read"}),
		"permissions": Key("1", "api", "acme/widgets", map[string]string{"contents": "read", "metadata": "read"}),
		"app":         Key("2", "api", "acme/widgets", map[string]string{"contents": "write", "metadata": "read"}),
		"api":         Key("1", "http://127.0.0.1", "acme/widgets", map[string]string{"contents": "write", "metadata": "read"}),
	} {
		if a == other {
			t.Errorf("a different %s has the same key", name)
		}
	}
	if a != Key("1", "api", "acme/widgets", map[string]string{"metadata": "read", "contents": "write"}) {
		t.Error("the key depends on map order")
	}
}

func TestFilesArePrivate(t *testing.T) {
	c, _ := newCache(t)
	if err := c.Put("k", tok, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	di, err := os.Stat(c.Dir)
	if err != nil || di.Mode().Perm() != 0o700 {
		t.Fatalf("directory %v, %v", di.Mode(), err)
	}
	entries, _ := os.ReadDir(c.Dir)
	if len(entries) != 1 {
		t.Fatalf("want one file, got %v", entries)
	}
	if fi, _ := entries[0].Info(); fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", fi.Mode())
	}
}

func TestAWideDirectoryIsTightened(t *testing.T) {
	c, _ := newCache(t)
	os.MkdirAll(c.Dir, 0o755)
	os.Chmod(c.Dir, 0o755)
	if err := c.Put("k", tok, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if di, _ := os.Stat(c.Dir); di.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode %v", di.Mode())
	}
}

func TestAReadableFileIsNotServed(t *testing.T) {
	c, _ := newCache(t)
	if err := c.Put("k", tok, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	p := c.path("k")
	os.Chmod(p, 0o644)
	if _, ok := c.Get("k"); ok {
		t.Fatal("served a token from a file others can read")
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("the readable file was left in place")
	}
}

func TestACorruptFileIsAMiss(t *testing.T) {
	c, _ := newCache(t)
	os.MkdirAll(c.Dir, 0o700)
	os.WriteFile(c.path("k"), []byte("not json"), 0o600)
	if _, ok := c.Get("k"); ok {
		t.Fatal("served a corrupt entry")
	}
}

func TestSomethingNotWorthKeepingIsNotKept(t *testing.T) {
	c, _ := newCache(t)
	for name, exp := range map[string]time.Time{"no expiry": {}, "past": t0.Add(-time.Hour), "inside the margin": t0.Add(5 * time.Minute)} {
		if err := c.Put("k", tok, exp); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := os.Stat(c.Dir); err == nil {
			if entries, _ := os.ReadDir(c.Dir); len(entries) != 0 {
				t.Fatalf("%s: kept %v", name, entries)
			}
		}
	}
}

func TestDelete(t *testing.T) {
	c, _ := newCache(t)
	if err := c.Delete("never put"); err != nil {
		t.Fatalf("deleting a missing entry: %v", err)
	}
	c.Put("k", tok, t0.Add(time.Hour))
	if err := c.Delete("k"); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Get("k"); ok {
		t.Fatal("hit after delete")
	}
}

func TestPutReplacesAndLeavesNoTemporaries(t *testing.T) {
	c, _ := newCache(t)
	c.Put("k", "ghs_first", t0.Add(time.Hour))
	c.Put("k", "ghs_second", t0.Add(time.Hour))
	if got, _ := c.Get("k"); got != "ghs_second" {
		t.Fatalf("got %q", got)
	}
	entries, _ := os.ReadDir(c.Dir)
	if len(entries) != 1 {
		t.Fatalf("want one file, got %v", entries)
	}
}

func TestDefaultPrefersTheRuntimeDirectory(t *testing.T) {
	rt := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", rt)
	c, err := Default()
	if err != nil || c.Dir != filepath.Join(rt, "hyperion-tokens") {
		t.Fatalf("Default = %+v, %v", c, err)
	}
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(rt, "missing"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(rt, "cache"))
	c, err = Default()
	if err != nil || !strings.HasPrefix(c.Dir, filepath.Join(rt, "cache")) {
		t.Fatalf("Default without a runtime directory = %+v, %v", c, err)
	}
}
