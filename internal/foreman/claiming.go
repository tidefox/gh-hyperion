package foreman

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// The claim side of `hyp foreman run`: fill every free slot, one claim at a time, behind the
// gates, and back off once nothing is claimable. Like the watch loop it has no board, clock or
// process of its own. Every reason reaches it as a value, and each is logged once and
// forgotten when it clears.

// ClaimGate is the answer of the gates just before a claim.
type ClaimGate struct {
	ClaimDecision
	Key       string // what makes a closed gate news: the same key is not logged again
	BaseError string // why the default branch's checks could not be read
}

// The holds ClaimHold.Kind names: what the project's own state keeps a claim from.
const (
	HoldLanes    = "lanes"    // the claim would make a lane this foreman cannot open
	HoldCheckout = "checkout" // the main checkout cannot be fast-forwarded
	HoldAdapter  = "adapter"  // the adapter on main is newer than this binary
	HoldContext  = "context"  // the agent-context check refuses every claim (ADR 0040)
)

// ClaimHold is why the next claim waits although the gates are open.
type ClaimHold struct{ Kind, Reason string }

// What a claim came to.
const (
	ClaimMade   = "made"
	ClaimNone   = "none"   // nothing is claimable
	ClaimQuota  = "quota"  // a quota gate refused it
	ClaimBusy   = "busy"   // another claim or plan holds the lock
	ClaimFailed = "failed" // no answer about the board
	// ClaimRefused is the agent-context check refusing, which holds for every item; Text is
	// what Prepare then holds with, so that it is logged once.
	ClaimRefused = "refused"
)

// ClaimResult is one claim's outcome: what to log, and for ClaimQuota what makes it news.
type ClaimResult struct{ Outcome, Text, Key string }

// maxFill bounds the claims of one tick.
const maxFill = 32

// Claiming is the claim state of one foreman run. Every func must be set.
type Claiming struct {
	Off       bool // --claim=false
	Dry       bool
	MaxClaims int       // 0: no limit
	Until     time.Time // zero: no end

	Now func() time.Time
	Log func(line string)

	// Slots is the free lane slots with running lanes on the board, and the Ready list's key.
	Slots   func(running int) (free int, ready string, err error)
	Gate    func(ctx context.Context, claims int) (ClaimGate, error)
	Prepare func(ctx context.Context) *ClaimHold // fetch, and all that must be so before a claim
	Claim   func(ctx context.Context) ClaimResult

	claims    int
	armed     bool // a start or a close asked for a claim
	idleSince time.Time
	idleReady string
	said      map[string]string // by subject, the reason last logged
}

// Budget is what `hyp tick` is told of this run's claim budget.
func (c *Claiming) Budget() ClaimGateInput {
	return ClaimGateInput{Claims: c.claims, MaxClaims: c.MaxClaims, Until: c.Until}
}

// news says whether reason was not yet logged for subject, and remembers it.
func (c *Claiming) news(subject, reason string) bool {
	if c.said == nil {
		c.said = map[string]string{}
	}
	if was, ok := c.said[subject]; ok && was == reason {
		return false
	}
	c.said[subject] = reason
	return true
}

// clear forgets subject's reason and says which it was.
func (c *Claiming) clear(subject string) (string, bool) {
	was, ok := c.said[subject]
	delete(c.said, subject)
	return was, ok
}

// spent says the run claims nothing more.
func (c *Claiming) spent() bool {
	s := c.said["stop"]
	return s == StopMaxClaims || s == StopUntil
}

