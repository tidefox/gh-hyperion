package stats

import (
	"fmt"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"io"
	"sort"
	"time"
)

// Shadow verdicts a pool in shadow mode journals in a pace entry (internal/usage/gate.go).
const (
	kindPace           = "pace"
	verdictWouldAllow  = "would_allow"
	verdictWouldRefuse = "would_refuse"
)

// ShadowDecision is one pacing decision of a pool in shadow mode, as journaled.
type ShadowDecision struct {
	Time    time.Time
	Pool    string
	Verdict string
	Reason  string
}

// ShadowStats counts the decisions of pools in shadow mode in the period, per pool.
type ShadowStats struct {
	Pools []ShadowPoolStats `json:"pools,omitempty"`
}

// ShadowPoolStats is one pool's shadow decisions: what its setting would have admitted and
// what it would have refused.
type ShadowPoolStats struct {
	Pool        string `json:"pool"`
	WouldAllow  int    `json:"would_allow"`
	WouldRefuse int    `json:"would_refuse"`
}

// Total is the number of decisions counted for the pool.
func (p ShadowPoolStats) Total() int { return p.WouldAllow + p.WouldRefuse }

// Any reports whether any pool made a shadow decision in the period.
func (s ShadowStats) Any() bool { return len(s.Pools) > 0 }

// extractShadow reads the shadow pace entries of one journal made up to until. An entry of
// another kind, one not marked shadow, or one with an unknown verdict is not a decision.
func extractShadow(entries []journal.Entry, until time.Time) []ShadowDecision {
	var out []ShadowDecision
	for _, e := range entries {
		if e.Kind != kindPace || e.Time.After(until) {
			continue
		}
		if shadow, _ := e.Fields["shadow"].(bool); !shadow {
			continue
		}
		verdict := strField(e.Fields, "verdict")
		if verdict != verdictWouldAllow && verdict != verdictWouldRefuse {
			continue
		}
		out = append(out, ShadowDecision{
			Time:    e.Time,
			Pool:    strField(e.Fields, "pool"),
			Verdict: verdict,
			Reason:  strField(e.Fields, "reason"),
		})
	}
	return out
}

func computeShadow(ds []ShadowDecision, sinceUTC, untilUTC time.Time) ShadowStats {
	by := map[string]*ShadowPoolStats{}
	for _, d := range ds {
		if d.Time.Before(sinceUTC) || d.Time.After(untilUTC) || d.Pool == "" {
			continue
		}
		p := by[d.Pool]
		if p == nil {
			p = &ShadowPoolStats{Pool: d.Pool}
			by[d.Pool] = p
		}
		if d.Verdict == verdictWouldRefuse {
			p.WouldRefuse++
		} else {
			p.WouldAllow++
		}
	}
	var s ShadowStats
	for _, p := range by {
		s.Pools = append(s.Pools, *p)
	}
	sort.Slice(s.Pools, func(i, j int) bool { return s.Pools[i].Pool < s.Pools[j].Pool })
	return s
}

func writeShadow(w io.Writer, s ShadowStats) {
	if !s.Any() {
		return
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Shadow pacing (decisions of pools in shadow mode; every claim was admitted):")
	for _, p := range s.Pools {
		fmt.Fprintf(w, "  %s: %d decisions; would allow %d, would refuse %d\n", p.Pool, p.Total(), p.WouldAllow, p.WouldRefuse)
	}
}
