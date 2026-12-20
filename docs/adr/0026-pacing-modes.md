# 26. Pacing is a mode per host pool, with a schedule, an override and a shadow

- Status: accepted
- Date: 2026-12-20

## Context

ADR 0013 gave every pool one rule: a pace line rising evenly from zero to the factory's share
over the week. One line fits neither of the ways a subscription gets used. A weekly quota
wants a rate that corrects itself, since a quiet day should leave room and a heavy one should
make the next wait, which a fixed line does only roughly. A short rolling window that resets
every few hours is better spent in a burst than trickled. The operator also needs to stop the
factory for an evening, run it hard overnight for one night, and see what a new setting would
refuse before it refuses anything. This supersedes 0013; what 0013 decided and this does not
change is restated below, so 0013 need not be read.

## Decision

- **A mode per pool, set in host config.** Pools stay the host's (`$XDG_CONFIG_HOME/hyperion/`,
  one ledger in the state directory, no project sets a pool's size). A pool has a `mode`, a
  `target` (a fraction of the quota the factory may use) and the `period` its mode governs,
  the weekly quota by default or the short window. The other period keeps its operator
  reserve as in 0013. A pool with a 0013 share and no mode runs as `gradual` with that share.
- **`gradual`: spend the target by the reset, at a rate that corrects itself.** The allowed
  burn is `(target - used) / time left`, in quota per hour, recomputed at every claim. `used`
  is the pool's reading (account-wide, so it counts the operator's own sessions) and `time left`
  runs to the reset, counting only hours inside the schedule. A claim is admitted when the
  predicted burn of the lanes running plus the item's (its predicted cost over its predicted
  duration, from the journal by Size and class) is within the allowed burn. At or past the
  target the allowed burn is zero.
- **`race`: all the slots, then stop.** Claims are admitted up to the project's lane limit
  until `used` reaches `target` of the period, then none until the reset. Lanes in flight
  finish their turn.
- **`off`: no claims** from the pool. Nothing is parked or stopped.
- **A schedule every mode honours.** A pool may name working hours (days, start, end, in the
  host's time zone). Outside them the pool admits nothing, whatever its mode. Without one the
  pool is always open.
- **A timed override.** The operator may set a pool's mode, and with it the schedule's open or
  closed state, for a stated duration of at most 24 hours; there is no open-ended override. It
  lives in a host file in the state directory, which a lane cannot write, and lapses to the
  configured mode on its own. It is journaled when set and when it lapses.
- **Shadow mode.** A pool with `shadow = true` decides as configured and journals each
  decision as `pace` (pool, mode, verdict, the figures) but admits the claim. The journal shows
  what the setting would have refused. Shadow never hides a real limit: a usage-limit park
  still parks.
- **Unchanged from 0013:** a claim's refusal comes before any change on GitHub and names the
  pool; a lane in flight finishes its turn; a usage limit parks the lane (`parked`, no wake
  spent) and every claim on that pool waits for the reset; the harness's own reading is the
  source and the ledger's estimates stand in only where a pool has none; a reading that is
  missing, stale or unparseable refuses the claim (in shadow it is journaled as a refusal that
  was not enforced), never counts as plenty; a host with no pools runs unpaced, and
  `hyp brief` says so.

## Consequences

- The journal vocabulary (ADR 0005) gains `pace` and the override's set and lapse; the
  foreman's wake budget ignores them.
- `gradual` counts only scheduled hours, so a narrow schedule concentrates the allowance
  inside it rather than leaving it unspent.
- Predicted burn starts wrong and improves with the journal; shadow mode is the way to tune
  `target` before a mode can refuse anything.
- `hyp doctor` checks modes, targets in `0..1`, schedules and a stale override. The adapter
  contract and `docs/plan.md` change in the PR that builds this, not this one.
