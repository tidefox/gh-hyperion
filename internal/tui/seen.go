package tui

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"time"
)

// What the operator has opened, so a lane that finished or asked since says new. It is a
// display choice (ADR 0027, rule 1): a file under the host's config directory that no decision
// reads. Losing it only makes old news new again.

type seenStore struct {
	path string // "" keeps it in memory only
	at   map[string]time.Time
}

// SeenFile is the name of that file for a project, in Options.ConfigDir.
func SeenFile(project string) string { return "ui-seen-" + project + ".json" }

// openSeen reads what was seen of the project. A missing or damaged file is an empty one.
func openSeen(dir, project string) seenStore {
	s := seenStore{at: map[string]time.Time{}}
	// The project's name becomes part of a file's.
	if dir != "" && project != "" && filepath.Base(project) == project {
		s.path = filepath.Join(dir, SeenFile(project))
		maps.Copy(s.at, readSeen(s.path))
	}
	return s
}

func readSeen(path string) map[string]time.Time {
	var at map[string]time.Time
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &at) != nil {
		return nil
	}
	return at
}

// mark records that the item was opened at t. It reads the file again first, so that two UIs
// do not drop each other's marks, and replaces it whole.
func (s *seenStore) mark(item string, t time.Time) error {
	if s.at == nil {
		s.at = map[string]time.Time{}
	}
	s.at[item] = t.UTC()
	if s.path == "" {
		return nil
	}
	for k, v := range readSeen(s.path) {
		if v.After(s.at[k]) {
			s.at[k] = v
		}
	}
	b, err := json.Marshal(s.at)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".ui-seen-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // gone already once renamed
	_, err = tmp.Write(b)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}
