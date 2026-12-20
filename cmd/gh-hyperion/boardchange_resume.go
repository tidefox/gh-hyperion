package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/tidefox/gh-hyperion/internal/changes"
)

// resumeVersion is the form of a resume file.
const resumeVersion = 1

// resumeFile is what an apply that stopped leaves: the change set, and the ID the board gave
// each new item it made, which is the one thing the board cannot tell a second run (the other
// acts are read back from the board: one that is in effect is done). Written lists the acts
// that landed, for the operator; resuming does not read it.
type resumeFile struct {
	Version int               `json:"version"`
	Set     json.RawMessage   `json:"set"`
	IDs     map[string]string `json:"ids,omitempty"`
	Written []changes.Act     `json:"written,omitempty"`
}

// readResume reads a resume file and checks its change set the way apply checks one.
func readResume(path string) (*resumeFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 8<<20))
	if err != nil {
		return nil, err
	}
	var r resumeFile
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("%s is not a resume file: %w", path, err)
	}
	if r.Version != resumeVersion || len(r.Set) == 0 {
		return nil, fmt.Errorf("%s is not a resume file of this version", path)
	}
	if _, err := changes.Decode(r.Set); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &r, nil
}

// saveResume writes the resume file of an apply that stopped: the file it was resumed from,
// rewritten, or a new one beside the change set (in the temporary directory for one read from
// standard input). It returns the path.
func saveResume(o *boardOpts, arg string, prev *resumeFile, set changes.Set, acts []changes.Act) (string, error) {
	raw, err := json.Marshal(set)
	if err != nil {
		return "", err
	}
	r := resumeFile{Version: resumeVersion, Set: raw, IDs: map[string]string{}}
	if prev != nil {
		for k, v := range prev.IDs {
			r.IDs[k] = v
		}
		r.Written = prev.Written
	}
	for _, a := range acts {
		if a.Op == "add" && a.ID != "" {
			// Act.Item is "new:<name>".
			r.IDs[a.Item[len("new:"):]] = a.ID
		}
		if a.Done {
			r.Written = append(r.Written, a)
		}
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	if prev != nil {
		return o.resume, os.WriteFile(o.resume, data, 0o600)
	}
	dir, base := os.TempDir(), "board-apply"
	if arg != "" && arg != "-" {
		dir, base = filepath.Dir(arg), filepath.Base(arg)
	}
	f, err := os.CreateTemp(dir, base+".resume-*.json")
	if err != nil && dir != os.TempDir() { // the change set's directory may not be writable
		f, err = os.CreateTemp(os.TempDir(), base+".resume-*.json")
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return f.Name(), err
	}
	return f.Name(), f.Chmod(0o600)
}