// Start takes the gate's answer when the run starts, and returns what the start line says of
// it, so that the gate is not logged a second time.
func (c *Claiming) Start(g ClaimGate, loc *time.Location) string {
	var b strings.Builder
	if c.MaxClaims > 0 {
		fmt.Fprintf(&b, ", max %d claims", c.MaxClaims)
	}
	if !c.Until.IsZero() {
		fmt.Fprintf(&b, ", until %s UTC (%s host zone)", c.Until.UTC().Format(time.RFC3339), formatLocal(c.Until, loc))
	}
	if !g.Allow {
		b.WriteString(", " + g.Reason)
		switch g.StoppedBy {
		case StopHalted:
			c.news("pause", "halt|"+g.Key)
		case StopPaused:
			c.news("pause", g.Key)
		case StopQuota: // logged when a claim is tried
		default:
			c.news("stop", g.StoppedBy)
		}
	}
	c.armed = !c.Off
	return b.String()
}

// Observe takes what a carried-out plan says of claiming.
func (c *Claiming) Observe(s Step) {
	switch {
	case s.ClaimNext || s.ClaimBlocked == StopPaused || s.ClaimBlocked == StopHalted || s.ClaimBlocked == StopQuota:
		c.armed = true
	case s.ClaimBlocked != "":
		if c.news("stop", s.ClaimBlocked) {
			reason := s.NoClaimReason
			if reason == "" {
				reason = s.ClaimBlocked
			}
			c.Log("not claiming: " + reason + "; claiming nothing more in this run (running lanes go on)")
		}
		c.armed = false
	}
}

// Adapter takes why the adapter does not load for this binary, or "" when it loads.
func (c *Claiming) Adapter(why string) {
	if why == "" {
		if _, ok := c.clear(HoldAdapter); ok {
			c.Log("adapter loads again; claiming resumed")
		}
		return
	}
	if c.news(HoldAdapter, why) {
		c.Log("not claiming: the adapter on main is newer than this hyp, rebuild it (" + why + "); running lanes go on")
	}
}

// Fill claims into every free slot. running is the lanes on the board less those just closed.
func (c *Claiming) Fill(ctx context.Context, running int) {
	if c.Off {
		return
	}
	armed := c.armed
	c.fill(ctx, running)
	if !armed {
		c.windowEnd(ctx)
	}
}

// Wait is Fill while something holds every claim: it claims nothing, and says whether a claim
// was asked for.
func (c *Claiming) Wait(ctx context.Context) bool {
	if c.Off {
		return false
	}
	if !c.armed {
		c.windowEnd(ctx)
	}
	return c.armed
}

// windowEnd says the end of the claim window when it comes, with no claim to ask for.
func (c *Claiming) windowEnd(ctx context.Context) {
	if !c.Until.IsZero() && c.said["stop"] == "" {
		c.open(ctx)
	}
}

func (c *Claiming) fill(ctx context.Context, running int) {
	for n := 0; n < maxFill && !c.spent() && ctx.Err() == nil; n++ {
		free, ready, err := c.Slots(running)
		if err != nil {
			c.Log("not claiming: cannot check the lane slots: " + err.Error())
			return
		}
		try := TryClaim(TryClaimInput{
			FreeSlots: free, Armed: c.armed, IdleSince: c.idleSince, IdleReady: c.idleReady, Ready: ready, Now: c.Now(),
		})
		if !try.Try {
			if free <= 0 {
				c.armed = false
			}
			return
		}
		switch c.one(ctx) {
		case ClaimMade:
			c.idleSince, c.idleReady = time.Time{}, ""
			running++
		case ClaimNone:
			c.idleSince, c.idleReady = c.Now(), ready
			return
		default:
			return
		}
	}
}

