# 34. The foreman and the lanes run without Rex

- Status: accepted
- Date: 2026-12-23

## Context

Running unattended needs Rex: `rex/foreman.lua` is the loop and `rex/lane.lua` opens each lane
in a pane. Rex is proprietary, and the tests that run these scripts skip where it is not
installed, CI included. Decisions are already Go (ADR 0006), and a headless lane
(`[lab] lane_runner = "headless"`) has a pane only to hold its process.

## Decision

**Hyperion manages processes, not terminals.** It needs a Unix host with git and a harness.

- **The foreman is `hyp foreman run`**, one per project on a host, held by a lock in the state
  directory. It holds no state: each tick reads the board, the journal, the locks and GitHub.
  It runs the plan `hyp tick` makes and keeps that script's limits: listed acts only, never a
  merge, no branch of its own that decides.
- **A lane is a detached process group** that outlives the foreman, and runs one headless turn.
  It gets the launch environment of the lane's record, without the credentials the claim names.
- **A held turn lock is what says a lane is alive.** Not a pane, a PID or a heartbeat. The
  heartbeat and the stream still say whether a live turn makes progress.
- **Stopping the foreman stops its pushes and never its lanes.** What else it started itself (a
  plan, a rebase, a reviewer) stops too.
- **A harness without a headless mode is run by the operator** (`hyp claim --self`) until its
  driver (ADR 0025) has one. Today that is `agy`. The pane runner is removed.

**No multiplexer is a dependency, tmux included.** It would be a second server with its own
state, to install and fake in tests, and reading a screen only guesses at what a lock, a file
or a signal states. Each use of a pane becomes:

| A pane gave | It becomes |
|---|---|
| Output | The lane's stream file and a log of the runner's own output, read by `hyp lane tail` and `hyp ui`. A usage limit and the last lines for Needs you are read from them |
| Liveness, the exit event | The turn lock, which the foreman also looks at between ticks, so an ended turn is ticked at once |
| A message typed in | The prompt of the next turn: a new session for a failure (ADR 0028), a resumed one for a cut-off turn or a choke nudge |
| A stop | A signal to the lane's process group; its runner stops the harness and all it started. If the lock stays held, nothing else changes |
| A takeover | The operator holds the lane, its turn is stopped, and the session opens in their own terminal with the lane's settings and config directory. The turn lock is held until they close it, then the hold is released |

**Given up:** typing into a running turn, and unattended lanes on a harness with no headless
mode.

This supersedes the script part of ADR 0006 (`rex/foreman.lua` carrying out ops, and the ops
for keys, typed text and panes); its decisions in Go, wake budgets, human gate and App reads
stand. It supersedes the Rex pane of ADR 0031 point 3: `o` opens the harness's interface in
place of the UI in every terminal. Where ADRs 0024 and 0028 close, type into or resume a pane,
the table rules, and an `agy` lane is no longer woken in place.

## Order of work

Each step is its own pull request or more, with `docs/adapter.md` kept in step and tests that
run in CI.

1. The turn lock is what `hyp tick`, `status`, `next` and `brief` read for a headless lane, and
   limits are read from its output. The lock must stay held while the harness lives, even if
   the runner is killed outright; today it would not.
2. Start a lane detached, and stop it by signal. `lane stop` and the takeover use both.
3. `hyp foreman run`, for headless lanes only. While it holds its lock, the Rex foreman plans
   and claims nothing.
4. A headless turn records the account's quota. A lane's reading comes from Claude Code's
   status line, which a headless turn is not known to run, and a stale reading refuses claims.
5. Headless becomes the default, and `hyp foreman run` passes a week's unattended use.
6. Remove `rex/`, the pane runner, its ops and probes, and their tests. `lane_runner = "pane"`
   is then refused with a message. Pane lanes are finished or stopped first.

**Going back**, until step 6: stop `hyp foreman run`, wait for running turns to end, and start
`rex/foreman.lua`. Both use the same board, journal, locks and lane command.

## Consequences

- The foreman and lanes can be run and tested with open tools.
- A service manager or container that kills every process it started would kill the lanes with
  the foreman. Under systemd, for example, the unit needs `KillMode=process`.
- A reboot ends every turn and frees its lock; the foreman wakes those lanes within budget.
- Nobody can approve a prompt in a headless turn, so a command with no allow rule is refused
  (ADR 0032).
- Keeping the foreman running (a shell, a service manager) is the operator's choice.
