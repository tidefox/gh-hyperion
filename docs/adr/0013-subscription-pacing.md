# 13. The foreman paces lanes against the host's subscription quotas, weekly first

- Status: superseded by 0026
- Date: 2026-12-16

## Context

Hyperion's lanes run on the operator's subscriptions, not on a metered account. A
subscription has fixed quotas that reset: a weekly one and a shorter rolling window, each per
provider. The operator's own interactive sessions draw on the same quotas. The factory is not
lights-out: lanes run while the operator's host is up, in their working hours, with the
operator nearby. Two failures follow from running lanes with no pacing: the factory spends the
week early and locks the operator out of their own work, and a lane that hits a limit looks
choked, spends its wake budget and lands in Needs you for no fault of its own. The plan's open
question, where the foreman learns remaining usage, has no answer yet.

## Decision

- **Pools belong to the host.** Each subscription is a pool, named in host config
  (`$XDG_CONFIG_HOME/hyperion/`) with its weekly reset, its window and the factory's share.
  Every project on the host draws on the same pools. A project's adapter can ask for at most a
  share of them; it cannot set a pool's size. The usage ledger is a file in the state
  directory (`$XDG_STATE_HOME/hyperion/`), shared across projects. Neither lives in a worktree
  or in a file a lane can write.
- **The weekly quota governs; the window keeps a reserve.** The factory spends its share of
  the week evenly: its pace line rises from zero to the share as the week passes, and a claim
  waits while the week's use is above the line. Within the window, a share stays reserved for
  the operator. Both numbers are host settings; no provider's figures are written into code.
- **`hyp claim` refuses what does not fit.** It adds the item's predicted cost (from the
  journal: the drop in the reading per finished lane, by Size and class; a fixed default until
  there is data) and the cost of lanes already running to the current reading, and refuses
  when the sum crosses the weekly pace line or the window less the reserve. The refusal comes
  before any change on GitHub, like the other claim refusals, and names the pool.
- **A usage limit parks a lane.** When the foreman sees a harness's limit message, it journals
  `parked` with the pool and the reset time, spends no wake and posts nothing, and resumes the
  session after the reset. A park is never a failure kind. Every claim on that pool waits for
  the reset too.
- **The harness's reading first, the estimate second.** Where a harness reports its quota (a
  status line, a usage command), that reading is the source, normalized into one harness-free
  form; it is the account's, so it counts the operator's own sessions. Each format gets a
  parser built from a real sample. Where a pool has no reading, the ledger's estimates stand
  in, and the operator can correct them from the provider's own usage page. A reading that is
  missing, stale or unparseable refuses the claim; it never counts as plenty.

## Consequences

- The journal vocabulary (ADR 0005) gains `parked`, `resumed` and `usage`. The foreman's wake
  budget ignores `parked`.
- Predicted costs start wrong and improve with the journal. Until they do, the reserve carries
  the risk. A pool read wrong refuses claims early or late, never mid-lane.
- A lane already running when the allowance runs out finishes its turn; pacing gates the
  claim, not the work in flight.
- The host config gains settings that `hyp doctor` should check. A host with no pools
  configured runs as today, unpaced, and `hyp brief` says so.
