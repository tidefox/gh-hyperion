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
	"unicode"

	"github.com/BurntSushi/toml"

	"github.com/tidefox/gh-hyperion/internal/driver"
)

// Defaults and file name for host pool configuration ($XDG_CONFIG_HOME/hyperion/pools.toml).
const (
	ConfigFileName      = "pools.toml"
	DefaultPerLane      = 0.07
	DefaultMaxAge       = 10 * time.Minute
	DefaultWeeklyWindow = "seven_day"
	DefaultShortWindow  = "five_hour"
	DefaultWeeklyPeriod = 7 * 24 * time.Hour
	DefaultShortPeriod  = 5 * time.Hour
)

// Pacing modes and governed windows for a pool (ADR 0026).
const (
	ModeGradual = "gradual"
	ModeRace    = "race"
	ModeOff     = "off"

	// WindowWeekly and WindowShort name which quota period a pool's mode governs. The other
	// period keeps its ADR 0013 gate.
	WindowWeekly = "weekly"
	WindowShort  = "short"
)

var (
	knownModes   = []string{ModeGradual, ModeRace, ModeOff}
	knownPeriods = []string{WindowWeekly, WindowShort}
)

// DefaultWindowReset is the default repeating window boundary when a count-paced window omits
// reset: Monday 00:00:00 UTC.
var DefaultWindowReset = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

// WindowBudget is the host-configured count budget for one quota window of a pool (ADR 0013).
// When a harness has no push or poll usage source, Hyperion fills the window's snapshot from
// lane-hours of that harness since the window started, over LaneHours. The operator can
// correct the estimate from the provider's usage page by setting Used and UsedAt (or by
// adjusting LaneHours).
type WindowBudget struct {
	LaneHours float64       `json:"lane_hours"`
	Period    time.Duration `json:"period,omitempty"`
	Reset     time.Time     `json:"reset,omitempty"`
	Used      float64       `json:"used,omitempty"`
	UsedAt    time.Time     `json:"used_at,omitempty"`
}

// knownHarnesses are the harness names a pool may pace: every driver in the registry.
func knownHarnesses() []string { return driver.Names() }

// Pool is one subscription quota pool configured on the host (ADR 0013). A project cannot
// set these numbers; every project on the host draws on the same pools.
type Pool struct {
	Name    string `json:"name"`
	Harness string `json:"harness"`
	// Account names the account whose quota the pool is. A quota belongs to an account, not
	// to a CLI, so two harnesses of one account may share a pool. Empty means the host's
	// default account.
	Account string `json:"account,omitempty"`
	// Group names the model group of the account that the pool is, for a harness that has
	// a quota per group (agy). Empty means the harness has one quota, or the group of the
	// lane's model. It is compared by GroupKey.
	Group         string                  `json:"group,omitempty"`
	WeeklyShare   float64                 `json:"weekly_share"`
	WindowReserve float64                 `json:"window_reserve"`
	PerLane       float64                 `json:"per_lane"`
	MaxAge        time.Duration           `json:"max_age"`
	WeeklyWindow  string                  `json:"weekly_window"`
	ShortWindow   string                  `json:"short_window"`
	WeeklyPeriod  time.Duration           `json:"weekly_period"`
	Windows       map[string]WindowBudget `json:"windows,omitempty"`

	// Mode is how the pool paces claims: gradual (the default), race or off (ADR 0026).
	Mode string `json:"mode,omitempty"`
	// Target is the fraction of the governed period's quota the factory may use. Zero means
	// the default: WeeklyShare for the weekly period, 1 - WindowReserve for the short one.
	Target float64 `json:"target,omitempty"`
	// Window is the period Mode governs: WindowWeekly (the default) or WindowShort.
	Window string `json:"window,omitempty"`
	// Schedule, when set, closes the pool to every mode outside its working hours.
	Schedule *Schedule `json:"schedule,omitempty"`
	// Shadow makes the pool decide as configured, journal the decision and admit the claim
	// anyway (ADR 0026).
	Shadow bool `json:"shadow,omitempty"`
}

