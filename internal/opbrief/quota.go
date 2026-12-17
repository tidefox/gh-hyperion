package opbrief

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/usage"
)

// gateEps matches internal/usage's boundary epsilon so headroom agrees with gate checks.
const gateEps = 1e-9

// QuotaSummary is the operator brief's view of host subscription quota pacing.
// Unpaced is true when no host quota pool is configured.
type QuotaSummary struct {
	Unpaced bool        `json:"unpaced"`
	Pools   []PoolQuota `json:"pools"`
}

// PoolQuota is one configured pool's quota line, lane headroom and gate state.
type PoolQuota struct {
	Pool     string        `json:"pool"`
	Harness  string        `json:"harness"`
	Running  int           `json:"running"`
	Allowed  bool          `json:"allowed"`
	Headroom int           `json:"headroom"`
	Stale    bool          `json:"stale,omitempty"`
	StaleAge string        `json:"stale_age,omitempty"`
	Missing  bool          `json:"missing,omitempty"`
	Line     string        `json:"line"`
	Closed   string        `json:"closed,omitempty"`
	Windows  []WindowQuota `json:"windows"`
}

// WindowQuota is one window of a pool as summarised for the brief.
type WindowQuota struct {
	Window      string  `json:"window"`
	Label       string  `json:"label"`
	Gate        string  `json:"gate"`
	Allowed     bool    `json:"allowed"`
	Missing     bool    `json:"missing,omitempty"`
	Stale       bool    `json:"stale,omitempty"`
	Age         string  `json:"age,omitempty"`
	Used        float64 `json:"used"`
	Limit       float64 `json:"limit"`
	PaceDelta   float64 `json:"pace_delta,omitempty"`
	PaceText    string  `json:"pace_text,omitempty"`
	ResetsAt    string  `json:"resets_at,omitempty"`
	ResetPassed bool    `json:"reset_passed,omitempty"`
	Headroom    int     `json:"headroom"`
}

// SummarizeQuotas turns evaluated host pool checks into the brief's per-pool lines, lane
// headroom and closed-gate notices. Empty checks means no pool is configured (unpaced).
func SummarizeQuotas(checks []usage.PoolCheck) QuotaSummary {
	if len(checks) == 0 {
		return QuotaSummary{Unpaced: true, Pools: []PoolQuota{}}
	}
	pools := make([]PoolQuota, 0, len(checks))
	for _, c := range checks {
		pools = append(pools, summarizePool(c))
	}
	return QuotaSummary{Unpaced: false, Pools: pools}
}

func summarizePool(c usage.PoolCheck) PoolQuota {
	pq := PoolQuota{
		Pool:    c.Pool.Name,
		Harness: c.Pool.Harness,
		Running: c.Running,
		Allowed: c.Allowed,
		Windows: make([]WindowQuota, 0, len(c.Windows)),
	}

	headroom := -1
	var maxStaleAge time.Duration
	for _, w := range c.Windows {
		wq := summarizeWindow(c.Pool, w, c.Running)
		pq.Windows = append(pq.Windows, wq)
		if w.Missing {
			pq.Missing = true
		}
		if w.Stale {
			pq.Stale = true
			if w.Age > maxStaleAge {
				maxStaleAge = w.Age
			}
		}
		if headroom < 0 || wq.Headroom < headroom {
			headroom = wq.Headroom
		}
	}
	if !c.Allowed || headroom < 0 {
		headroom = 0
	}
	pq.Headroom = headroom
	if pq.Stale {
		pq.StaleAge = shortAge(maxStaleAge)
	}

	pq.Line = formatPoolLine(c, pq)
	if !c.Allowed {
		pq.Closed = formatPoolClosed(c, pq)
	}
	return pq
}

func summarizeWindow(p usage.Pool, w usage.WindowCheck, running int) WindowQuota {
	wq := WindowQuota{
		Window:      w.Window,
		Label:       windowLabel(w.Window),
		Gate:        string(w.Gate),
		Allowed:     w.Allowed,
		Missing:     w.Missing,
		Stale:       w.Stale,
		Used:        w.Used,
		Limit:       w.Limit,
		ResetPassed: w.ResetPassed,
		Headroom:    windowHeadroom(p, w, running),
	}
	if !w.Missing {
		wq.Age = shortAge(w.Age)
		if !w.ResetsAt.IsZero() {
			wq.ResetsAt = w.ResetsAt.UTC().Format(time.RFC3339)
		}
		if w.Gate == usage.GateWeeklyPace {
			wq.PaceDelta = w.Used - w.Limit
			wq.PaceText = paceText(w.Used, w.Limit)
		}
	}
	return wq
}

