package usage

import (
	"encoding/json"
	"fmt"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// A headless lane's cost is measured, not estimated: each turn's result event says what its
// session has spent so far, and the turn's own spend is that less what the turn before said.

const (
	// KindHeadlessTurn is the journal entry that starts a headless turn.
	KindHeadlessTurn = "headless_turn"
	// KindTurnUsage is what one headless turn spent (TurnUsage). A turn that printed no
	// result, as a killed one does, has none.
	KindTurnUsage = "headless_usage"
)

// Where a LaneCost's figures come from.
const (
	CostEstimate = "estimate" // the drop in the pool's quota over the lane, others' sessions included
	CostTurns    = "turns"    // the sum of the lane's headless turns
)

// Tokens counts tokens by what they cost.
type Tokens struct {
	Input      int64 `json:"input"`
	CacheWrite int64 `json:"cache_write"`
	CacheRead  int64 `json:"cache_read"`
	Output     int64 `json:"output"`
}

// Add is t and o together.
func (t Tokens) Add(o Tokens) Tokens {
	return Tokens{t.Input + o.Input, t.CacheWrite + o.CacheWrite, t.CacheRead + o.CacheRead, t.Output + o.Output}
}

func (t Tokens) sub(o Tokens) Tokens {
	return Tokens{t.Input - o.Input, t.CacheWrite - o.CacheWrite, t.CacheRead - o.CacheRead, t.Output - o.Output}
}

func (t Tokens) String() string {
	return fmt.Sprintf("in %s, cache write %s, cache read %s, out %s",
		shortCount(t.Input), shortCount(t.CacheWrite), shortCount(t.CacheRead), shortCount(t.Output))
}

func shortCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

// TurnUsage is one headless turn's spend, and the session totals it was taken from. CostUSD
// is the CLI's own estimate at list price, not a bill.
type TurnUsage struct {
	Session string `json:"session"`
	Tokens
	CostUSD      float64 `json:"cost_usd"`
	Total        Tokens  `json:"session_total"`
	TotalCostUSD float64 `json:"session_cost_usd"`
}

// NewTurnUsage is the spend of a turn of session whose result reported total and totalUSD:
// those less the totals of the session's previous turn in entries. A turn that did not resume
// the session has nothing before it. Totals that went down were not carried over (a CLI that
// saved none when it last exited, or one older than 2.1.277), so they are the turn's own.
func NewTurnUsage(entries []journal.Entry, session string, resumed bool, total Tokens, totalUSD float64) TurnUsage {
	u := TurnUsage{Session: session, Tokens: total, CostUSD: totalUSD, Total: total, TotalCostUSD: totalUSD}
	if !resumed {
		return u
	}
	for i := len(entries) - 1; i >= 0; i-- {
		prev, ok := turnUsage(entries[i])
		if !ok || prev.Session != session {
			continue
		}
		d := total.sub(prev.Total)
		cost := totalUSD - prev.TotalCostUSD
		if d.Input >= 0 && d.CacheWrite >= 0 && d.CacheRead >= 0 && d.Output >= 0 && cost > -1e-9 {
			u.Tokens, u.CostUSD = d, roundCost(max(cost, 0))
		}
		break
	}
	return u
}

// Fields is u as a journal entry's fields.
func (u TurnUsage) Fields() map[string]any {
	var m map[string]any
	b, err := json.Marshal(u)
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if err != nil {
		return nil // only a cost that is not a number, which no result line can hold
	}
	return m
}

func turnUsage(e journal.Entry) (TurnUsage, bool) {
	var u TurnUsage
	if e.Kind != KindTurnUsage {
		return u, false
	}
	b, err := json.Marshal(e.Fields)
	if err != nil || json.Unmarshal(b, &u) != nil {
		return TurnUsage{}, false
	}
	return u, true
}

// TurnCost is the sum of a headless lane's turns. Turns past Measured printed no result, so
// their spend is missing unless a later turn of the same session carried it.
type TurnCost struct {
	Turns    int     `json:"turns"`
	Measured int     `json:"measured"`
	Tokens   Tokens  `json:"tokens"`
	CostUSD  float64 `json:"cost_usd"`
}

// RunTurnCost sums the headless turns of the lane's current run (the entries after its latest
// claim), and reports whether it had any: false is a pane lane.
func RunTurnCost(entries []journal.Entry) (TurnCost, bool) {
	var c TurnCost
	for _, e := range entries {
		switch e.Kind {
		case lanerec.KindClaim:
			c = TurnCost{}
		case KindHeadlessTurn:
			c.Turns++
		case KindTurnUsage:
			if u, ok := turnUsage(e); ok {
				c.Measured++
				c.Tokens = c.Tokens.Add(u.Tokens)
				c.CostUSD = roundCost(c.CostUSD + u.CostUSD)
			}
		}
	}
	return c, c.Turns > 0
}

// Describe says what a lane's cost is and where it came from.
func (lc LaneCost) Describe() string {
	if lc.Source != CostTurns || lc.Turns == nil {
		return "lane cost: an estimate from the drop in quota over the lane, your own sessions included"
	}
	t := lc.Turns
	if t.Measured == 0 {
		return fmt.Sprintf("lane cost: unknown, no usage was reported (%d headless turns)", t.Turns)
	}
	s := fmt.Sprintf("lane cost: $%.2f, %s, measured over %d headless turns", t.CostUSD, t.Tokens, t.Turns)
	if missing := t.Turns - t.Measured; missing > 0 {
		s += fmt.Sprintf(" (%d reported no usage)", missing)
	}
	return s
}