// HasCountBudget reports whether p has any count-paced window budgets configured.
func (p Pool) HasCountBudget() bool { return len(p.Windows) > 0 }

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

// PoolFor returns the pool whose harness, account and group match, and whether there is one.
// An empty account or group matches only a pool that names none, so a pool.toml written
// before accounts and groups behaves as before. Account is compared as written and group by
// GroupKey.
func (c Config) PoolFor(harness, account, group string) (Pool, bool) {
	for _, name := range c.Names() {
		p := c.Pools[name]
		if p.Harness == harness && p.Account == account && GroupKey(p.Group) == GroupKey(group) {
			return p, true
		}
	}
	return Pool{}, false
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
	Harness       string                     `toml:"harness"`
	Account       string                     `toml:"account"`
	Group         string                     `toml:"group"`
	WeeklyShare   float64                    `toml:"weekly_share"`
	WindowReserve float64                    `toml:"window_reserve"`
	PerLane       float64                    `toml:"per_lane"`
	MaxAge        string                     `toml:"max_age"`
	WeeklyWindow  string                     `toml:"weekly_window"`
	ShortWindow   string                     `toml:"short_window"`
	WeeklyPeriod  string                     `toml:"weekly_period"`
	Windows       map[string]rawWindowBudget `toml:"windows"`
	Mode          string                     `toml:"mode"`
	Target        float64                    `toml:"target"`
	Window        string                     `toml:"window"`
	Schedule      *rawSchedule               `toml:"schedule"`
	Shadow        bool                       `toml:"shadow"`
}

type rawSchedule struct {
	Days  []string `toml:"days"`
	Start string   `toml:"start"`
	End   string   `toml:"end"`
}

