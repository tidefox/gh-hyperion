package adapter

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/sandbox"
)

// Host holds the keys only the per-host overlay may set (docs/adapter.md, "The host
// overlay"; ADR 0019). The committed adapter has no [host] table: naming one there is an
// unknown key.
type Host struct {
	Name     string `toml:"name" json:"name,omitempty"`         // label shown in hyp status; never the machine's name unless the operator chooses it
	Lanes    int    `toml:"lanes" json:"lanes,omitempty"`       // this host's lane width, 1 to project.max_lanes; 0 means not set
	Worktree string `toml:"worktree" json:"worktree,omitempty"` // this host's worktree path, in the form of project.worktree
	// VerifySlots is how many Stop-hook verifies may run at once on this host, 1 to
	// MaxLanesLimit; 0 means not set, so there is no limit.
	VerifySlots int `toml:"verify_slots" json:"verify_slots,omitempty"`
	// Sandbox is "bubblewrap" on a host that sandboxes its lanes (ADR 0038); "" means none.
	Sandbox string `toml:"sandbox" json:"sandbox,omitempty"`
	// SandboxReadOnly are paths a sandbox shows read only over the system directories.
	SandboxReadOnly []string `toml:"sandbox_read_only" json:"sandbox_read_only,omitempty"`
	// LaneProcesses and LaneMemoryMB are what one turn, verify or pre_pr of a lane may use
	// (ADR 0042); 0 means not set, so the default holds.
	LaneProcesses int `toml:"lane_processes" json:"lane_processes,omitempty"`
	LaneMemoryMB  int `toml:"lane_memory_mb" json:"lane_memory_mb,omitempty"`
}

// The least and most host.lane_processes and host.lane_memory_mb may be: under the least no
// harness starts, and over the most is no limit on any host.
const (
	minLaneProcesses, maxLaneProcesses = 64, 1 << 20
	minLaneMemoryMB, maxLaneMemoryMB   = 256, 1 << 22
)

// Limits is the limits of this host's lanes, with the defaults filled in.
func (h Host) Limits() sandbox.Limits {
	return sandbox.Limits{Processes: h.LaneProcesses, MemoryMB: h.LaneMemoryMB}.Resolve()
}

// overlayDoc is the closed list of tables the overlay may hold. Anything else in the file is
// left undecoded, and every undecoded key is an error.
type overlayDoc struct {
	Host    Host    `toml:"host"`
	Harness Harness `toml:"harness"`
	Models  Models  `toml:"models"`
}

// policyTables are the adapter's tables that decide what a lane may do or what reaches the
// default branch. They are read from the adapter on the default branch only (ADR 0008, 0017,
// 0019), so the overlay names them in its error.
var policyTables = []string{
	"project", "commands", "gates", "deadlines", "attribution", "merge", "rebase", "review",
	"claim", "context", "labels", "lab",
}

// IsPolicyKey says whether the dotted key is in one of the adapter's policy tables, which no
// host setting may set (ADR 0019).
func IsPolicyKey(key string) bool {
	top, _, _ := strings.Cut(key, ".")
	return slices.Contains(policyTables, top)
}

// hostKeyList is every host key in the order shown by HostKeys: the keys the overlay may set.
// A key under host. has no committed value; the others fall back to the adapter, then to the
// default.
var hostKeyList = []string{
	"host.name", "host.lanes", "host.worktree", "host.verify_slots", "host.sandbox",
	"host.sandbox_read_only", "host.lane_processes", "host.lane_memory_mb", "harness.order",
	"models.route", "models.large_min_remaining",
	"models.claude.small", "models.claude.medium", "models.claude.large",
	"models.agy.small", "models.agy.medium", "models.agy.large",
}

// hostOverlay is where the host overlay <name>.toml is (home.ConfigFile), or "" when there
// is no directory to look in. A HYPERION_HOME that cannot be used is an error.
func hostOverlay(name string) (string, error) {
	p, err := home.ConfigFile(name + ".toml")
	if err != nil && os.Getenv(home.Env) == "" {
		return "", nil
	}
	return p, err
}

// LoadFrom is Load with the overlay directory given: the directory holding <project>.toml.
// An empty overlayDir reads no overlay. Load itself finds the file through internal/home.
func LoadFrom(dir, overlayDir string) (*Adapter, string, error) {
	return load(dir, func(name string) (string, error) {
		if overlayDir == "" {
			return "", nil
		}
		return filepath.Join(overlayDir, name+".toml"), nil
	})
}

