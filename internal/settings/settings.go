// Package settings reads and changes what a host chooses for its foreman (docs/foreman.md,
// "Settings"). Each setting is kept in the file that already holds its kind: the foreman's
// model and effort in foreman-settings.toml, its lane width and the harness order in the host
// overlay (ADR 0019), a pool's pacing in pools.toml (ADR 0026). A change is checked with the
// reader of that file before anything is written. All of the files are the operator's, outside
// every checkout.
package settings

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/lane"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

// FileName is the file of the foreman's model and effort, by project. It ends in .toml so
// that hyp home move takes it along.
const FileName = "foreman-settings.toml"

// The keys that are not a pool's.
const (
	Model        = "foreman.model"
	Effort       = "foreman.effort"
	Lanes        = "foreman.lanes"
	HarnessOrder = "harness.order"
)

// shadowValues are what a pool's shadow may be set to.
var shadowValues = []string{"true", "false"}

// Choices are the values Set takes for a key whose values are a fixed set, else nil.
func Choices(key string) []string {
	if key == Effort {
		return slices.Clone(lane.Efforts)
	}
	switch _, field, ok := poolKey(key); {
	case ok && field == "mode":
		return quota.Modes()
	case ok && field == "shadow":
		return slices.Clone(shadowValues)
	}
	return nil
}

// Foreman is what the settings say for one project's foreman; "" is not set.
type Foreman struct {
	Model  string `toml:"model"`
	Effort string `toml:"effort"`
}

type foremanFile struct {
	Project map[string]Foreman `toml:"project"`
}

// Path is where the file of the foreman's model and effort is (home.ConfigFile).
func Path() (string, error) { return home.ConfigFile(FileName) }

// ReadForeman is the settings of project and the file they are in. A missing file sets
// nothing; one that cannot be read, or holds anything that is not valid, is an error.
func ReadForeman(project string) (Foreman, string, error) {
	path, err := Path()
	if err != nil {
		return Foreman{}, "", err
	}
	data, err := read(path)
	if err != nil {
		return Foreman{}, path, err
	}
	all, err := parseForeman(data, path)
	return all.Project[project], path, err
}

func parseForeman(data []byte, path string) (foremanFile, error) {
	var f foremanFile
	md, err := toml.Decode(string(data), &f)
	if err != nil {
		return f, fmt.Errorf("%s: %w", path, err)
	}
	if u := md.Undecoded(); len(u) > 0 {
		return f, fmt.Errorf("%s: %s: unknown key", path, u[0])
	}
	for name, s := range f.Project {
		if err := checkModel(s.Model); err != nil {
			return f, fmt.Errorf("%s: project %s: %w", path, name, err)
		}
		if err := lane.CheckEffort(s.Effort); err != nil {
			return f, fmt.Errorf("%s: project %s: %w", path, name, err)
		}
	}
	return f, nil
}

// checkModel refuses what cannot be a model's name. Which names exist is the harness's to say.
func checkModel(m string) error {
	if strings.HasPrefix(m, "-") || strings.ContainsFunc(m, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }) {
		return fmt.Errorf("model %q is not a model name", m)
	}
	return nil
}

// Project is what a change is checked against: the directory of its .hyperion.toml and its
// name.
type Project struct{ Root, Name string }

// Set changes one setting and returns the file it wrote. An empty value removes the setting,
// so that what comes after it applies again.
func Set(p Project, key, value string) (string, error) {
	value = strings.TrimSpace(value)
	switch key {
	case Model, Effort:
		return setForeman(p, strings.TrimPrefix(key, "foreman."), value)
	case Lanes:
		var v any
		if value != "" {
			n, err := strconv.Atoi(value)
			if err != nil {
				return "", fmt.Errorf("%s must be a whole number, got %q", key, value)
			}
			v = n
		}
		return setOverlay(p, []string{"host"}, "lanes", v)
	case HarnessOrder:
		var v any
		if value != "" {
			order := strings.Split(value, ",")
			for i := range order {
				order[i] = strings.TrimSpace(order[i])
			}
			v = order
		}
		return setOverlay(p, []string{"harness"}, "order", v)
	}
	if pool, field, ok := poolKey(key); ok {
		return setPool(pool, field, value)
	}
	if adapter.IsPolicyKey(key) {
		return "", fmt.Errorf("%s is a policy key: it is read from %s on the default branch, so change it there by a pull request (ADR 0019)", key, adapter.FileName)
	}
	return "", fmt.Errorf("unknown setting %q: use %s, %s, %s, %s or pools.<name>.mode, .target or .shadow", key, Model, Effort, Lanes, HarnessOrder)
}

// poolKey reads pools.<name>.<field>; a pool's name may hold dots.
func poolKey(key string) (pool, field string, ok bool) {
	rest, ok := strings.CutPrefix(key, "pools.")
	i := strings.LastIndex(rest, ".")
	if !ok || i < 1 {
		return "", "", false
	}
	pool, field = rest[:i], rest[i+1:]
	return pool, field, field == "mode" || field == "target" || field == "shadow"
}

func setForeman(p Project, field, value string) (string, error) {
	path, err := Path()
	if err != nil {
		return "", err
	}
	var v any
	if value != "" {
		v = value
	}
	return change(path, []string{"project", p.Name}, field, v, func(out []byte) error {
		_, err := parseForeman(out, path)
		return err
	})
}

// setOverlay changes a host key, checked by loading the adapter with the result as its
// overlay.
func setOverlay(p Project, table []string, key string, v any) (string, error) {
	path, err := home.ConfigFile(p.Name + ".toml")
	if err != nil {
		return "", err
	}
	return change(path, table, key, v, func(out []byte) error {
		dir, err := os.MkdirTemp("", "hyp-settings-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		tmp := filepath.Join(dir, p.Name+".toml")
		if err := os.WriteFile(tmp, out, 0o600); err != nil {
			return err
		}
		if _, _, err := adapter.LoadFrom(p.Root, dir); err != nil {
			return errors.New(strings.ReplaceAll(err.Error(), tmp, path))
		}
		return nil
	})
}

func setPool(pool, field, value string) (string, error) {
	path, err := quota.ConfigPath("")
	if err != nil {
		return "", err
	}
	cfg, err := quota.LoadConfig("")
	if err != nil {
		return "", err
	}
	if _, ok := cfg.Pools[pool]; !ok {
		return "", fmt.Errorf("pool %q is not in %s (pools: %s)", pool, path, strings.Join(cfg.Names(), ", "))
	}
	var v any
	if value != "" {
		switch field {
		case "mode":
			v = value
		case "target":
			n, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return "", fmt.Errorf("target must be a fraction such as 0.6, got %q", value)
			}
			v = n
		case "shadow":
			if !slices.Contains(shadowValues, value) {
				return "", fmt.Errorf("shadow must be true or false, got %q", value)
			}
			v = value == "true"
		}
	}
	return change(path, []string{"pools", pool}, field, v, func(out []byte) error {
		_, err := quota.ParseConfig(out, path)
		return err
	})
}

// change edits the file at path and writes it once check has passed the result.
func change(path string, table []string, key string, v any, check func([]byte) error) (string, error) {
	data, err := read(path)
	if err != nil {
		return "", err
	}
	out, err := Edit(data, table, key, v)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	if err := check(out); err != nil {
		return "", err
	}
	if string(out) == string(data) {
		return path, nil
	}
	return path, write(path, out)
}
