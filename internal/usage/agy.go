package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tidefox/gh-hyperion/internal/driver"
)

// AgySource is the Source of a reading taken from `agy usage --json`.
const AgySource = "agy-usage"

const (
	maxAgyOutput   = 1 << 20
	agyPollTimeout = 15 * time.Second
	agyShortPeriod = 5 * time.Hour
)

func init() {
	RegisterPoller("agy", PollAgy)
	RegisterGroupPoller("agy", PollAgyGroups)
}

// PollAgy runs `agy usage --json` and parses the quota windows for the model group that holds
// model, seen at now. A failing command or unparseable response returns an error and writes
// nothing.
func PollAgy(ctx context.Context, model string, now time.Time) (map[string]Window, error) {
	out, err := runAgyUsage(ctx)
	if err != nil {
		return nil, err
	}
	return ParseAgy(out, model, now)
}

// PollAgyAll runs `agy usage --json` once and returns both the windows of the model group
// that holds model, as PollAgy does, and those of every group, as PollAgyGroups does. err is
// about the first; groups is nil when they cannot all be read, which alone is not an error.
func PollAgyAll(ctx context.Context, model string, now time.Time) (windows map[string]Window, groups map[string]map[string]Window, err error) {
	out, err := runAgyUsage(ctx)
	if err != nil {
		return nil, nil, err
	}
	if all, gerr := ParseAgyGroups(bytes.NewReader(out.Bytes()), now); gerr == nil {
		groups = all
	}
	windows, err = ParseAgy(out, model, now)
	return windows, groups, err
}

// PollAgyGroups runs `agy usage --json` once and parses the quota windows of every model
// group it reports, by GroupKey of the group's name, seen at now. A failing command or an
// unparseable response returns an error and writes nothing.
func PollAgyGroups(ctx context.Context, now time.Time) (map[string]map[string]Window, error) {
	out, err := runAgyUsage(ctx)
	if err != nil {
		return nil, err
	}
	return ParseAgyGroups(out, now)
}

func runAgyUsage(ctx context.Context) (*bytes.Buffer, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, agyPollTimeout)
	defer cancel()

	argv := driver.Agy{}.UsagePoll()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 200 {
			msg = msg[:200] + "..."
		}
		if msg != "" {
			return nil, fmt.Errorf("agy usage --json: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("agy usage --json: %w", err)
	}
	return &stdout, nil
}

type agyBucket struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Description       string   `json:"description"`
	Window            string   `json:"window"`
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetTime         string   `json:"reset_time"`
}

type agyGroup struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Models      []string    `json:"models"`
	Buckets     []agyBucket `json:"buckets"`
}

type agyUsageOutput struct {
	Status  string `json:"status"`
	Error   string `json:"error"`
	Command *struct {
		Name string `json:"name"`
		Data *struct {
			Groups []agyGroup `json:"groups"`
		} `json:"data"`
	} `json:"command"`
	Groups []agyGroup `json:"groups"`
}

// ParseAgy reads the JSON emitted by `agy usage --json` and returns the normalized quota
// windows for the model group that holds model, seen at now.
//
// Bucket window names map to the snapshot's standard names ("weekly" -> "seven_day",
// "5h" -> "five_hour"), and remaining_fraction is inverted to used = 1 - remaining_fraction.
// An unused bucket (remaining_fraction == 1) may omit reset_time; its reset time is set one
// window period after now so the gate records a fresh zero-use window. Any active bucket
// (remaining_fraction < 1) without a valid RFC 3339 reset_time is an error.
func ParseAgy(r io.Reader, model string, now time.Time) (map[string]Window, error) {
	groups, err := readAgyGroups(r)
	if err != nil {
		return nil, err
	}
	group, err := selectAgyGroup(groups, model)
	if err != nil {
		return nil, err
	}
	return group.windows(now)
}

// ParseAgyGroups reads the JSON emitted by `agy usage --json` and returns the normalized
// quota windows of every model group it reports, keyed by GroupKey of the group's name, so
// each group can be filed to the pool that names it. Windows are normalized as in ParseAgy.
// A group that cannot be read, or two groups with the same key, make the whole reading an
// error: a partial reading is not filed.
func ParseAgyGroups(r io.Reader, now time.Time) (map[string]map[string]Window, error) {
	groups, err := readAgyGroups(r)
	if err != nil {
		return nil, err
	}
	out := make(map[string]map[string]Window, len(groups))
	for _, g := range groups {
		key := GroupKey(g.Name)
		if key == "" {
			return nil, errors.New("agy usage: a model group has no name")
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("agy usage: two model groups are named %q", key)
		}
		ws, err := g.windows(now)
		if err != nil {
			return nil, err
		}
		out[key] = ws
	}
	return out, nil
}