// load is Load with where the overlay of a project is.
func load(dir string, overlayFor func(name string) (string, error)) (*Adapter, string, error) {
	path, err := Find(dir)
	if err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, path, err
	}
	a, md, err := parse(data, path)
	if err != nil {
		return nil, path, err
	}
	overlay, err := overlayFor(a.Project.Name)
	if err != nil {
		return nil, path, fmt.Errorf("host overlay: %w", err)
	}
	if err := a.applyOverlay(overlay, path, md); err != nil {
		return nil, path, err
	}
	return a, path, nil
}

// applyOverlay reads the overlay at path, if there is one, and lets it set the host keys. A
// missing file changes nothing. Any key outside the host keys, and any host key that is not
// valid, is an error in the overlay file that names the key. adapterPath is where the
// committed values came from, and md is that file's decode, to say which host keys it sets.
func (a *Adapter) applyOverlay(path, adapterPath string, md toml.MetaData) error {
	origins := map[string]string{}
	for _, k := range hostKeyList {
		switch {
		case !strings.HasPrefix(k, "host.") && md.IsDefined(strings.Split(k, ".")...):
			origins[k] = adapterPath
		case !strings.HasPrefix(k, "host."):
			origins[k] = "default"
		}
	}
	a.Origins = origins
	a.ReviewerFrom = "default"
	if md.IsDefined("review", "reviewer") {
		a.ReviewerFrom = adapterPath
	}
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("host overlay: %w", err)
	}

	// Decode over the committed values: a key the overlay leaves out keeps its value.
	doc := overlayDoc{Host: a.Host, Harness: a.Harness, Models: a.Models}
	omd, err := toml.Decode(string(data), &doc)
	if err != nil {
		return decodeError(err, path)
	}
	errs := &Errors{File: path}
	undecoded := omd.Undecoded()
	var keys []string
	for _, k := range undecoded {
		keys = append(keys, k.String())
	}
	for _, k := range keys {
		// Name the key itself, not the table that holds it.
		if slices.ContainsFunc(keys, func(o string) bool { return strings.HasPrefix(o, k+".") }) {
			continue
		}
		top, _, _ := strings.Cut(k, ".")
		if slices.Contains(policyTables, top) {
			errs.List = append(errs.List, Error{Key: k, Msg: "is a policy key; the host overlay takes host keys only (host.name, host.lanes, host.worktree, host.verify_slots, host.sandbox, host.sandbox_read_only, host.lane_processes, host.lane_memory_mb, harness.order, models), and policy is read from " + FileName + " on the default branch"})
		} else {
			errs.List = append(errs.List, Error{Key: k, Msg: "unknown key; the host overlay takes host keys only (host.name, host.lanes, host.worktree, host.verify_slots, host.sandbox, host.sandbox_read_only, host.lane_processes, host.lane_memory_mb, harness.order, models)"})
		}
	}

	merged := *a
	merged.Host, merged.Harness, merged.Models = doc.Host, doc.Harness, doc.Models
	if doc.Host.Worktree != "" {
		merged.Project.Worktree = doc.Host.Worktree
	}
	// The checks of the whole adapter run on the merged result, and only those that name a
	// host key are kept: the policy keys were checked as the adapter was read.
	scratch := &Errors{File: path}
	merged.validate(omd, scratch)
	merged.validateHost(omd, scratch)
	for _, e := range scratch.List {
		for _, p := range []string{"host.", "harness.", "models."} {
			if strings.HasPrefix(e.Key, p) {
				errs.List = append(errs.List, e)
				break
			}
		}
	}
	if len(errs.List) > 0 {
		return errs
	}

	*a = merged
	a.Overlay = path
	for _, k := range hostKeyList {
		if omd.IsDefined(strings.Split(k, ".")...) {
			origins[k] = path
		}
	}
	return nil
}

