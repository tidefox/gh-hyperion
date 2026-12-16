package usage

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Defaults and file name for host pool configuration ($XDG_CONFIG_HOME/hyperion/pools.toml).
const (
	ConfigFileName      = "pools.toml"
	DefaultPerLane      = 0.07
	DefaultMaxAge       = 10 * time.Minute
	DefaultWeeklyWindow = "seven_day"
	DefaultShortWindow  = "five_hour"
	DefaultWeeklyPeriod = 7 * 24 * time.Hour
)

// knownHarnesses are the harness names a pool may pace.
var knownHarnesses = []string{"claude", "agy"}

// Pool is one subscription quota pool configured on the host (ADR 0013). A project cannot
// set these numbers; every project on the host draws on the same pools.
type Pool struct {
	Name          string        `json:"name"`
	Harness       string        `json:"harness"`
	WeeklyShare   float64       `json:"weekly_share"`
	WindowReserve float64       `json:"window_reserve"`
	PerLane       float64       `json:"per_lane"`
	MaxAge        time.Duration `json:"max_age"`
	WeeklyWindow  string        `json:"weekly_window"`
	ShortWindow   string        `json:"short_window"`
	WeeklyPeriod  time.Duration `json:"weekly_period"`
}

// Config is the host's set of configured quota pools, keyed by pool name. An empty Config
// means no pool is configured and claims run unpaced.
type Config struct {
	Pools map[string]Pool
}

// Names returns every configured pool name in sorted order.
func (c Config) Names() []string {
	names := make([]string, 0, len(c.Pools))
	for name := range c.Pools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// PoolsForHarness returns the pools configured for harness, sorted by pool name.
func (c Config) PoolsForHarness(harness string) []Pool {
	var out []Pool
	for _, name := range c.Names() {
		if p := c.Pools[name]; p.Harness == harness {
			out = append(out, p)
		}
	}
	return out
}

// DefaultConfigDir is $XDG_CONFIG_HOME/hyperion (when absolute), else ~/.config/hyperion.
func DefaultConfigDir() (string, error) {
	if d := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "hyperion"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("usage: no config directory: %w", err)
	}
	return filepath.Join(home, ".config", "hyperion"), nil
}

// ConfigPath returns the pools config file under dir (or DefaultConfigDir when dir is empty).
func ConfigPath(dir string) (string, error) {
	if dir == "" {
		var err error
		if dir, err = DefaultConfigDir(); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, ConfigFileName), nil
}