// open asks the gates and logs what changed. It fails closed, and says nothing once ctx is
// done: what a stop cut off is no answer.
func (c *Claiming) open(ctx context.Context) bool {
	g, err := c.Gate(ctx, c.claims)
	if ctx.Err() != nil {
		return false
	}
	if err != nil {
		c.Log("not claiming: cannot check pause or budget: " + err.Error())
		return false
	}
	if g.Allow {
		if was, ok := c.clear("pause"); ok {
			if strings.HasPrefix(was, "halt|") {
				c.Log("halt cleared; claiming resumed")
			} else {
				c.Log("pause cleared; claiming resumed")
			}
		}
		if _, ok := c.clear(StopQuota); ok {
			c.Log("quota gates open; claiming resumed")
		}
		if g.BaseError != "" {
			c.Log("cannot read the default branch's checks, claiming anyway: " + g.BaseError)
		} else if _, ok := c.clear("base"); ok {
			c.Log("default branch is no longer red; claiming resumed")
		}
		return true
	}
	switch g.StoppedBy {
	case StopHalted:
		if c.news("pause", "halt|"+g.Key) {
			c.Log("not claiming: " + g.Reason + " (no lane is woken; lanes untouched)")
		}
	case StopPaused:
		if c.news("pause", g.Key) {
			c.Log("not claiming: " + g.Reason + " (running lanes go on)")
		}
	case StopQuota:
		c.clear("pause")
		c.clear("claim quota")
		if c.news(StopQuota, g.Key) {
			c.Log("not claiming: " + g.Reason)
		}
	case StopMaxClaims, StopUntil:
		c.armed = false
		if c.news("stop", g.StoppedBy) {
			c.Log("not claiming: " + g.Reason + "; claiming nothing more in this run (running lanes go on)")
		}
	default: // a red default branch, keyed by its commit
		c.clear("pause")
		if c.news("base", g.Key) {
			c.Log("not claiming: " + g.Reason + " (running lanes go on)")
		}
	}
	return false
}

// one tries one claim. Where it returns "", something holds it and the claim stays armed.
func (c *Claiming) one(ctx context.Context) string {
	if !c.open(ctx) {
		return ""
	}
	if h := c.Prepare(ctx); h != nil {
		switch h.Kind {
		case HoldAdapter:
			c.Adapter(h.Reason)
		default:
			if c.news(h.Kind, h.Reason) {
				c.Log("not claiming: " + h.Reason + " (running lanes go on)")
			}
		}
		return ""
	}
	c.Adapter("")
	if _, ok := c.clear(HoldCheckout); ok {
		c.Log("main checkout ready; claiming resumed")
	}
	c.clear(HoldLanes)
	if _, ok := c.clear(HoldConflict); ok {
		c.Log("conflict wait over; claiming resumed")
	}
	if _, ok := c.clear(HoldContext); ok {
		c.Log("agent-context files trusted; claiming resumed")
	}
	if c.Dry {
		c.Log("  would claim the next item")
		c.armed = false
		return ClaimNone
	}
	r := c.Claim(ctx)
	if ctx.Err() != nil {
		return ""
	}
	switch r.Outcome {
	case ClaimMade:
		c.armed = false
		if _, ok := c.clear("claim quota"); ok {
			c.Log("quota gates open; claiming resumed")
		}
		c.claims++
		line := "claimed: " + r.Text
		if c.MaxClaims > 0 {
			line += fmt.Sprintf(" (%d of %d claims used)", c.claims, c.MaxClaims)
		}
		c.Log(line)
		if c.MaxClaims > 0 && c.claims >= c.MaxClaims && c.news("stop", StopMaxClaims) {
			c.Log(fmt.Sprintf("claim budget reached (%d of %d claims used); claiming nothing more in this run (running lanes go on)", c.claims, c.MaxClaims))
		}
	case ClaimNone:
		c.armed = false
		c.clear("claim quota")
		c.Log("nothing claimed: " + r.Text)
	case ClaimQuota:
		if c.news("claim quota", r.Key) {
			c.Log("not claiming: " + r.Text)
		}
		return ""
	case ClaimBusy:
		c.Log("not claiming yet: " + r.Text)
		return ""
	case ClaimRefused:
		c.armed = true // asked again once the check passes
		c.clear("claim quota")
		if c.news(HoldContext, r.Text) {
			c.Log("not claiming: " + r.Text + " (running lanes go on)")
		}
		return ""
	default:
		c.armed = true
		c.clear("claim quota")
		c.Log("claim failed: " + r.Text)
	}
	return r.Outcome
}
