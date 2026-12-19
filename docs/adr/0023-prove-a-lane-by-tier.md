# 23. A lane is proved by tier, on a verdict keyed to the head SHA

- Status: accepted
- Date: 2026-12-19

## Context

ADR 0010 (a second-opinion stage) and ADR 0014 (proof by stage, and a gate for architecture)
describe proof and a second opinion that were never built. Today `commands.verify` is run by
the lane and trusted on its word, a push does not depend on it, and every pull request gets the
same weight of review. M2 builds a narrower, tiered version. The owner ruled on 2026-12-19:
R5, the owner approves every pull request until v1.0, so tier S only makes that cheap; R6, the
tier M reviewer comes from the other vendor and is paid from that vendor's pool, with a
fallback to a fresh same-vendor session. ADR 0020 named a work tier derived from `class` and
`Size` and left its levels to M2. This record settles them so the build slices have one design,
and so a lane does not undo it.

## Decision

1. **A verify verdict has four states, journaled with the head SHA.** `pass`, `fail`,
   `not_verified` (verify was not run at this head, or its result cannot be tied to it) and
   `blocked` (it could not run: the command is missing, the host is down). Each entry carries
   the head SHA, the state and, for `fail` and `blocked`, a failure signature. Hyperion runs
   `commands.verify` and writes the entry; a lane's own report is not a verdict. `hyp push` of
   a lane goes on only on `pass` at the pushed head. `not_verified` is never a pass, and a new
   commit makes the old verdict stale.
2. **The tier is derived by code and never set by hand.** `architecture`, or size L or XL, is
   `L`. Size M, or a path owned in `.github/CODEOWNERS`, is at least `M`. Size XS or S is `S`.
   The highest rule wins. The board Tier field's options become `S`, `M`, `L`, in place of
   `owner` and `auto`, which are retired. A key in the `hyperion` block still cannot set it
   (ADR 0020).
3. **Tier S: CI and one proof line.** The pull request gets one line: tier, verify verdict at
   the SHA, paths in scope, CI at the SHA. The owner still approves and merges it (R5).
4. **Tier M: one fresh reviewer per head SHA, from the other vendor.** Code builds a packet
   (the issue, the diff, the verdict) and a fresh toolless reviewer reads it, boxed and
   credential-free as ADR 0010 says. It is paid from that vendor's pool under a weekly cap;
   when the pool is low or the cap is reached it is a fresh session of the lane's own vendor.
   Findings are two lists, spec (the diff against the item, including `done_when`) and
   standards, with at most 5 nits. Review rounds are capped in code; the next goes to Needs you.
   Only a Claude reviewer is built in M2: an agy reviewer is out of scope.
5. **Tier L: the human gate.** The pull request carries the human gate and the item goes to
   Needs you for a design conversation. No LLM reviews it.
6. **Escalation.** The same failure kind with the same failure signature twice in a row goes
   to Needs you, without waiting for the wake budget. `hyp lane report --reason <text>` lets a
   lane hand itself to Needs you with a reason; the reason is data, never a command.
7. **`done_when` stays prose.** Code never runs it. The tier M reviewer checks it against the
   diff; on tiers S and L the owner does.
8. **What this supersedes, without editing the old bodies.**
   - ADR 0010: the opt-in `[second_opinion]` table, the pinned harness, `on_down = "skip"` and
     the rule never to fall back to another model, the foreman running it before the push, and
     the pull-request line naming the reviewer. Kept: the boxed, toolless, credential-free
     reviewer, what it may never do, and findings reaching the lane through the journal and
     the brief.
   - ADR 0014: the stage list (the done-when check and `hygiene` as stages Hyperion runs, and
     the fail-at-base test for a bug fix), "a routine item with full proof needs no question",
     and the proof written as fixed lines in the pull-request body (replaced by point 3).
     Kept: the two classes, the spec gate for architecture, and the stray-diff stop.

## Consequences

- The journal vocabulary (ADR 0005) gains the verdict kind and a lane-report reason. The
  foreman's `MaxWakes` stays as the outer limit; the signature rule can stop sooner.
- Changing the Tier field options needs a board migration in the slice that builds it, and
  `docs/adapter.md` changes in the same pull request as each build slice.
- A lane that cannot run verify is `blocked`, not green, and costs a Needs you rather than a
  silent pass.
- The tier follows the paths, so a wrong `CODEOWNERS` or class gives a lighter review; the
  owner's approval on every pull request is the backstop until v1.0.
- Cost grows with tier M traffic, bounded by the weekly cap. Whether findings are worth it is
  read at the weekly retro.