// GroupKey is the form of a model group's name that a pool's group is compared by: lowercase
// words joined by "-", so "Gemini Models" and "gemini-models" name the same group.
func GroupKey(name string) string { return strings.Join(normTokens(name), "-") }

func readAgyGroups(r io.Reader) ([]agyGroup, error) {
	var in agyUsageOutput
	if err := json.NewDecoder(io.LimitReader(r, maxAgyOutput)).Decode(&in); err != nil {
		return nil, fmt.Errorf("agy usage JSON: %w", err)
	}
	if in.Status != "" && !strings.EqualFold(in.Status, "SUCCESS") {
		if msg := strings.TrimSpace(in.Error); msg != "" {
			return nil, fmt.Errorf("agy usage status %s: %s", in.Status, msg)
		}
		return nil, fmt.Errorf("agy usage status %s", in.Status)
	}
	var groups []agyGroup
	if in.Command != nil {
		if in.Command.Name != "" && in.Command.Name != "usage" {
			return nil, fmt.Errorf("agy usage JSON: unexpected command %q", in.Command.Name)
		}
		if in.Command.Data != nil {
			groups = in.Command.Data.Groups
		}
	} else if len(in.Groups) > 0 {
		groups = in.Groups
	}
	if len(groups) == 0 {
		return nil, errors.New("agy usage JSON: no model groups")
	}
	return groups, nil
}

func (group agyGroup) windows(now time.Time) (map[string]Window, error) {
	if len(group.Buckets) == 0 {
		return nil, fmt.Errorf("agy usage: group %q has no buckets", group.Name)
	}
	out := make(map[string]Window, len(group.Buckets))
	for i, b := range group.Buckets {
		winName, err := agyWindowName(b.Window)
		if err != nil {
			return nil, fmt.Errorf("agy usage: group %q bucket %d: %w", group.Name, i, err)
		}
		if _, dup := out[winName]; dup {
			return nil, fmt.Errorf("agy usage: group %q has duplicate window %q", group.Name, winName)
		}
		w, err := b.window(winName, now)
		if err != nil {
			return nil, fmt.Errorf("agy usage: group %q window %s: %w", group.Name, winName, err)
		}
		out[winName] = w
	}
	return out, nil
}

func agyWindowName(raw string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	switch name {
	case "weekly", "7d", DefaultWeeklyWindow:
		return DefaultWeeklyWindow, nil
	case "5h", DefaultShortWindow:
		return DefaultShortWindow, nil
	case "":
		return "", errors.New("missing window name")
	default:
		if !namePat.MatchString(name) {
			return "", fmt.Errorf("window %q is not a valid window name", raw)
		}
		return name, nil
	}
}

func (b agyBucket) window(winName string, now time.Time) (Window, error) {
	if b.RemainingFraction == nil {
		return Window{}, errors.New("needs remaining_fraction")
	}
	rem := *b.RemainingFraction
	if math.IsNaN(rem) || math.IsInf(rem, 0) || rem < 0 || rem > 1 {
		return Window{}, fmt.Errorf("remaining_fraction %v is not between 0 and 1", rem)
	}
	used := 1 - rem
	if used < 0 {
		used = 0
	} else if used > 1 {
		used = 1
	}

	rt := strings.TrimSpace(b.ResetTime)
	var resetsAt time.Time
	if rt != "" {
		parsed, err := time.Parse(time.RFC3339Nano, rt)
		if err != nil || parsed.IsZero() {
			return Window{}, fmt.Errorf("invalid reset_time %q", b.ResetTime)
		}
		resetsAt = parsed.UTC()
	} else if rem == 1 {
		switch winName {
		case DefaultWeeklyWindow:
			resetsAt = now.UTC().Add(DefaultWeeklyPeriod)
		case DefaultShortWindow:
			resetsAt = now.UTC().Add(agyShortPeriod)
		default:
			return Window{}, errors.New("missing reset_time")
		}
	} else {
		return Window{}, errors.New("missing reset_time")
	}
	return Window{Used: used, ResetsAt: resetsAt, SeenAt: now.UTC(), Source: AgySource}, nil
}