// validateHost checks the keys under host: the overlay set. The ceiling is the committed
// project.max_lanes, which the overlay cannot change.
func (a *Adapter) validateHost(md toml.MetaData, errs *Errors) {
	bad := func(key, format string, args ...any) {
		errs.List = append(errs.List, Error{Key: key, Msg: fmt.Sprintf(format, args...)})
	}
	h := a.Host
	if md.IsDefined("host", "name") && (len(h.Name) > 40 || !namePat.MatchString(h.Name)) {
		bad("host.name", "must be letters, digits, '.', '_' or '-' (at most 40), got %q", h.Name)
	}
	if md.IsDefined("host", "lanes") && (h.Lanes < 1 || h.Lanes > a.Project.MaxLanes) {
		bad("host.lanes", "must be 1 to project.max_lanes (%d), got %d", a.Project.MaxLanes, h.Lanes)
	}
	if md.IsDefined("host", "worktree") {
		checkWorktree("host.worktree", h.Worktree, bad)
	}
	if md.IsDefined("host", "verify_slots") && (h.VerifySlots < 1 || h.VerifySlots > MaxLanesLimit) {
		bad("host.verify_slots", "must be 1 to %d, got %d", MaxLanesLimit, h.VerifySlots)
	}
	if md.IsDefined("host", "sandbox") && h.Sandbox != sandbox.Bubblewrap {
		bad("host.sandbox", "must be %q, got %q", sandbox.Bubblewrap, h.Sandbox)
	}
	if md.IsDefined("host", "lane_processes") && (h.LaneProcesses < minLaneProcesses || h.LaneProcesses > maxLaneProcesses) {
		bad("host.lane_processes", "must be %d to %d, got %d", minLaneProcesses, maxLaneProcesses, h.LaneProcesses)
	}
	if md.IsDefined("host", "lane_memory_mb") && (h.LaneMemoryMB < minLaneMemoryMB || h.LaneMemoryMB > maxLaneMemoryMB) {
		bad("host.lane_memory_mb", "must be %d to %d, got %d", minLaneMemoryMB, maxLaneMemoryMB, h.LaneMemoryMB)
	}
	for _, p := range h.SandboxReadOnly {
		if err := sandbox.CheckPath(home.This(), p); err != nil {
			bad("host.sandbox_read_only", "%v", err)
		}
	}
}

// HostKey is one host key as in force: its value as shown and the file it came from, the
// overlay, the adapter, or "default".
type HostKey struct {
	Key, Value, Source string
}

// HostKeys lists the host keys with their values and where each came from, in a fixed order.
// A key under host. is listed only when the overlay set it. An adapter that was read without
// Load lists every source as "default".
func (a *Adapter) HostKeys() []HostKey {
	val := map[string]string{
		"host.name":                  a.Host.Name,
		"host.lanes":                 fmt.Sprint(a.Host.Lanes),
		"host.worktree":              a.Host.Worktree,
		"host.verify_slots":          fmt.Sprint(a.Host.VerifySlots),
		"host.sandbox":               a.Host.Sandbox,
		"host.sandbox_read_only":     strings.Join(a.Host.SandboxReadOnly, ", "),
		"host.lane_processes":        fmt.Sprint(a.Host.LaneProcesses),
		"host.lane_memory_mb":        fmt.Sprint(a.Host.LaneMemoryMB),
		"harness.order":              strings.Join(a.Harness.Order, ", "),
		"models.route":               fmt.Sprint(a.Models.Route),
		"models.large_min_remaining": fmt.Sprint(a.Models.LargeMinRemaining),
		"models.claude.small":        a.Models.Claude.Small,
		"models.claude.medium":       a.Models.Claude.Medium,
		"models.claude.large":        a.Models.Claude.Large,
		"models.agy.small":           a.Models.Agy.Small,
		"models.agy.medium":          a.Models.Agy.Medium,
		"models.agy.large":           a.Models.Agy.Large,
	}
	var out []HostKey
	for _, k := range hostKeyList {
		src, ok := a.Origins[k]
		if !ok {
			if strings.HasPrefix(k, "host.") {
				continue
			}
			src = "default"
		}
		v := val[k]
		if v == "" {
			v = "(not set)"
		}
		out = append(out, HostKey{Key: k, Value: v, Source: src})
	}
	return out
}

// OverlayKeys is the host keys the overlay file set, in the order of HostKeys: what a host
// has chosen for itself.
func (a *Adapter) OverlayKeys() []string {
	var out []string
	for _, k := range a.HostKeys() {
		if a.Overlay != "" && k.Source == a.Overlay {
			out = append(out, k.Key)
		}
	}
	return out
}