func windowHeadroom(p usage.Pool, w usage.WindowCheck, running int) int {
	if !w.Allowed || w.Missing || w.Stale {
		return 0
	}
	if running < 0 {
		running = 0
	}
	perLane := p.PerLane
	if perLane <= 0 {
		perLane = usage.DefaultPerLane
	}
	rem := w.Limit - w.Used
	if rem < -gateEps {
		return 0
	}
	totalFit := int(math.Floor((rem + gateEps) / perLane))
	if totalFit <= running {
		return 0
	}
	return totalFit - running
}

func formatPoolLine(c usage.PoolCheck, pq PoolQuota) string {
	if snapProblem := wholeSnapshotProblem(c); snapProblem != "" {
		return fmt.Sprintf("%s: %s, %s", pq.Pool, snapProblem, headroomText(pq.Headroom, pq.Allowed))
	}
	parts := make([]string, 0, len(pq.Windows)+1)
	for _, w := range pq.Windows {
		parts = append(parts, formatWindowPart(w))
	}
	parts = append(parts, headroomText(pq.Headroom, pq.Allowed))
	return fmt.Sprintf("%s: %s", pq.Pool, strings.Join(parts, ", "))
}

func formatWindowPart(w WindowQuota) string {
	if w.Missing {
		return w.Label + " missing reading"
	}
	meta := make([]string, 0, 3)
	if w.PaceText != "" {
		meta = append(meta, w.PaceText)
	}
	if w.Stale {
		meta = append(meta, "stale "+w.Age+" old")
	}
	switch {
	case w.Gate == string(usage.GateWindowReserve) && w.ResetPassed:
		meta = append(meta, "reset passed")
	case w.ResetsAt != "":
		meta = append(meta, "resets "+w.ResetsAt)
	}
	if len(meta) == 0 {
		return fmt.Sprintf("%s %s", w.Label, formatPct(w.Used))
	}
	return fmt.Sprintf("%s %s (%s)", w.Label, formatPct(w.Used), strings.Join(meta, ", "))
}

func formatPoolClosed(c usage.PoolCheck, pq PoolQuota) string {
	const prefix = "claims wait, nothing is broken; "
	if snapProblem := wholeSnapshotProblem(c); snapProblem != "" {
		return prefix + snapProblem
	}
	reasons := make([]string, 0, len(pq.Windows))
	for _, w := range pq.Windows {
		if w.Allowed {
			continue
		}
		reasons = append(reasons, formatClosedWindow(w))
	}
	if len(reasons) == 0 {
		return prefix + "quota gate closed"
	}
	return prefix + strings.Join(reasons, "; ")
}

func formatClosedWindow(w WindowQuota) string {
	switch {
	case w.Missing:
		return w.Label + " missing reading"
	case w.Stale:
		if w.ResetsAt != "" {
			return fmt.Sprintf("%s stale (%s old), resets %s", w.Label, w.Age, w.ResetsAt)
		}
		return fmt.Sprintf("%s stale (%s old)", w.Label, w.Age)
	case w.Gate == string(usage.GateWindowReserve) && w.ResetPassed:
		return fmt.Sprintf("%s closed, reset passed", w.Gate)
	case w.ResetsAt != "":
		return fmt.Sprintf("%s closed, resets %s", w.Gate, w.ResetsAt)
	default:
		return fmt.Sprintf("%s closed", w.Gate)
	}
}

// wholeSnapshotProblem returns a single snapshot-level reason when every window failed
// because the pool's snapshot file itself was missing or unreadable.
func wholeSnapshotProblem(c usage.PoolCheck) string {
	if len(c.Windows) == 0 {
		return ""
	}
	for _, w := range c.Windows {
		if !w.Missing {
			return ""
		}
	}
	switch {
	case strings.Contains(c.Reason, "missing usage snapshot"):
		return "missing usage snapshot"
	case strings.Contains(c.Reason, "unreadable usage snapshot"):
		return "unreadable usage snapshot"
	default:
		return ""
	}
}

func windowLabel(name string) string {
	switch name {
	case usage.DefaultWeeklyWindow:
		return "week"
	case usage.DefaultShortWindow:
		return "5h"
	default:
		return name
	}
}

func paceText(used, limit float64) string {
	delta := used - limit
	pct := formatPct(math.Abs(delta))
	if pct == "0%" {
		return "on pace"
	}
	if delta < 0 {
		return pct + " behind pace"
	}
	return pct + " ahead of pace"
}

func headroomText(n int, allowed bool) string {
	unit := "lanes"
	if n == 1 {
		unit = "lane"
	}
	s := fmt.Sprintf("%d %s of headroom", n, unit)
	if !allowed {
		s += " (closed)"
	}
	return s
}

func formatPct(v float64) string {
	if v == 0 {
		return "0%"
	}
	s := fmt.Sprintf("%.1f", v*100)
	if s == "-0.0" {
		return "0%"
	}
	return strings.TrimSuffix(s, ".0") + "%"
}

func shortAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return d.Round(time.Second).String()
	}
	s := strings.TrimSuffix(d.Round(time.Minute).String(), "0s")
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
