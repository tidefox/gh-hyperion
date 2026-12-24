// Package driver holds what differs between coding-agent harnesses behind one interface and
// a registry that maps a harness name to its driver (docs/adr/0025-harness-driver-interface.md).
// Nothing outside this package should branch on a harness name once a harness has moved here.
package driver

import (
	"fmt"
	"sort"
	"sync"
	"time"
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
	Worktree    string   // the lane's worktree
	BriefPath   string   // the brief, relative to the worktree, for the compaction hook
	DenyMore    []string // rules added to the deny list
	Private     []string // Hyperion's own files and trees, absolute, the lane may not read or edit
}

// Caps is what a harness can do, as data the caller reads, never inferred from its name.
type Caps struct {
	// StopHook: a Stop hook tells the foreman a turn has ended. Without one the foreman reads
	// the screen for IdleMarker.
	StopHook bool
	// Settings: the harness loads a per-lane settings file the claim writes.
	Settings bool
	// Token: the lane signs in with the owner's token and a private config directory
	// (docs/adr/0021-lane-private-claude-config.md).
	Token bool
	// Reviewer: a reviewer session can be built for this harness.
	Reviewer bool
	// Headless: the harness runs a turn with no terminal and prints it as a stream of events
	// that the driver parses (StreamParser).
	Headless bool
	// Peer is the harness whose pool pays for a review of this harness's lanes.
	Peer string
}

// AgentContext is what a lane of the harness loads from outside the repository.
type AgentContext struct {
	Isolated bool     // the lane's config directory holds nothing from the user
	Limit    string   // a known limit on isolating the user's config, or ""
	Files    []string // user-level files a lane loads
	Dirs     []string // user-level directories of skills a lane loads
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
	// Caps is what the harness can do.
	Caps() Caps
	// IdleMarker is the bottom-line footer of a harness with no Stop hook that waits at its
	// prompt, or "" when it has a hook.
	IdleMarker() string
	// UsagePoll is the command that prints the harness's quota as JSON, or nil when the
	// harness reports its quota another way.
	UsagePoll() []string
	// DetectLimit looks for a usage-limit message in the last lines of a pane, read as of now.
	DetectLimit(lines []string, now time.Time) (LimitHit, bool)
	// AgentContext lists what a lane loads from outside the repository; home is the user's home.
	AgentContext(home string) AgentContext
	// Setup declares what `hyp harness setup` installs for the user of this host.
	Setup(SetupHost) Setup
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
	specOnly = map[string]bool{}
)

// RegisterSpecOnly adds d with the spec-only mark: it was built from documentation alone, with
// no recorded output of a real run, so no claim is made for it (docs/adr/0025-harness-drivers.md).
// Only the owner removes the mark, in a reviewed change that brings real recordings.
func RegisterSpecOnly(d Driver) {
	Register(d)
	mu.Lock()
	defer mu.Unlock()
	specOnly[d.Name()] = true
}

// SpecOnly reports whether the driver registered under name carries the spec-only mark.
func SpecOnly(name string) bool {
	mu.RLock()
	defer mu.RUnlock()
	return specOnly[name]
}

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