var effortTokens = map[string]bool{
	"none":   true,
	"low":    true,
	"medium": true,
	"high":   true,
	"xhigh":  true,
	"max":    true,
}

var groupNameStopwords = map[string]bool{
	"model":  true,
	"models": true,
	"and":    true,
	"the":    true,
	"group":  true,
	"within": true,
	"this":   true,
}

func selectAgyGroup(groups []agyGroup, model string) (agyGroup, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		if len(groups) == 1 {
			return groups[0], nil
		}
		return agyGroup{}, fmt.Errorf("agy usage: model is required when agy reports multiple groups (%s)", agyGroupNames(groups))
	}

	modelTokens := normTokens(model)
	if len(modelTokens) == 0 {
		return agyGroup{}, fmt.Errorf("agy usage: invalid model %q", model)
	}
	baseTokens := stripEffort(modelTokens)

	tiers := []func(g agyGroup) bool{
		// Tier 1: explicit models array if provided.
		func(g agyGroup) bool {
			for _, m := range g.Models {
				if strings.EqualFold(strings.TrimSpace(m), model) {
					return true
				}
				mt := normTokens(m)
				if len(mt) > 0 && (slices.Equal(mt, modelTokens) || slices.Equal(mt, baseTokens)) {
					return true
				}
			}
			return false
		},
		// Tier 2: exact normalized match against an entry listed in the group's description.
		func(g agyGroup) bool {
			for _, et := range agyDescriptionEntries(g.Description) {
				if slices.Equal(et, modelTokens) || slices.Equal(et, baseTokens) {
					return true
				}
			}
			return false
		},
		// Tier 3: contiguous subslice or multi-token prefix match against a description entry
		// (for example, "Orchestrator (Neon)" inside "gemini-pro-orchestrator-neon").
		func(g agyGroup) bool {
			for _, et := range agyDescriptionEntries(g.Description) {
				if containsTokenSlice(modelTokens, et) || containsTokenSlice(baseTokens, et) {
					return true
				}
				if len(baseTokens) >= 2 && len(et) >= 2 && (hasTokenPrefix(baseTokens, et) || hasTokenPrefix(et, baseTokens)) {
					return true
				}
			}
			return false
		},
		// Tier 4: leading model family token matches a non-generic token in the group name
		// (for example, "gemini" in "Gemini Models", "gpt" in "Claude and GPT models").
		func(g agyGroup) bool {
			family := modelTokens[0]
			if groupNameStopwords[family] {
				return false
			}
			for _, nt := range normTokens(g.Name) {
				if !groupNameStopwords[nt] && nt == family {
					return true
				}
			}
			return false
		},
	}

	for _, match := range tiers {
		var matched []agyGroup
		for _, g := range groups {
			if match(g) {
				matched = append(matched, g)
			}
		}
		if len(matched) == 1 {
			return matched[0], nil
		}
		if len(matched) > 1 {
			return agyGroup{}, fmt.Errorf("agy usage: model %q matches multiple groups (%s)", model, agyGroupNames(matched))
		}
	}
	return agyGroup{}, fmt.Errorf("agy usage: no model group holds %q (groups: %s)", model, agyGroupNames(groups))
}

func agyDescriptionEntries(desc string) [][]string {
	if desc == "" {
		return nil
	}
	if _, after, ok := strings.Cut(desc, ":"); ok {
		desc = after
	}
	parts := strings.Split(desc, ",")
	out := make([][]string, 0, len(parts))
	for _, p := range parts {
		if toks := normTokens(p); len(toks) > 0 {
			out = append(out, toks)
		}
	}
	return out
}

func agyGroupNames(groups []agyGroup) string {
	names := make([]string, len(groups))
	for i, g := range groups {
		names[i] = g.Name
	}
	return strings.Join(names, ", ")
}

func normTokens(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func stripEffort(tokens []string) []string {
	if len(tokens) > 1 && effortTokens[tokens[len(tokens)-1]] {
		return tokens[:len(tokens)-1]
	}
	return tokens
}

func containsTokenSlice(haystack, needle []string) bool {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return false
	}
	for i := 0; i <= len(haystack)-len(needle); i++ {
		if slices.Equal(haystack[i:i+len(needle)], needle) {
			return true
		}
	}
	return false
}

func hasTokenPrefix(tokens, prefix []string) bool {
	return len(prefix) <= len(tokens) && slices.Equal(tokens[:len(prefix)], prefix)
}
