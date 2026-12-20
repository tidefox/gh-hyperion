# 25. Every harness runs through one Go driver interface

- Status: accepted
- Date: 2026-12-20

## Context

Harness-specific code is spread over about eight places: lane launch, model lists, usage and
quota reading (`internal/usage`), limit detection, the planner and reviewer runners, trust and
agent-context globs, and `doctor`. Each knows which harness it is talking to and branches on its
name. Adding a harness means finding every branch, and nothing proves a new harness behaves like
the old ones. A harness written only from vendor documentation, never run here, looks the same as
one tested on real output, so the foreman could claim work for a driver nobody has seen work.

## Decision

- **One interface.** A Go package (`internal/harness`) defines `Driver`. Everything that differs
  between harnesses sits behind it, and nothing else in the code branches on a harness name:
  - **Capabilities**: what the harness can do (resume a session, stream structured output, report
    quota, choose a model), as data the caller reads, never inferred from the name.
  - **Health check**: asks the installed CLI (version, logged in, usable) and reports the answer.
    It never reads the harness's credential files (ADR 0003).
  - **Lane preparation**: lays down the lane-private configuration the harness needs in the
    worktree and its private home (ADR 0021).
  - **Command**: builds the argument list and environment that start or resume a turn.
  - **Stream parser**: turns the harness's output into Hyperion's events (text, tool use, result,
    error) without side effects.
  - **Quota source**: where remaining allowance comes from, or that there is none.
  - **Limit detection**: recognises a rate or quota limit in the output or exit status and says
    when it lifts.
- **A registry.** Drivers register by name in one table. The adapter's harness setting selects a
  driver from it; an unknown name is an error at load time, not a fallback. The registry is the
  only place a name maps to code.
- **A conformance suite.** One suite runs every registered driver against recorded output kept in
  `testdata/` (no network, no real CLI). It checks that the parser yields the expected events,
  that limit detection fires on recorded limit output and stays quiet otherwise, that the command
  and preparation are deterministic, and that the health check handles a missing or broken CLI.
  A driver without recordings fails the suite, so it cannot register as tested.
- **Spec-only.** A driver built only from vendor documentation, with no recorded output from a
  real run, is marked spec-only in the registry. The conformance suite runs it against
  hand-written fixtures, and the foreman does not claim for it: `hyp doctor` shows it, and
  claiming stays refused until real recordings replace the fixtures and the owner removes the
  mark in a reviewed change.
- **`rex/foreman.lua` stops knowing harness names.** The foreman holds no harness name, model
  string or output format. It asks the Go side for capabilities, health and limit state through
  `hyp` commands, and acts on those answers. Deterministic code owns every act (`docs/plan.md`).
- **Order of work.** Harnesses move onto the interface one at a time, each in its own pull
  request:
  1. **Claude Code**: the first driver, extracted from existing behaviour; it defines the
     conformance recordings.
  2. **agy**: the second, which proves the interface is not shaped by one harness.
  3. **Codex** and **OpenCode**: spec-only, written from documentation, registered with the mark.

## Consequences

- Adding a harness is one driver, its recordings and one registry line; nothing else changes.
- Behaviour that differs by harness is visible in one place and held by one suite.
- The spec-only mark keeps an unproven driver from taking work, and says so in `hyp doctor`.
- The migration touches many files, so it lands in small steps, keeping old and new paths in
  step until the last branch on a name is gone.
- Recordings are kept in the repository, so they must be scrubbed of anything real before
  commit (`scripts/scrub.sh`).
