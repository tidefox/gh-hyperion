package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/settings"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

const settingsUsage = `  gh-hyperion settings [-C dir] [--json]
  gh-hyperion settings set [-C dir] KEY VALUE
      Lists this host's settings for the project, each with its value and where it came from,
      or changes one: foreman.model, foreman.effort, foreman.lanes, harness.order (a comma
      separated list), and pools.<name>.mode, .target (a fraction) and .shadow. A change is
      checked before it is written; an empty VALUE removes the setting. A policy key of
      .hyperion.toml is refused (ADR 0019). For the foreman, a flag wins over the environment,
      then the setting, then the last run (docs/foreman.md, "Settings"). Exit 1 on a failure,
      2 on bad usage.`

// setting is one line of hyp settings. Value "" is not set.
type setting struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

const (
	sourceEnv     = "env "
	sourceLastRun = "last run"
	sourceDefault = "default"
)

func settingsCmd(args []string, stdout, stderr io.Writer) int {
	set := len(args) > 0 && args[0] == "set"
	if set {
		args = args[1:]
	}
	var dir string
	var asJSON bool
	fs := flag.NewFlagSet("settings", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	if !set {
		fs.BoolVar(&asJSON, "json", false, "print JSON")
	}
	rest, err := parseInterspersed(fs, args)
	if err != nil || set && len(rest) != 2 || !set && len(rest) != 0 {
		fmt.Fprintln(stderr, "usage:\n"+settingsUsage)
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "settings:", err)
		return 1
	}
	root, name, jr, err := foremanProject(dir)
	if err != nil {
		return fail(err)
	}
	if set {
		// One change at a time on this host: two would each rewrite the file they read.
		release, err := lane.Lock(filepath.Join(jr.Root, "settings.lock"))
		if err != nil {
			return fail(err)
		}
		defer release()
		path, err := settings.Set(settings.Project{Root: root, Name: name}, rest[0], rest[1])
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "wrote %s\n", path)
	}
	list, err := listSettings(root, name, jr, clock())
	if err != nil {
		return fail(err)
	}
	if set {
		// What is in force now, which the environment or an override may keep from the change.
		for _, s := range list {
			if s.Key == rest[0] {
				fmt.Fprintf(stdout, "%s: %s (%s)\n", s.Key, shown(s.Value), s.Source)
			}
		}
		return 0
	}
	if asJSON {
		return printJSON(stdout, stderr, "settings", list)
	}
	w := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	for _, s := range list {
		fmt.Fprintf(w, "%s\t%s\t%s\n", s.Key, shown(s.Value), s.Source)
	}
	if err := w.Flush(); err != nil {
		return fail(err)
	}
	return 0
}

func shown(v string) string {
	if v == "" {
		return "(not set)"
	}
	return v
}

// listSettings is every host setting as a bare hyp in this environment would take it.
func listSettings(root, name string, jr *journal.Journal, now time.Time) ([]setting, error) {
	a, _, err := loadProject(root)
	if err != nil {
		return nil, err
	}
	set, path, err := settings.ReadForeman(name)
	if err != nil {
		return nil, err
	}
	last, _, err := foreman.ReadRun(jr, name)
	if err != nil {
		return nil, err
	}
	ran := !last.Since.IsZero()

	var out []setting
	for _, v := range []struct{ key, variable, set, last string }{
		{settings.Model, "HYPERION_MODEL", set.Model, last.Model},
		{settings.Effort, "HYPERION_EFFORT", set.Effort, last.Effort},
	} {
		s := setting{Key: v.key, Source: sourceDefault}
		switch env := strings.TrimSpace(os.Getenv(v.variable)); {
		case env != "":
			s.Value, s.Source = env, sourceEnv+v.variable
		case v.set != "":
			s.Value, s.Source = v.set, path
		case ran:
			s.Value, s.Source = v.last, sourceLastRun
		}
		out = append(out, s)
	}

	width, err := lane.ResolveHostMaxLanes(0, false, os.Getenv(lane.MaxLanesEnv), a.Host.Lanes, a.Project.MaxLanes)
	if err != nil {
		return nil, err
	}
	lanes := setting{Key: settings.Lanes, Value: fmt.Sprint(width.Value)}
	switch {
	case width.Source == lane.MaxLanesEnvSrc:
		lanes.Source = sourceEnv + lane.MaxLanesEnv
	case width.Source == lane.MaxLanesHost:
		lanes.Source = a.Overlay
	case ran && last.MaxLanes > 0:
		lanes.Value, lanes.Source = fmt.Sprint(min(last.MaxLanes, a.Project.MaxLanes)), sourceLastRun
	default:
		lanes.Source = "project.max_lanes"
	}
	out = append(out, lanes)

	for _, k := range a.HostKeys() {
		if k.Key == settings.HarnessOrder {
			out = append(out, setting{Key: k.Key, Value: strings.Join(a.Harness.Order, ","), Source: k.Source})
		}
	}

	pools, err := poolSettings(jr.Root, now)
	return append(out, pools...), err
}

// poolSettings is each pool's mode, target and shadow as the gate sees them at now.
func poolSettings(stateRoot string, now time.Time) ([]setting, error) {
	cfg, err := quota.LoadConfig("")
	if err != nil || len(cfg.Pools) == 0 {
		return nil, err
	}
	path, err := quota.ConfigPath("")
	if err != nil {
		return nil, err
	}
	// Which keys the file itself holds: the rest are defaults.
	var raw struct {
		Pools map[string]map[string]any `toml:"pools"`
	}
	if _, err := toml.DecodeFile(path, &raw); err != nil {
		return nil, err
	}
	var out []setting
	for _, name := range cfg.Names() {
		p := quota.WithDefaults(cfg.Pools[name])
		inForce, _, override, err := quota.PoolInForce(stateRoot, cfg.Pools[name], now)
		if err != nil {
			return nil, err
		}
		inForce = quota.WithDefaults(inForce)
		for _, f := range []struct{ field, file, now string }{
			{"mode", p.Mode, inForce.Mode},
			{"target", fmt.Sprintf("%g", p.Target), fmt.Sprintf("%g", inForce.Target)},
			{"shadow", fmt.Sprint(p.Shadow), fmt.Sprint(inForce.Shadow)},
		} {
			s := setting{Key: "pools." + name + "." + f.field, Value: f.now, Source: sourceDefault}
			if _, ok := raw.Pools[name][f.field]; ok {
				s.Source = path
			}
			if override != nil && (f.field == "mode" || f.now != f.file) {
				s.Source = "override until " + override.Until.UTC().Format(time.RFC3339)
			}
			out = append(out, s)
		}
	}
	return out, nil
}
