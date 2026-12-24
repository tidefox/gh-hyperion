package usage

// The listing of what each provider has left (`hyp usage` and the pacing panel). It only reads:
// a provider with no pool in pools.toml is listed and stays unpaced.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// providers is every provider listed, whether or not hyp can read its quota.
var providers = []struct{ name, harness string }{
	{"Claude Code", "claude"},
	{"Codex", "codex"},
	{"Antigravity", "agy"},
	{"OpenCode", "opencode"},
}

// ProviderRow is one quota of a provider: a configured pool, a model group, or the provider's
// one unpaced reading.
type ProviderRow struct {
	Provider string // as the operator knows it, "Claude Code"
	Harness  string
	Pool     string // the pool in pools.toml that paces it; "" when nothing does
	Account  string
	Group    string        // the model group, by GroupKey; "" when not stated
	MaxAge   time.Duration // a reading older than this is stale
	Windows  []ProviderWindow
	Reason   string // why nothing is known of this quota; set only without Windows
}

// ProviderWindow is one window of a row. With Missing set it holds no reading at all.
type ProviderWindow struct {
	Name    string
	Missing bool
	Window
}

// Unknown is why the window's use is not known at now, or "" when the reading stands.
func (w ProviderWindow) Unknown(now time.Time) string {
	switch {
	case w.Missing:
		return "no reading of this window"
	case !now.Before(w.ResetsAt):
		return "the window has reset since it was read"
	}
	return ""
}

// Providers lists every provider's quotas from the snapshots under root: a row per pool cfg
// names, and a row per model group last read that no pool names. It writes nothing.
func Providers(root string, cfg Config) []ProviderRow {
	var out []ProviderRow
	for _, pv := range providers {
		base := ProviderRow{Provider: pv.name, Harness: pv.harness, MaxAge: DefaultMaxAge}
		pools := cfg.PoolsForHarness(pv.harness)
		if _, live := LiveSourceFor(pv.harness); !live && PollerFor(pv.harness) == nil && len(pools) == 0 {
			base.Reason = "hyp has no quota source for " + pv.name
			out = append(out, base)
			continue
		}
		groups, gerr := ReadGroups(root, pv.harness)
		if errors.Is(gerr, fs.ErrNotExist) {
			gerr = nil
		}
		named := map[string]bool{}
		for _, p := range pools {
			p = p.withDefaults()
			row := base
			row.Pool, row.Account, row.Group, row.MaxAge = p.Name, p.Account, GroupKey(p.Group), p.MaxAge
			snap, err := Read(root, p.Name)
			seen := maps.Clone(snap.Windows)
			// A group's reading is of the account the harness is signed in as, so it says
			// nothing of a pool that names another account.
			if row.Group != "" && p.Account == "" {
				named[row.Group] = true
				for name, w := range groups[row.Group] {
					if prev, ok := seen[name]; !ok || w.SeenAt.After(prev.SeenAt) {
						if seen == nil {
							seen = map[string]Window{}
						}
						seen[name] = w
					}
				}
			}
			row.fill(seen, err, p.ShortWindow, p.WeeklyWindow)
			out = append(out, row)
		}
		for _, key := range slices.Sorted(maps.Keys(groups)) {
			if !named[key] {
				row := base
				row.Group = key
				row.fill(groups[key], nil, DefaultShortWindow, DefaultWeeklyWindow)
				out = append(out, row)
			}
		}
		if gerr != nil {
			row := base
			row.Reason = "its model groups cannot be read: " + gerr.Error()
			out = append(out, row)
		}
		if len(pools) > 0 || len(groups) > 0 || gerr != nil {
			continue
		}
		// Unpaced: what `hyp usage record` files under the harness's name, unless that name
		// is another harness's pool.
		row := base
		if p, taken := cfg.Pools[pv.harness]; taken {
			row.Reason = fmt.Sprintf("pool %s in pools.toml belongs to %s", pv.harness, p.Harness)
		} else {
			snap, err := Read(root, pv.harness)
			row.fill(snap.Windows, err, DefaultShortWindow, DefaultWeeklyWindow)
		}
		out = append(out, row)
	}
	return out
}

// fill sets the row's windows from the readings seen: the short window, the weekly one, then
// any others. With none it sets why.
func (r *ProviderRow) fill(seen map[string]Window, err error, short, weekly string) {
	if len(seen) == 0 {
		switch {
		case err == nil || errors.Is(err, fs.ErrNotExist):
			r.Reason = "nothing has recorded it; " + recordHint(r.Harness, r.Pool)
		default:
			r.Reason = err.Error()
		}
		return
	}
	names := []string{short, weekly}
	for _, n := range slices.Sorted(maps.Keys(seen)) {
		if n != short && n != weekly {
			names = append(names, n)
		}
	}
	for _, n := range names {
		w, ok := seen[n]
		r.Windows = append(r.Windows, ProviderWindow{Name: n, Missing: !ok, Window: w})
	}
}

func recordHint(harness, pool string) string {
	cmd := "hyp usage record --harness " + harness
	if pool != "" && pool != harness {
		cmd += " --pool " + pool
	}
	if harness == "agy" {
		return "run `" + cmd + " --model <model>`"
	}
	return "run `" + cmd + "` as a Claude Code status line"
}

// groupReading is the file of a harness's last reading of every model group. It is for the
// listing only: the gate reads pools' snapshots.
type groupReading struct {
	Harness string                       `json:"harness"`
	Groups  map[string]map[string]Window `json:"groups"`
}

func groupsPath(root, harness string) (string, error) {
	if !namePat.MatchString(harness) {
		return "", fmt.Errorf("usage: harness name %q is not a lowercase word", harness)
	}
	return filepath.Join(root, "groups-"+harness+".json"), nil
}

func (g groupReading) validate() error {
	for key, windows := range g.Groups {
		if key == "" || key != GroupKey(key) {
			return fmt.Errorf("group name %q is not a group key", key)
		}
		for name, w := range windows {
			if !namePat.MatchString(name) {
				return fmt.Errorf("window name %q is not a lowercase word", name)
			}
			if err := w.Validate(); err != nil {
				return fmt.Errorf("group %s window %s: %w", key, name, err)
			}
		}
	}
	return nil
}

// WriteGroups replaces the harness's reading of its model groups.
func WriteGroups(root, harness string, groups map[string]map[string]Window) error {
	p, err := groupsPath(root, harness)
	if err != nil {
		return err
	}
	g := groupReading{Harness: harness, Groups: groups}
	if err := g.validate(); err != nil {
		return fmt.Errorf("usage: %w", err)
	}
	b, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		return err
	}
	return replaceFile(root, p, append(b, '\n'))
}

// ReadGroups returns the harness's last reading of its model groups. A missing file wraps
// fs.ErrNotExist; a damaged one is an error and returns no group.
func ReadGroups(root, harness string) (map[string]map[string]Window, error) {
	p, err := groupsPath(root, harness)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("usage: %w", err)
	}
	var g groupReading
	if err := json.Unmarshal(b, &g); err != nil {
		return nil, fmt.Errorf("usage: %s does not parse: %w", p, err)
	}
	if g.Harness != harness {
		return nil, fmt.Errorf("usage: %s is for harness %q, not %q", p, g.Harness, harness)
	}
	if err := g.validate(); err != nil {
		return nil, fmt.Errorf("usage: %s: %w", p, err)
	}
	return g.Groups, nil
}
