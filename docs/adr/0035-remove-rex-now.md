# 35. Rex is removed without the week of unattended use

- Status: accepted
- Date: 2026-12-24

## Context

ADR 0034 removes `rex/` and the pane runner in its step 6, after `hyp foreman run` has passed a
week's unattended use (step 5). The Go foreman has taken ten items from Ready to Done with a
restart in the middle. Meanwhile two foremen would drift apart, and the tests that run the
Lua scripts are most of the slow part of the suite.

## Decision

**The owner ruled on 2026-12-24: step 6 of ADR 0034 goes ahead now, without the week of
step 5.** Headless stays the default, and the rest of ADR 0034 stands.

- `rex/`, the pane runner, its ops and probes, and their tests are removed. Go code runs no
  `rex` command, and a test holds that.
- `lane_runner = "pane"` is refused with a message that says to delete the line.
- A harness with no headless mode (today `agy`) is run by the operator, with
  `hyp claim --self`. A claim that would have launched it is refused before it changes
  anything.
- **Going back now means an older build**, one that still has `rex/`. There is no switch in
  this one, and the "Going back" paragraph of ADR 0034 no longer holds.

## Consequences

- There is one foreman, and unattended running needs only a Unix host, git and a harness.
- A fault the week would have shown is found in use. It is fixed forward, or the operator
  runs an older build while no turn runs.
- A pane lane still open when the host takes this build is not run, woken or closed by the
  foreman, and Hyperion cannot end its session. Finish or stop it first; if one is left,
  close its terminal and end it with `hyp lane stop`.
