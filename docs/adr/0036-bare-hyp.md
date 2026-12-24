# 36. Bare hyp starts the foreman, with no service manager

- Status: accepted
- Date: 2026-12-24

## Context

Running the factory took two commands, `hyp foreman start` and `hyp ui`. ADR 0034 left it to
the operator how the foreman is kept running, a service manager included. A service manager is
one more thing to set up and debug, and one that kills every process it started would kill the
lanes with the foreman.

## Decision

- **Typing `hyp`, with no arguments, in a project and on a terminal, is the operator's yes to
  start the foreman.** It starts one when none runs, as `hyp foreman start` does, and then
  opens the UI. It asks nothing first. With no terminal, or outside a project, it prints the
  usage and starts nothing, so no script or agent starts a foreman by it.
- **It starts with the last run's model, effort and lane width**, never its end time. It does
  not lift a pause or a halt.
- **Hyperion ships no service manager unit and needs none**, and documents none as a default.

This supersedes, for this one command, the yes that rule 3 of ADR 0027 asks for before the UI
starts a foreman; inside the UI that rule stands.

## Consequences

- Opening the app can start claiming from Ready, which spends quota. `hyp ui` opens it
  without starting anything.
- The foreman does not come back by itself after a reboot; the next `hyp` starts it.
- Nothing restarts a foreman that ends while the operator is away.
