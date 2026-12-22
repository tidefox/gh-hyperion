// Package journal is a lane's append-only record of attempts, wakes, timeouts and session
// ids (docs/plan.md, "Memory"). One JSON object per line, in
// $XDG_STATE_HOME/hyperion/<project>/<item>.jsonl (default ~/.local/state).
//
// The journal only grows: there is no rewrite, no delete and no edit. A retry reads it to
// start informed; the brief is built from it. Entries are facts the code saw, never an
// agent's claim about itself.
package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Entry is one line of a journal.
type Entry struct {
	Time   time.Time      `json:"time"`
	Kind   string         `json:"kind"`
	Fields map[string]any `json:"fields,omitempty"`
}

// Journal is the set of journals under one state directory.
type Journal struct {
	Root string           // the hyperion directory; journals live at Root/<project>/<item>.jsonl
	Now  func() time.Time // the clock; tests replace it
}

// DefaultRoot is $XDG_STATE_HOME/hyperion (when absolute), else ~/.local/state/hyperion.
func DefaultRoot() (string, error) {
	// The XDG specification says to ignore a relative path.
	if d := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "hyperion"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("journal: no state directory: %w", err)
	}
	return filepath.Join(home, ".local", "state", "hyperion"), nil
}

// New returns a Journal under root, or under DefaultRoot when root is empty.
func New(root string) (*Journal, error) {
	if root == "" {
		var err error
		if root, err = DefaultRoot(); err != nil {
			return nil, err
		}
	}
	return &Journal{Root: root, Now: time.Now}, nil
}

var (
	// project and item become path components, so they are checked, not cleaned.
	partPat = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	kindPat = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
)

func (j *Journal) path(project, item string) (string, error) {
	if !partPat.MatchString(project) {
		return "", fmt.Errorf("journal: project %q must be letters, digits, '.', '_' or '-'", project)
	}
	if !partPat.MatchString(item) || strings.HasSuffix(item, ".") {
		return "", fmt.Errorf("journal: item %q must be letters, digits, '.', '_' or '-'", item)
	}
	return filepath.Join(j.Root, project, item+".jsonl"), nil
}

// File returns the path of a file with another extension beside an item's journal (a
// heartbeat, for one), and makes its directory. Only the journal itself is append-only;
// whoever owns the sidecar says how it is written.
func (j *Journal) File(project, item, ext string) (string, error) {
	p, err := j.path(project, item)
	if err != nil {
		return "", err
	}
	if !partPat.MatchString(strings.TrimPrefix(ext, ".")) || ext == ".jsonl" || !strings.HasPrefix(ext, ".") {
		return "", fmt.Errorf("journal: extension %q must be a dot and letters, and not .jsonl", ext)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", fmt.Errorf("journal: %w", err)
	}
	return strings.TrimSuffix(p, ".jsonl") + ext, nil
}

// Append adds one entry, stamped with the journal's clock in UTC, and returns it. The line
// goes out in a single write to a file opened for append, so concurrent writers on one host
// interleave whole lines. The journal and its directories are private to the user.
func (j *Journal) Append(project, item, kind string, fields map[string]any) (Entry, error) {
	p, err := j.path(project, item)
	if err != nil {
		return Entry{}, err
	}
	if !kindPat.MatchString(kind) {
		return Entry{}, fmt.Errorf("journal: kind %q must be lowercase letters, digits, '.', '_' or '-'", kind)
	}
	e := Entry{Time: j.Now().UTC(), Kind: kind, Fields: fields}
	line, err := json.Marshal(e)
	if err != nil {
		return Entry{}, fmt.Errorf("journal: fields of %s entry are not JSON: %w", kind, err)
	}
	line = append(line, '\n')
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return Entry{}, fmt.Errorf("journal: %w", err)
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return Entry{}, fmt.Errorf("journal: %w", err)
	}
	defer f.Close()
	unlock, err := lock(f, true)
	if err != nil {
		return Entry{}, fmt.Errorf("journal: %w", err)
	}
	defer unlock()
	// A torn last line (a crash mid-write) must not get another entry glued to it.
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, st.Size()-1); err != nil {
			return Entry{}, fmt.Errorf("journal: %w", err)
		}
		if last[0] != '\n' {
			return Entry{}, fmt.Errorf("journal: %s does not end in a newline; it was cut mid-entry, and is left as it is for a human to look at", p)
		}
	}
	if _, err := f.Write(line); err != nil {
		return Entry{}, fmt.Errorf("journal: %w", err)
	}
	// Fields come back from Read as JSON values; return the entry as a reader would see it.
	var back Entry
	if err := json.Unmarshal(line, &back); err != nil {
		return Entry{}, err
	}
	return back, f.Close()
}

// Read returns every entry of an item's journal, oldest first. An item that has no journal
// yet has no entries and is not an error. A line that is not an entry is an error naming
// its file and line number: a damaged journal is never read as a shorter one.
func (j *Journal) Read(project, item string) ([]Entry, error) {
	p, err := j.path(project, item)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("journal: %w", err)
	}
	defer f.Close()
	unlock, err := lock(f, false)
	if err != nil {
		return nil, fmt.Errorf("journal: %w", err)
	}
	defer unlock()
	var out []Entry
	r := bufio.NewReader(f)
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var e Entry
			dec := json.NewDecoder(bytes.NewReader(line))
			dec.DisallowUnknownFields()
			if derr := dec.Decode(&e); derr != nil || e.Time.IsZero() || !kindPat.MatchString(e.Kind) {
				if derr == nil {
					derr = errors.New("missing time or kind")
				}
				return nil, fmt.Errorf("journal: %s:%d: not an entry: %w", p, n, derr)
			}
			out = append(out, e)
		}
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("journal: %w", err)
		}
	}
}

// Items lists the items that have a journal under project, sorted. A headless lane's
// <item>.stream.jsonl is its harness's output, not a journal.
func (j *Journal) Items(project string) ([]string, error) {
	if !partPat.MatchString(project) {
		return nil, fmt.Errorf("journal: project %q must be letters, digits, '.', '_' or '-'", project)
	}
	ents, err := os.ReadDir(filepath.Join(j.Root, project))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("journal: %w", err)
	}
	var out []string
	for _, e := range ents {
		if name, ok := strings.CutSuffix(e.Name(), ".jsonl"); ok && !e.IsDir() && !strings.HasSuffix(name, ".stream") {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out, nil
}
