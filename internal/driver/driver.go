// Package driver holds what differs between coding-agent harnesses behind one interface and
// a registry that maps a harness name to its driver (docs/adr/0025-harness-driver-interface.md).
// Nothing outside this package should branch on a harness name once a harness has moved here.
package driver

import (
	"fmt"
	"sort"
	"sync"
)

// Launch is what a driver needs to build a harness's start line.
type Launch struct {
	Model     string // the model that runs; the attribution trailer names it
	Session   string // the session id the harness is started with
	Settings  string // path of the lane's per-session settings file
	ConfigDir string // the lane's private config directory, "" when it has none
	Prompt    string // the first thing the harness is told
	Effort    string // an effort level, "" for none
}

// SettingsSpec is what a driver needs to write a lane's per-session settings file.
type SettingsSpec struct {
	Hyp         string   // path of the hyp binary
	StopSeconds int      // how long the harness lets the Stop hook run
	Project     string   // picks the lane's record, with Item
	Item        string   // the item the lane works
	BriefPath   string   // the brief, relative to the worktree, for the compaction hook
	DenyMore    []string // rules added to the deny list
}

// Driver is everything that differs between harnesses.
type Driver interface {
	// Name is the harness's name in the adapter's harness.order.
	Name() string
	// Binary is the executable the harness runs as.
	Binary() string
	// Attribution is the harness as the commit trailer spells it.
	Attribution() string
	// Efforts lists the effort levels the harness takes, lowest first; nil means it takes none.
	Efforts() []string
	// Command builds the argument list that starts a turn.
	Command(Launch) []string
	// Env is the harness-specific environment of the launch, not the common variables.
	Env(Launch) map[string]string
	// Settings writes the lane's per-session settings file.
	Settings(SettingsSpec) ([]byte, error)
	// PrivateConfig is the content of the lane-private config file for a worktree, or nil
	// when the harness has none.
	PrivateConfig(worktree string) ([]byte, error)
	// ConfigDeny is the deny rule that keeps a lane off the credentials in its private
	// config directory, or "".
	ConfigDeny(configDir string) string
}

var (
	mu       sync.RWMutex
	registry = map[string]Driver{}
)

// Register adds d under its name. A second driver of the same name is a bug and panics.
func Register(d Driver) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := registry[d.Name()]; dup {
		panic("driver: " + d.Name() + " registered twice")
	}
	registry[d.Name()] = d
}

// Get returns the driver registered under name; an unknown name is an error, not a fallback.
func Get(name string) (Driver, error) {
	mu.RLock()
	defer mu.RUnlock()
	if d, ok := registry[name]; ok {
		return d, nil
	}
	return nil, fmt.Errorf("unknown harness %q", name)
}

// Names lists the registered drivers, sorted.
func Names() []string {
	mu.RLock()
	defer mu.RUnlock()
	names := make([]string, 0, len(registry))
	for n := range registry {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