type rawWindowBudget struct {
	LaneHours float64 `toml:"lane_hours"`
	Period    string  `toml:"period"`
	Reset     string  `toml:"reset"`
	Used      float64 `toml:"used"`
	UsedAt    string  `toml:"used_at"`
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
			Shadow:        rp.Shadow,
		}
		if p.Harness == "" {
			problems = append(problems, fmt.Sprintf("%s.harness: required (one of %s)", prefix, strings.Join(knownHarnesses(), ", ")))
		} else if !slices.Contains(knownHarnesses(), p.Harness) {
			problems = append(problems, fmt.Sprintf("%s.harness: unknown harness %q (must be one of %s)", prefix, p.Harness, strings.Join(knownHarnesses(), ", ")))
		}
		if md.IsDefined("pools", name, "account") {
			if a := strings.TrimSpace(rp.Account); a == "" || strings.ContainsFunc(a, unicode.IsControl) {
				problems = append(problems, fmt.Sprintf("%s.account: %q must be a non-empty name without control characters", prefix, rp.Account))
			} else {
				p.Account = a
			}
		}
		if md.IsDefined("pools", name, "group") {
			if GroupKey(rp.Group) == "" {
				problems = append(problems, fmt.Sprintf("%s.group: %q must name a model group (letters or digits)", prefix, rp.Group))
			} else {
				p.Group = strings.TrimSpace(rp.Group)
			}
		}
		if md.IsDefined("pools", name, "mode") {
			if !slices.Contains(knownModes, rp.Mode) {
				problems = append(problems, fmt.Sprintf("%s.mode: unknown mode %q (must be one of %s)", prefix, rp.Mode, strings.Join(knownModes, ", ")))
			} else {
				p.Mode = rp.Mode
			}
		}
		if md.IsDefined("pools", name, "window") {
			if !slices.Contains(knownPeriods, rp.Window) {
				problems = append(problems, fmt.Sprintf("%s.window: unknown window %q (must be one of %s)", prefix, rp.Window, strings.Join(knownPeriods, ", ")))
			} else {
				p.Window = rp.Window
			}
		}
		targetDef := md.IsDefined("pools", name, "target")
		if targetDef {
			if !inUnitRange(rp.Target) || rp.Target == 0 {
				problems = append(problems, fmt.Sprintf("%s.target: %v must be greater than 0 and at most 1", prefix, rp.Target))
			} else {
				p.Target = rp.Target
			}
		}
		if md.IsDefined("pools", name, "schedule") {
			if rp.Schedule == nil {
				problems = append(problems, fmt.Sprintf("%s.schedule: must be a table with days, start and end", prefix))
			} else if sc, err := parseSchedule(*rp.Schedule); err != nil {
				problems = append(problems, fmt.Sprintf("%s.schedule: %v", prefix, err))
			} else {
				p.Schedule = &sc
			}
		}
		weeklyGoverned := p.Window == "" || p.Window == WindowWeekly
		if !md.IsDefined("pools", name, "weekly_share") {
			if targetDef && weeklyGoverned && p.Target > 0 {
				p.WeeklyShare = p.Target
			} else {
				problems = append(problems, fmt.Sprintf("%s.weekly_share: required (between 0 and 1)", prefix))
			}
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
		if len(rp.Windows) > 0 {
			wNames := make([]string, 0, len(rp.Windows))
			for wn := range rp.Windows {
				wNames = append(wNames, wn)
			}
			sort.Strings(wNames)
			p.Windows = make(map[string]WindowBudget, len(rp.Windows))
			for _, wn := range wNames {
				rw := rp.Windows[wn]
				wPrefix := prefix + ".windows." + wn
				if !namePat.MatchString(wn) {
					problems = append(problems, fmt.Sprintf("%s: window name %q is not a lowercase word", wPrefix, wn))
					continue
				}
				wb := WindowBudget{
					LaneHours: rw.LaneHours,
					Reset:     DefaultWindowReset,
				}
				switch wn {
				case p.WeeklyWindow:
					wb.Period = p.WeeklyPeriod
				case p.ShortWindow:
					wb.Period = DefaultShortPeriod
				}
				if !md.IsDefined("pools", name, "windows", wn, "lane_hours") {
					problems = append(problems, fmt.Sprintf("%s.lane_hours: required (must be greater than 0)", wPrefix))
				} else if math.IsNaN(rw.LaneHours) || math.IsInf(rw.LaneHours, 0) || rw.LaneHours <= 0 {
					problems = append(problems, fmt.Sprintf("%s.lane_hours: %v must be greater than 0", wPrefix, rw.LaneHours))
				}
				if md.IsDefined("pools", name, "windows", wn, "period") {
					d, err := time.ParseDuration(strings.TrimSpace(rw.Period))
					if err != nil || d <= 0 {
						problems = append(problems, fmt.Sprintf("%s.period: %q must be a positive duration (e.g. 168h)", wPrefix, rw.Period))
					} else {
						wb.Period = d
					}
				} else if wb.Period == 0 {
					problems = append(problems, fmt.Sprintf("%s.period: required for window %q (e.g. 24h)", wPrefix, wn))
				}
				if md.IsDefined("pools", name, "windows", wn, "reset") {
					ts, err := time.Parse(time.RFC3339, strings.TrimSpace(rw.Reset))
					if err != nil {
						problems = append(problems, fmt.Sprintf("%s.reset: %q must be an RFC3339 timestamp", wPrefix, rw.Reset))
					} else {
						wb.Reset = ts.UTC()
					}
				}
				usedDef := md.IsDefined("pools", name, "windows", wn, "used")
				usedAtDef := md.IsDefined("pools", name, "windows", wn, "used_at")
				if usedDef {
					if !inUnitRange(rw.Used) {
						problems = append(problems, fmt.Sprintf("%s.used: %v must be between 0 and 1", wPrefix, rw.Used))
					} else {
						wb.Used = rw.Used
					}
					if !usedAtDef {
						problems = append(problems, fmt.Sprintf("%s.used_at: required when used is set", wPrefix))
					}
				}
				if usedAtDef {
					if !usedDef {
						problems = append(problems, fmt.Sprintf("%s.used: required when used_at is set", wPrefix))
					}
					ts, err := time.Parse(time.RFC3339, strings.TrimSpace(rw.UsedAt))
					if err != nil {
						problems = append(problems, fmt.Sprintf("%s.used_at: %q must be an RFC3339 timestamp", wPrefix, rw.UsedAt))
					} else {
						wb.UsedAt = ts.UTC()
					}
				}
				p.Windows[wn] = wb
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
	if p.Mode == "" {
		p.Mode = ModeGradual
	}
	if p.Window == "" {
		p.Window = WindowWeekly
	}
	if p.Target == 0 {
		if p.Window == WindowShort {
			p.Target = 1 - p.WindowReserve
		} else {
			p.Target = p.WeeklyShare
		}
	}
	if len(p.Windows) > 0 {
		ws := make(map[string]WindowBudget, len(p.Windows))
		for name, wb := range p.Windows {
			if wb.Period == 0 {
				switch name {
				case p.WeeklyWindow:
					wb.Period = p.WeeklyPeriod
				case p.ShortWindow:
					wb.Period = DefaultShortPeriod
				}
			}
			if wb.Reset.IsZero() {
				wb.Reset = DefaultWindowReset
			}
			ws[name] = wb
		}
		p.Windows = ws
	}
	return p
}

// Schedule is a pool's working hours in the host's time zone (ADR 0026): days of the week
// (every day when empty) and a start and end as "HH:MM". An end before the start runs past
// midnight into the next day. Outside the hours the pool admits nothing, whatever its mode.
type Schedule struct {
	Days  []string `json:"days,omitempty"`
	Start string   `json:"start"`
	End   string   `json:"end"`
}

var scheduleDays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// parseClock reads "HH:MM" as minutes since midnight.
func parseClock(s string) (int, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("%q must be a time of day as HH:MM", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

func parseSchedule(r rawSchedule) (Schedule, error) {
	sc := Schedule{Start: strings.TrimSpace(r.Start), End: strings.TrimSpace(r.End)}
	if sc.Start == "" || sc.End == "" {
		return Schedule{}, errors.New("start and end are required (HH:MM)")
	}
	for _, d := range r.Days {
		sc.Days = append(sc.Days, strings.ToLower(strings.TrimSpace(d)))
	}
	if err := sc.validate(); err != nil {
		return Schedule{}, err
	}
	return sc, nil
}

// validate reports why s is not a usable schedule.
func (s Schedule) validate() error {
	start, err := parseClock(s.Start)
	if err != nil {
		return fmt.Errorf("start: %w", err)
	}
	end, err := parseClock(s.End)
	if err != nil {
		return fmt.Errorf("end: %w", err)
	}
	if start == end {
		return fmt.Errorf("start and end are both %q; the pool would never open or never close", s.Start)
	}
	for _, d := range s.Days {
		if !slices.Contains(scheduleDays, d) {
			return fmt.Errorf("days: unknown day %q (use %s)", d, strings.Join(scheduleDays, ", "))
		}
	}
	return nil
}

// Open reports whether now (in its own time zone, which callers take from the host clock)
// falls inside the schedule. A nil schedule is always open. An invalid one is an error and
// callers treat it as closed.
func (s *Schedule) Open(now time.Time) (bool, error) {
	if s == nil {
		return true, nil
	}
	if err := s.validate(); err != nil {
		return false, err
	}
	start, _ := parseClock(s.Start)
	end, _ := parseClock(s.End)
	onDay := func(d time.Weekday) bool {
		return len(s.Days) == 0 || slices.Contains(s.Days, scheduleDays[d])
	}
	mins := now.Hour()*60 + now.Minute()
	today := now.Weekday()
	if start < end {
		return onDay(today) && mins >= start && mins < end, nil
	}
	// Past midnight: the evening part belongs to today, the morning part to yesterday.
	if mins >= start && onDay(today) {
		return true, nil
	}
	return mins < end && onDay((today+6)%7), nil
}

// String is the schedule as it appears in a refusal.
func (s Schedule) String() string {
	days := "every day"
	if len(s.Days) > 0 {
		days = strings.Join(s.Days, ",")
	}
	return fmt.Sprintf("%s %s-%s", days, s.Start, s.End)
}
