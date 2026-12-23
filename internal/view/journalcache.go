package view

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// journalCache holds each journal's entries as of its size, time and file id, so that a Loader
// reads a journal again only when it has changed.
type journalCache map[string]journalSum

type journalSum struct {
	size    int64
	mod     time.Time
	id      uint64
	entries []journal.Entry
}

func (s journalSum) of(fi fs.FileInfo) bool {
	return s.size == fi.Size() && s.mod.Equal(fi.ModTime()) && s.id == fileID(fi)
}

// cachedJournals is a Journal that reads through a journalCache; a nil cache reads every time.
// The entries it returns are shared between builds: a reader must not change them.
type cachedJournals struct {
	*journal.Journal
	cache journalCache
}

// Read is Journal.Read. A journal that cannot be read is not kept, so it is tried again.
func (c cachedJournals) Read(project, item string) ([]journal.Entry, error) {
	if c.cache == nil {
		return c.Journal.Read(project, item)
	}
	path := filepath.Join(c.Root, project, item+".jsonl")
	// The stat is taken before the read: a journal appended to in between is read again next
	// time, never missed.
	fi, statErr := os.Stat(path)
	if statErr == nil {
		if s, ok := c.cache[path]; ok && s.of(fi) {
			return s.entries, nil
		}
	}
	entries, err := c.Journal.Read(project, item)
	if err != nil || statErr != nil {
		delete(c.cache, path)
		return entries, err
	}
	entries = slices.Clip(entries) // an append by one reader must not reach another
	c.cache[path] = journalSum{size: fi.Size(), mod: fi.ModTime(), id: fileID(fi), entries: entries}
	return entries, nil
}
