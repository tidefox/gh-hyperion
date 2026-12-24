package settings

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Edit is data with key of table set to value, or removed when value is nil. Comments and the
// other lines stay as they are. The result is decoded and compared with data: unless that one
// key is all that changed, which a file written another way (a dotted key, an inline table)
// does not allow, it is an error and nothing is to be written.
func Edit(data []byte, table []string, key string, value any) ([]byte, error) {
	want := map[string]any{}
	if _, err := toml.Decode(string(data), &want); err != nil {
		return nil, err
	}
	line := ""
	if value != nil {
		var b bytes.Buffer
		if err := toml.NewEncoder(&b).Encode(map[string]any{key: value}); err != nil {
			return nil, err
		}
		line = strings.TrimRight(b.String(), "\n")
	}

	lines := strings.Split(string(data), "\n")
	header, start, end := find(lines, table, key)
	switch {
	case start >= 0 && value != nil:
		lines = slices.Replace(lines, start, end, line)
	case start >= 0:
		lines = slices.Delete(lines, start, end)
	case value == nil:
	case header >= 0:
		lines = slices.Insert(lines, header+1, line)
	default:
		var b bytes.Buffer
		b.WriteString("[" + toml.Key(table).String() + "]")
		text := strings.TrimRight(strings.Join(lines, "\n"), "\n")
		if text != "" {
			text += "\n\n"
		}
		lines = strings.Split(text+b.String()+"\n"+line+"\n", "\n")
	}
	out := []byte(strings.Join(lines, "\n"))

	cant := errors.New("cannot change " + toml.Key(append(slices.Clone(table), key)).String() + " without changing more of the file: edit it by hand")
	got := map[string]any{}
	if _, err := toml.Decode(string(out), &got); err != nil {
		return nil, cant
	}
	at := want
	for _, t := range table {
		next, ok := at[t].(map[string]any)
		if !ok {
			if value == nil {
				at = nil
				break
			}
			next = map[string]any{}
			at[t] = next
		}
		at = next
	}
	switch {
	case value != nil:
		one := map[string]any{}
		if _, err := toml.Decode(line, &one); err != nil {
			return nil, err
		}
		at[key] = one[key]
	case at != nil:
		delete(at, key)
	}
	if !reflect.DeepEqual(want, got) {
		return nil, cant
	}
	return out, nil
}

// find is the line of table's header, and the lines [start, end) of key's value under it;
// each is -1 when not there.
func find(lines []string, table []string, key string) (header, start, end int) {
	header, start, end = -1, -1, -1
	for i, l := range lines {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			if header >= 0 {
				// A line of a value that runs over several starts with "[" too: only a
				// header ends the table.
				if _, ok := headerPath(l); ok {
					return
				}
				continue
			}
			if path, ok := headerPath(l); ok && slices.Equal(path, table) {
				header = i
			}
			continue
		}
		name, _, ok := strings.Cut(l, "=")
		if header < 0 || !ok || strings.Trim(strings.TrimSpace(name), `"'`) != key {
			continue
		}
		for j := i + 1; j <= len(lines); j++ {
			var v map[string]any
			if _, err := toml.Decode(strings.Join(lines[i:j], "\n"), &v); err == nil {
				return header, i, j
			}
		}
	}
	return
}

// headerPath is the table a header line names.
func headerPath(line string) ([]string, bool) {
	if strings.HasPrefix(line, "[[") {
		return nil, true
	}
	var v map[string]any
	md, err := toml.Decode(line, &v)
	if err != nil || len(md.Keys()) == 0 {
		return nil, false
	}
	keys := md.Keys()
	return []string(keys[len(keys)-1]), true
}

// read is the file at path, empty when there is none.
func read(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// write replaces the file at path whole, so a reader sees the old file or the new one. A
// link stays one: what it names is replaced.
func write(path string, data []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".settings-*.tmp") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // gone once renamed
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return os.Rename(f.Name(), path)
}
