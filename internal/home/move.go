package home

// Moving a host from the old XDG directories into the home (hyp home move). Every step leaves
// the files where a reader finds them: a setting is read from the home first and the state is
// switched whole, so a move that stops part way can be run again. Nothing is overwritten, and
// no content is ever put in an error: some of these files are credentials.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// What a step does with what is in an old directory.
const (
	StepMove     = "move"     // to the home
	StepRemove   = "remove"   // the home has the same already: only the old one goes
	StepConflict = "conflict" // the home has something else under that name: both stay
	StepStays    = "stays"    // not moved, for the reason in Why
)

// Step is one entry of an old directory and what a move does with it.
type Step struct {
	Kind     string
	From, To string
	Why      string // of a conflict and of an entry that stays
	// InUse says that hyp still reads, or holds a second copy of, something there.
	InUse bool
}

// Move is what moving a host would do. Settings come first and the state last.
type Move struct {
	Home  string
	Steps []Step
}

// settingNames are the files hyp reads from the config directory. Others there are someone
// else's (a project's own deny list, say) and stay.
var settingNames = []string{"app-id", "app.pem", "board-token", "claude-oauth-token", "*.toml", "ui-seen-*.json"}

// appKeyEnv names an App key file of the operator's own choosing, which hyp reads from there.
const appKeyEnv = "HYPERION_APP_KEY"

// The calls that fail across file systems; tests replace them.
var (
	rename = os.Rename
	link   = os.Link
)

// PlanMove is what a move on h would do. It changes nothing.
func (h Host) PlanMove() (Move, error) {
	dir, err := h.named()
	if err != nil {
		return Move{}, err
	}
	config, err := h.OldConfigDir()
	if err != nil {
		return Move{}, err
	}
	state, err := h.OldStateDir()
	if err != nil {
		return Move{}, err
	}
	m := Move{Home: dir}
	if sameFile(config, state) {
		return m, fmt.Errorf("the old config and state directories are the same one, %q: set XDG_CONFIG_HOME or XDG_STATE_HOME apart first", config)
	}
	if !sameFile(config, dir) {
		if err := h.planSettings(&m, config); err != nil {
			return m, err
		}
	}
	return m, planState(&m, state)
}

func (h Host) planSettings(m *Move, config string) error {
	entries, err := os.ReadDir(config)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	key := h.Getenv(appKeyEnv)
	for _, e := range entries {
		s := Step{From: filepath.Join(config, e.Name()), To: filepath.Join(m.Home, e.Name())}
		switch {
		case e.IsDir() || !isSetting(e.Name()):
			s.Kind, s.Why = StepStays, "hyp does not read it"
		case key != "" && sameFile(key, s.From):
			s.Kind, s.Why, s.InUse = StepStays, appKeyEnv+" names it: unset that, or point it elsewhere", true
		default:
			if err := s.against(); err != nil {
				return err
			}
		}
		m.Steps = append(m.Steps, s)
	}
	return nil
}

func planState(m *Move, state string) error {
	to := filepath.Join(m.Home, stateName)
	if _, err := os.Lstat(state); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	s := Step{From: state, To: to}
	// A link from the home's state/ to the old directory is one directory, not two.
	if sameFile(state, to) {
		if i, err := os.Lstat(state); err != nil || i.Mode()&fs.ModeSymlink == 0 {
			return err
		}
	}
	if within(resolved(state), resolved(to)) && !sameFile(state, to) {
		return fmt.Errorf("the home %q is inside the old state directory %q: choose another %s", m.Home, state, Env)
	}
	if err := s.against(); err != nil {
		return err
	}
	m.Steps = append(m.Steps, s)
	return nil
}

// against says what becomes of s.From, given what is at s.To.
func (s *Step) against() error {
	s.InUse = true
	if _, err := os.Lstat(s.To); errors.Is(err, fs.ErrNotExist) {
		s.Kind = StepMove
		return nil
	} else if err != nil {
		return err
	}
	same, err := sameEntry(s.From, s.To)
	if err != nil {
		return err
	}
	if same {
		s.Kind = StepRemove
		return nil
	}
	s.Kind, s.Why = StepConflict, "the two differ; the one in the home is used. Compare them and remove one"
	return nil
}

// Pending says whether there is anything to move or to remove.
func (m Move) Pending() bool {
	for _, s := range m.Steps {
		if s.Kind == StepMove || s.Kind == StepRemove {
			return true
		}
	}
	return false
}

// InUse says whether an old directory still holds something of hyp's.
func (m Move) InUse() bool {
	for _, s := range m.Steps {
		if s.InUse {
			return true
		}
	}
	return false
}

// Apply does the moves and removals in order, telling done of each, and stops at the first
// that fails. Modes are kept, and the home is made private when it is new.
func (m Move) Apply(done func(Step)) error {
	if !m.Pending() {
		return nil
	}
	if err := os.MkdirAll(m.Home, 0o700); err != nil {
		return err
	}
	for _, s := range m.Steps {
		var err error
		switch s.Kind {
		case StepMove:
			err = move(s.From, s.To)
		case StepRemove:
			// Looked at again: something may have written one of them since the plan.
			var same bool
			if same, err = sameEntry(s.From, s.To); err == nil && !same {
				err = errors.New("it no longer matches the one in the home")
			}
			if err == nil {
				err = remove(s.From)
			}
		default:
			continue
		}
		if err != nil {
			return fmt.Errorf("%s -> %s: %w", s.From, s.To, err)
		}
		done(s)
	}
	return nil
}

