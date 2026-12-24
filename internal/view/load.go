package view

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
)

// DefaultPoll is how often a Loader looks for a change when Watch is given no interval.
const DefaultPoll = time.Second

// A Loader keeps a View current: it rebuilds only when a file the View is built from has
// changed. It watches by looking, with no dependency and no kernel hook, so it behaves the
// same over ssh, on a network home and inside a pane. One look is a directory listing and a
// stat per file, not a read of any of them.
//
// A Loader holds the last View and the fingerprint it was built from, in memory only
// (ADR 0027, rule 1): kill it and nothing is lost.
type Loader struct {
	Options Options

	mu   sync.Mutex // held for a whole Reload: the caches below are plain maps
	fp   string
	last View
	have bool

	streams  streamCache
	journals journalCache
}

// NewLoader returns a Loader for the options.
func NewLoader(o Options) *Loader { return &Loader{Options: o} }

// Reload returns the current View. changed is false, and the View is the last one, when no
// file the View is built from differs from what the last build saw; the first call always
// builds. A build that fails leaves the last View in place and is returned as the error, so
// the next call tries again.
//
// The View's Built time, and so its snapshot age, is the time of the build that made it: a
// viewer that wants ages to tick on screen counts from Snapshot.Taken itself.
//
// Calls at the same time wait for each other.
func (l *Loader) Reload() (v View, changed bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Fingerprint before building: a file that changes while the build reads it is seen as
	// changed by the next Reload and read again, never lost.
	fp, err := Fingerprint(l.Options.Root, l.Options.Project)
	if err != nil {
		return l.last, false, err
	}
	if l.have && fp == l.fp {
		return l.last, false, nil
	}
	if l.streams == nil {
		l.streams, l.journals = streamCache{}, journalCache{}
	}
	nv, err := buildView(l.Options, l.streams, l.journals)
	if err != nil {
		return l.last, false, err
	}
	l.fp, l.last, l.have = fp, nv, true
	return nv, true, nil
}

// Watch sends the View to out when it is built for the first time and after each change to
// the state directory, looking every interval (DefaultPoll when zero), until ctx is done.
// A send waits for the receiver; a change that arrives meanwhile is folded into the next
// View. A build that fails is sent to errs when it is not nil, and dropped otherwise.
func (l *Loader) Watch(ctx context.Context, interval time.Duration, out chan<- View, errs chan<- error) {
	if interval <= 0 {
		interval = DefaultPoll
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		v, changed, err := l.Reload()
		switch {
		case err != nil && errs != nil:
			select {
			case errs <- err:
			case <-ctx.Done():
				return
			}
		case changed:
			select {
			case out <- v:
			case <-ctx.Done():
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Fingerprint summarises every file a View of the project is built from: the project's
// directory (journals, lane records, heartbeats, snapshot, operator brief, pause and halt)
// and the host's usage snapshots beside it. It is the name, size, modification time and
// inode number of each, so it changes when a file is added, removed, appended to or replaced
// by rename, even within the clock's resolution by one of the same size, and it reads no
// file. The usage files of other projects' pools are included: a pool is host-wide. It also
// takes in whether the foreman's run lock is held: a foreman that dies changes no file.
func Fingerprint(root, project string) (string, error) {
	jr, err := journal.New(root)
	if err != nil {
		return "", err
	}
	if _, err := jr.Items(project); err != nil { // checks the project's name
		return "", err
	}
	var lines []string
	add := func(dir, prefix string, keep func(string) bool) error {
		ents, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, e := range ents {
			if e.IsDir() || !keep(e.Name()) {
				continue
			}
			fi, err := e.Info()
			if errors.Is(err, fs.ErrNotExist) {
				continue // removed since the listing
			}
			if err != nil {
				return err
			}
			lines = append(lines, fmt.Sprintf("%s%s|%d|%d|%d", prefix, e.Name(), fi.Size(), fi.ModTime().UnixNano(), fileID(fi)))
		}
		return nil
	}
	if err := add(filepath.Join(jr.Root, project), project+"/", func(n string) bool {
		// A writer's temporary file (.snapshot-123) comes and goes before its rename; it is
		// not state and must not make a View.
		return !strings.HasPrefix(n, ".")
	}); err != nil {
		return "", fmt.Errorf("view: %w", err)
	}
	if err := add(jr.Root, "", func(n string) bool {
		return strings.HasPrefix(n, "usage-") && strings.HasSuffix(n, ".json")
	}); err != nil {
		return "", fmt.Errorf("view: %w", err)
	}
	// A lock that cannot be read is named by the build, in Problems.
	if _, held, err := foreman.ReadRun(jr, project); err == nil && held {
		lines = append(lines, "foreman run lock held")
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return fmt.Sprintf("%x", sum), nil
}