// LoadConfig reads and validates pools.toml from dir (or DefaultConfigDir when dir is empty).
// A missing file is not an error: no pool configured means claims are unpaced. A file that
// exists but cannot be read, parsed or validated is an error, never a silent fallback.
func LoadConfig(dir string) (Config, error) {
	path, err := ConfigPath(dir)
	if err != nil {
		return Config{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("usage: read %s: %w", path, err)
	}
	return ParseConfig(data, path)
}

type rawConfig struct {
	Pools map[string]rawPool `toml:"pools"`
}

type rawPool struct {
	Harness       string  `toml:"harness"`
	WeeklyShare   float64 `toml:"weekly_share"`
	WindowReserve float64 `toml:"window_reserve"`
	PerLane       float64 `toml:"per_lane"`
	MaxAge        string  `toml:"max_age"`
	WeeklyWindow  string  `toml:"weekly_window"`
	ShortWindow   string  `toml:"short_window"`
	WeeklyPeriod  string  `toml:"weekly_period"`
}

// ParseConfig decodes and validates a pools.toml file. Unknown keys and out-of-range values
// are errors so a misspelling cannot silently disable pacing.
func ParseConfig(data []byte, path string) (Config, error) {
	var raw rawConfig
	md, err := toml.Decode(string(data), &raw)
	if err != nil {
		return Config{}, fmt.Errorf("usage: %s: %w", path, err)
	}
	var problems []string
	for _, k := range md.Undecoded() {
		problems = append(problems, fmt.Sprintf("%s: unknown key", k.String()))
	}
	names := make([]string, 0, len(raw.Pools))
	for name := range raw.Pools {
		names = append(names, name)
	}
	sort.Strings(names)

	pools := make(map[string]Pool, len(raw.Pools))
	for _, name := range names {
		rp := raw.Pools[name]
		prefix := "pools." + name
		if !namePat.MatchString(name) {
			problems = append(problems, fmt.Sprintf("%s: pool name %q is not a lowercase word (letters, digits, . _ -)", prefix, name))
			continue
		}
		p := Pool{
			Name:          name,
			Harness:       rp.Harness,
			WeeklyShare:   rp.WeeklyShare,
			WindowReserve: rp.WindowReserve,
			PerLane:       DefaultPerLane,
			MaxAge:        DefaultMaxAge,
			WeeklyWindow:  DefaultWeeklyWindow,
			ShortWindow:   DefaultShortWindow,
			WeeklyPeriod:  DefaultWeeklyPeriod,
		}
		if p.Harness == "" {
			problems = append(problems, fmt.Sprintf("%s.harness: required (one of %s)", prefix, strings.Join(knownHarnesses, ", ")))
		} else if !slices.Contains(knownHarnesses, p.Harness) {
			problems = append(problems, fmt.Sprintf("%s.harness: unknown harness %q (must be one of %s)", prefix, p.Harness, strings.Join(knownHarnesses, ", ")))
		}
		if !md.IsDefined("pools", name, "weekly_share") {
			problems = append(problems, fmt.Sprintf("%s.weekly_share: required (between 0 and 1)", prefix))
		} else if !inUnitRange(p.WeeklyShare) {
			problems = append(problems, fmt.Sprintf("%s.weekly_share: %v must be between 0 and 1", prefix, p.WeeklyShare))
		}
		if !md.IsDefined("pools", name, "window_reserve") {
			problems = append(problems, fmt.Sprintf("%s.window_reserve: required (between 0 and 1)", prefix))
		} else if !inUnitRange(p.WindowReserve) {
			problems = append(problems, fmt.Sprintf("%s.window_reserve: %v must be between 0 and 1", prefix, p.WindowReserve))
		}
		if md.IsDefined("pools", name, "per_lane") {
			if math.IsNaN(rp.PerLane) || math.IsInf(rp.PerLane, 0) || rp.PerLane <= 0 || rp.PerLane > 1 {
				problems = append(problems, fmt.Sprintf("%s.per_lane: %v must be greater than 0 and at most 1", prefix, rp.PerLane))
			} else {
				p.PerLane = rp.PerLane
			}
		}
		if md.IsDefined("pools", name, "max_age") {
			d, err := time.ParseDuration(strings.TrimSpace(rp.MaxAge))
			if err != nil || d <= 0 {
				problems = append(problems, fmt.Sprintf("%s.max_age: %q must be a positive duration (e.g. 10m)", prefix, rp.MaxAge))
			} else {
				p.MaxAge = d
			}
		}
		if md.IsDefined("pools", name, "weekly_window") {
			if !namePat.MatchString(rp.WeeklyWindow) {
				problems = append(problems, fmt.Sprintf("%s.weekly_window: %q is not a lowercase word", prefix, rp.WeeklyWindow))
			} else {
				p.WeeklyWindow = rp.WeeklyWindow
			}
		}
		if md.IsDefined("pools", name, "short_window") {
			if !namePat.MatchString(rp.ShortWindow) {
				problems = append(problems, fmt.Sprintf("%s.short_window: %q is not a lowercase word", prefix, rp.ShortWindow))
			} else {
				p.ShortWindow = rp.ShortWindow
			}
		}
		if md.IsDefined("pools", name, "weekly_period") {
			d, err := time.ParseDuration(strings.TrimSpace(rp.WeeklyPeriod))
			if err != nil || d <= 0 {
				problems = append(problems, fmt.Sprintf("%s.weekly_period: %q must be a positive duration (e.g. 168h)", prefix, rp.WeeklyPeriod))
			} else {
				p.WeeklyPeriod = d
			}
		}
		pools[name] = p
	}
	if len(problems) > 0 {
		return Config{}, fmt.Errorf("usage: %s:\n  %s", path, strings.Join(problems, "\n  "))
	}
	return Config{Pools: pools}, nil
}

func inUnitRange(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1
}

// withDefaults returns a copy of p with omitted optional fields filled in, so callers
// constructing a Pool directly in Go get the same defaults as ParseConfig.
func (p Pool) withDefaults() Pool {
	if p.PerLane == 0 {
		p.PerLane = DefaultPerLane
	}
	if p.MaxAge == 0 {
		p.MaxAge = DefaultMaxAge
	}
	if p.WeeklyWindow == "" {
		p.WeeklyWindow = DefaultWeeklyWindow
	}
	if p.ShortWindow == "" {
		p.ShortWindow = DefaultShortWindow
	}
	if p.WeeklyPeriod == 0 {
		p.WeeklyPeriod = DefaultWeeklyPeriod
	}
	return p
}