// move takes from to to, which must not exist.
func move(from, to string) error {
	i, err := os.Lstat(from)
	if err != nil {
		return err
	}
	switch {
	case i.Mode()&fs.ModeSymlink != 0:
		// A relative link would point elsewhere from its new place.
		target, err := linkTarget(from)
		if err != nil {
			return err
		}
		if err := os.Symlink(target, to); err != nil {
			return err
		}
		return os.Remove(from)
	case i.IsDir():
		return moveDir(from, to)
	}
	return moveFile(from, to)
}

// moveFile links to before it removes from: unlike a rename, a link never replaces a file.
func moveFile(from, to string) error {
	err := link(from, to)
	if errors.Is(err, fs.ErrExist) {
		return err
	}
	if err != nil { // another file system: the copy is made whole before it gets the name
		tmp, err := os.CreateTemp(filepath.Dir(to), "move-*.tmp")
		if err != nil {
			return err
		}
		tmp.Close()
		defer os.Remove(tmp.Name())
		if err := copyFile(from, tmp.Name()); err != nil {
			return err
		}
		if err := link(tmp.Name(), to); err != nil {
			return err
		}
	}
	return os.Remove(from)
}

// moveDir renames the directory, and across file systems copies it beside to and renames the
// copy, so that to is never there half written.
func moveDir(from, to string) error {
	if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is there already", to)
	}
	if err := rename(from, to); err == nil || !crossDevice(err) {
		return err
	}
	staging := to + ".moving" // only ever an unfinished copy of from
	if err := os.RemoveAll(staging); err != nil {
		return err
	}
	if err := copyTree(from, staging); err != nil {
		os.RemoveAll(staging)
		return err
	}
	if err := os.Rename(staging, to); err != nil {
		return err
	}
	return remove(from)
}

// remove takes from away. A directory is renamed aside first, so that it is never seen half
// removed.
func remove(from string) error {
	i, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if !i.IsDir() {
		return os.Remove(from)
	}
	aside := from + ".moved-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := os.Rename(from, aside); err != nil {
		return err
	}
	if err := os.RemoveAll(aside); err != nil {
		return fmt.Errorf("it is moved, but the old copy is left at %s: %w", aside, err)
	}
	return nil
}

func copyTree(from, to string) error {
	i, err := os.Lstat(from)
	if err != nil {
		return err
	}
	switch {
	case i.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(from)
		if err != nil {
			return err
		}
		return os.Symlink(target, to)
	case i.Mode().IsRegular():
		return copyFile(from, to)
	case !i.IsDir():
		return fmt.Errorf("%s is neither a file, a directory nor a link", from)
	}
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	if err := os.Mkdir(to, 0o700); err != nil {
		return err
	}
	for _, e := range entries {
		if err := copyTree(filepath.Join(from, e.Name()), filepath.Join(to, e.Name())); err != nil {
			return err
		}
	}
	return os.Chmod(to, i.Mode()) // after its entries, which a read-only mode would refuse
}

// copyFile copies from over to, a name of this move's own, with from's mode and time.
func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	i, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	if err := out.Chmod(i.Mode()); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(to, i.ModTime(), i.ModTime())
}

// sameEntry says whether removing from loses nothing, because to holds the same.
func sameEntry(from, to string) (bool, error) {
	f, err := os.Lstat(from)
	if err != nil {
		return false, err
	}
	t, err := os.Lstat(to)
	if err != nil {
		return false, err
	}
	fromLink, toLink := f.Mode()&fs.ModeSymlink != 0, t.Mode()&fs.ModeSymlink != 0
	switch {
	case fromLink && toLink:
		a, err := linkTarget(from)
		if err != nil {
			return false, err
		}
		b, err := linkTarget(to)
		return a == b, err
	case fromLink:
		return sameFile(from, to), nil
	case toLink || f.Mode() != t.Mode():
		return false, nil // a link at to may lead back to from
	case f.Mode().IsRegular():
		a, err := os.ReadFile(from)
		if err != nil {
			return false, err
		}
		b, err := os.ReadFile(to)
		return err == nil && bytes.Equal(a, b), err
	case !f.IsDir():
		return false, nil
	}
	a, err := os.ReadDir(from)
	if err != nil {
		return false, err
	}
	b, err := os.ReadDir(to)
	if err != nil || len(a) != len(b) {
		return false, err
	}
	for i := range a {
		if a[i].Name() != b[i].Name() {
			return false, nil
		}
		if same, err := sameEntry(filepath.Join(from, a[i].Name()), filepath.Join(to, b[i].Name())); err != nil || !same {
			return false, err
		}
	}
	return true, nil
}

// linkTarget is where the link at path points, as an absolute path.
func linkTarget(path string) (string, error) {
	target, err := os.Readlink(path)
	if err != nil || filepath.IsAbs(target) {
		return target, err
	}
	return filepath.Join(resolved(filepath.Dir(path)), target), nil
}

// sameFile says whether both paths lead to one file or directory.
func sameFile(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

func isSetting(name string) bool {
	for _, p := range settingNames {
		if ok, _ := filepath.Match(p, name); ok && !strings.HasPrefix(name, ".") {
			return true
		}
	}
	return false
}
