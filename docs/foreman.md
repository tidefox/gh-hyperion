# The foreman

The watch loop, and the commands it and the operator use to follow lanes and CI.

This is part of the reference that starts at [`adapter.md`](adapter.md). A section named here
and not found in this file is in the index there.

## The foreman

The foreman keeps every wait outside the agent (`plan.md`, "Agents never wait"). It is
`hyp foreman run`, a loop that calls a handful of `hyp` commands; each command below does one
bounded thing and exits. Nothing here merges a pull request.

```sh
hyp foreman run [-C dir] [--interval 60] [--max-lanes n] [--claim=false] [--max-claims n]
  [--until time | --for dur] [--attended] [--model m] [--effort level] [--plan=false]
  [--once] [--dry] [--logfile=false]
```

It watches this host's headless and operator-run lanes, claims into its free slots and plans
the queue ([ADR 0034](adr/0034-foreman-and-lanes-without-rex.md)). It reads its view from
GitHub, the journal and the turn locks again on every tick, so it may be stopped and started at
any time.

- It ticks every `--interval` seconds (at least 5) and, having looked at the turn locks every 2 s,
  as soon as a headless turn ends. Ten seconds after a lane is closed one more tick shows its item
  as it is now and fills its slot.
- Between the ticks it polls the lanes' open pull requests, by the rules of **CI between the
  ticks** here, and looks at a lane at once when its verdict changes.
- It makes each plan itself, with the code of `hyp tick`, and carries out the **ops** the plan
  lists, in order, stopping at the first that fails. It runs only `hyp` commands from a short
  list (`brief`, `wake-decision`, `needs-you`, `in-review`, `board`, `lane`, `push`, `rebase`,
  `reviewer`, `automerge`), never anything naming a merge. A `reopen` is
  `hyp lane start --reopen`; a `stop_turn` stops the lane's running turn.
- After the lanes, each tick fills every free slot by the rules of **Filling the slots**, **The
  base**, **Pause and per-run budget**, **Halt** and **A red default branch** here: the same
  gates, the same backoff, the same fetch before a claim, each reason logged once and cleared by
  itself.
- A claim is `hyp claim` followed by the start of the lane's runner, as `hyp lane start` does.
  It claims only for a harness with a headless mode (Claude Code); elsewhere it says so once and
  claims nothing.
- On a host that sandboxes its lanes (ADR 0038), a claim whose sandbox trial fails changes
  nothing, and a start or reopen that cannot run in the sandbox hands the item to Needs you
  (`docs/lanes.md`, "A sandboxed turn").
- When the adapter on main is newer than this binary, no tick can read the project: it says so
  once, skips its ticks, and goes on by itself once the adapter loads. Turns that run go on.
- A `push`, a `rebase` and `hyp plan` run beside the loop, by the rules of **Pushes and
  rebases** and **The queue** here: at most two pushes and rebases together, each of a different
  lane, and one plan, which claims wait for. A lane whose push or rebase runs is not planned; one
  that found no free slot is planned again when one ends, and a successful one's lane at once, so
  auto-merge is armed. While one runs, the loop looks every 2 s whether it has ended; a finished
  plan is reaped at the next tick. A push or rebase has at least two hours and five minutes, longer where the project's
  `lane_turn_minutes` or `verify_slots` call for it (**Pushes and rebases**), a plan eight
  minutes. `--plan=false` turns the plan off, and `--once` waits for what it started.
- A lane left from before the pane runner was removed (ADR 0035) is logged and left.
- One runs per project on a host: it holds `foreman.run.lock` in the state directory, and a second
  is refused, naming the first. `hyp status`, `next` and `brief` find it by that lock. While it is
  held, `hyp tick` plans nothing and `hyp foreman can-claim` stops with `foreman_run` for anyone
  else.
- `--dry` prints each tick's ops and runs none, makes no snapshot, polls nothing and takes no lock
  (planning still journals what it sees, as `hyp tick` does).
- An interrupt ends the loop and every command it was running (pushes, rebases, the plan, a
  reviewer). It stops no lane. A `hyp push` that is interrupted or terminated ends its
  `commands.pre_pr` too, and journals nothing unless the branch had already been pushed. A
  `hyp rebase` ends its `commands.verify` and, unless it had pushed, puts the branch back.

**CI between the ticks.** A poll beside the loop reads this host's lanes' open pull requests, so
that a count on a card is seconds old and a verdict is acted on without waiting for a tick.

| A pull request | Looked at every |
|---|---|
| whose checks run or have yet to start, from the push, and again from when they start | 10 s for 4 minutes, 20 s to 10, 30 s to 20 |
| that is green and waits for a review or a merge | 30 s for 30 minutes |
| older than that | 60 s, which with the usual `--interval` is the tick |
| that is red or past a deadline | the tick |

- A pace no faster than `--interval` is left to the tick, whose own reading also puts the next
  poll off. With no open pull request, with `--once` and while the foreman is halted there is none.
- Each reading goes into the board snapshot with its own time (`seen`), beside the board as the
  last tick read it; a reading older than the one there is dropped. A new failure is read once
  more in full, for its reason.
- The poll decides nothing (ADR 0006). When it sees a pull request turn green, red or conflicting,
  or merged or closed, the loop makes that lane's plan at once, with a reading of its own, as a
  tick does. `deadlines.ci_minutes` and `ci_start_minutes` are judged by the tick alone.
- One GraphQL query reads all the pull requests of a repository, for 1 point of the 5,000 or more
  an hour that GitHub gives an App installation. (A conditional REST request that answers 304 is
  free, but GraphQL has none, and REST does not say which checks are required.) Polls may cost
  480 points an hour and 30 more in a burst, whatever the number of lanes and repositories; one
  repository costs at most 360, and 2 for each new failure.
- Below half of the hour's points left the polls are 2 times slower, below 35% 3 times, and below
  20% they stop until the limit is renewed. When GitHub refuses one for its rate they all wait as
  long as it says, or a minute that doubles up to an hour; after another failure that
  repository's wait 30 s, doubling up to 10 minutes. The ticks go on through all of it.
- The limit is one for all the repositories that an owner installed the App on. Foremen of several
  projects each have the cap above, but all read the same count of points left, so they slow down
  and stop together. With no App the polls use the board's token, and share its limit.
- The log has a line for a verdict that changed, a slower pace, a stop and a first failure, never
  one for each poll.

**With no terminal.** `hyp foreman run` lives as long as its terminal; these three commands need
none. They go by the run lock alone, so they find and stop a foreman run by hand too.

- `hyp foreman start [flags of run]` starts `hyp foreman run` with those flags as a process in a
  session of its own, which outlives its caller. It returns once that process has held the run
  lock, or fails with what the process said. While a foreman runs it is refused, naming that one.
  `--dry` takes no lock and is refused. The process's standard error (and, with `--logfile=false`,
  its log) is appended to `foreman.out` in the state directory. The foreman keeps the environment
  of the command that started it.
- `hyp foreman stop [-C dir]` interrupts the process that holds the lock, that one alone, and waits
  up to 5 minutes for the lock to be free. No lane is stopped. With none running it says so and
  succeeds.
- `hyp foreman show [-C dir] [--json]` prints `state`: `running`, `stopped` (interrupted, or done
  with `--once`; also when none ever ran) or `ended_without_stop` (killed, crashed or failed, or
  the host went down). `since` is when a running foreman started, when a stopped one stopped, and
  for `ended_without_stop` when it had started, since nothing records when it ended. With them,
  `pid` while it runs, and `model`, `effort` (both `""` for the harness's default) and `max_lanes`
  as it started. The run's limits follow, each only when set: `until`, `max_claims` with `claims`
  (the successful claims made against it) and `claim_off` (`--claim=false`). The run lock holds
  them; a lock written by an older `hyp` has none. Only the UI that bare `hyp` opened restarts a
  foreman (`docs/adr/0037-open-as-an-app.md`), and it keeps them: the same end time, the claims
  left of the limit, and `--claim=false` when none is left
  (`docs/adr/0039-restart-keeps-run-limits.md`).

  That restart keeps an `--interval` other than 60 too. It does not keep `--attended`, which says
  that a person is there: the new run takes no human-gated item, and `foreman.log` says that the
  flag was dropped. The run lock holds `plan_off`, `interval` and `attended`; `show` does not
  print them, and a lock written by an older `hyp` gives the defaults.

  A foreman that the UI restarts or a bare `hyp` starts gets `--plan=false` when the last run on
  record had the planner off, however that run ended, so opening the screen does not turn the
  planner on. To turn it on again, stop the foreman if one runs, then run `hyp foreman start`
  (or press `s` on the screen): it takes nothing from the last run, so the planner is on, and
  later bare starts keep it on. A bare `hyp` still takes no limit, interval or `--attended` from
  the last run.

**Settings.** `hyp settings [-C dir] [--json]` lists what this host chooses for the project's
foreman, each with its value and where it came from. `hyp settings set KEY VALUE` changes one,
and an empty value (`''`) removes it. All of the files are in the places of `docs/adapter.md`,
"The host overlay", outside every checkout.

| Key | Value | Kept in |
|---|---|---|
| `foreman.model` | a model name, or `auto` | `foreman-settings.toml`, under `[project.<name>]` |
| `foreman.effort` | `low`, `medium`, `high`, `xhigh` or `max` | the same |
| `foreman.lanes` | 1 to `project.max_lanes` | `[host] lanes` of `<project>.toml`, the host overlay, so `hyp claim` and `hyp status` use it too |
| `harness.order` | harnesses, comma separated | `[harness] order` of the overlay |
| `pools.<name>.mode`, `.target`, `.shadow` | as in `pools.toml`; `target` is a fraction | `pools.toml`, for every project on the host |

A change is read by the reader of its file before anything is written, and a refused one leaves
the file as it was. Only the line of that key changes; a file written so that this cannot be done
(a dotted key, an inline table) is refused, to be edited by hand. A policy key of
`.hyperion.toml` is refused (ADR 0019). `set` adds no pool.

For the model, effort and lanes, a flag wins over the environment (`HYPERION_MODEL`,
`HYPERION_EFFORT`, `HYPERION_MAX_LANES`), then the setting, then the last run. The last run
counts only for a bare `hyp` and the UI's restart; `hyp foreman start` and `run` go on to the
defaults. A running foreman takes a new model or effort when it is next started. It reads the
overlay and `pools.toml` again as it goes, but a lane width given to it by a flag stays, which
includes the last run's width that a bare `hyp` passed. An override set by `hyp pace` is listed
in place of the pool's value while it lasts. The Settings view of `hyp ui` (`,`) lists the same
rows and runs the same command (`docs/ui-design.md`, "Settings").

**The first run.** Bare `hyp` in a project with no earlier foreman run on record pauses it, as
`hyp foreman pause` does, before it starts the foreman, so that trusting a folder spends no quota
by itself (`docs/adr/0037-open-as-an-app.md`). The pause's reason says that it is the first run.
While that pause stands, the foreman claims nothing and starts no `hyp plan` (see **The queue**);
`hyp foreman resume`, or `r` in the UI's foreman panel, ends it. A pause already set is left as it
is, a later run gets none, and `hyp foreman start` adds none.

**Trust.** `hyp foreman start`, `hyp foreman run` (`--dry` too), `hyp claim` and `hyp lane start`
(`--reopen` too) ask nothing, so in a repository that has had no yes they refuse before any change
and say to run `hyp` there once, on a terminal (`docs/adr/0037-open-as-an-app.md`). A foreman that
is already running is not stopped: it asked at its start only, and its own claims and reopens go
on. `hyp doctor` says whether the folder is trusted.

**Looking again sooner.** When a plan names `recheck_seconds`, the loop looks at that one lane
again a second after, instead of at the next interval, once per lane at a time and moving no
interval tick. Only a screen given with `hyp tick --screen` makes a plan name a time.

**Filling the slots.** After watching the lanes, each tick claims into every free lane slot, one
claim at a time. Before each claim the foreman takes the decision of
`hyp foreman can-claim --running N`, where N is the board's lanes less the ones this tick closed,
and claims only when it says `try_claim`. It says yes while a slot is free; after a claim that found nothing claimable, only when a start or a
closed lane arms a claim (`--armed`), when the Ready items in the board snapshot changed
(`ready_key`, compared with `--idle-ready`), or ten minutes after that answer (`--idle-since`). So a
run started with two free slots fills both, two lanes that close together are both replaced, and an
idle foreman does not run `hyp claim` on every tick. The pause, halt, budget and quota gates are
checked before each claim.

**A refused agent-context file.** While a refusal is recorded (`docs/lanes.md`, "Claiming a lane"),
`can-claim` stops with `agent_context`: the reason gives the file, the commit and what makes it
trusted, and `--json` adds `context` (`kind`, `reason`, `head`, `checked_at`). It runs no check of
its own, so the answer holds until the foreman or a claim has seen a check pass. A halt, a pause
and a spent budget are given first, and it is given before `foreman_run`. A refusal that cannot be
read is an error (exit 1), not an answer. hyp's screen says that claims wait on its top line and at
the foot of the map, and the foreman panel gives the refusal and how long ago it was checked.

**A red default branch.** A lane started from a broken base spends quota on a failure that is not
its own, so just before each claim (`hyp foreman can-claim` without `--running`, after every other
gate) Go reads the check verdict of the head commit of the default branch of origin's repository,
as it judges a pull request's. While it is red, `can-claim` stops with `base_red` (`base` gives the
branch, commit and failing checks) and the foreman claims nothing, logging that once for each
commit. Pending or missing checks hold nothing, and nor does a read that fails (`base_error`, which
the foreman logs). Claims go on by themselves once the head is no longer red. Where GitHub never
started a job, the message ends with GitHub's reason. The check follows GitHub's rollup for the
commit, which leaves out scheduled runs; branch protection names required checks only for a pull
request, so every check in the rollup counts. Only the foreman's claims wait: running lanes, pushes and closes go on, and `hyp claim` by hand does not
look, for example to take the item that fixes the branch. `hyp status` (not with `--no-checks`) and
`hyp brief --me` read the branch themselves and say that claims wait.

**Conflicts take turns** (`docs/adr/0041-conflicting-lanes-take-turns.md`). Of this host's lanes
whose pull requests conflict in a file they share, one is woken at a time: one already woken
first, then the one claimed first. The others' step is `wait` (said once, journaled as
`conflict_wait`), and each is rebased again when its turn comes, before any wake. The next turn
comes when the lane ahead has merged, closed or gone to Needs you. While a lane has a conflict to
resolve, resolves one, or its resolved pull request waits for CI or the merge, the foreman claims
nothing. The log and `hyp status` name the lane waited for. Both waits end one hour after that
lane's latest conflict wake (for a lane not woken, one hour after the wait for it began), so a
pull request that waits for approval stops nothing for good. A lane whose conflict wakes are used
goes to Needs you with a reason that begins with the pull requests merged since the first of them.

**The log.** Every line the foreman logs goes to standard output and is also appended to
`foreman.log` in the project's state directory (`~/.hyperion/state/<project>/`; which directory
holds the state is in `docs/adapter.md`, "The host overlay"), created
if needed, so the log survives the terminal and needs no redirect. If the file cannot be
opened or written, the foreman prints one line saying so and goes on with standard output alone.
`--logfile=false` turns the file off.

**The queue.** After watching the lanes, each tick polls any running `hyp plan -C DIR --json`
process and starts the next one as its own bounded background process (`--plan=false` turns it
off; a `--dry` foreman only says it would), so a tick never waits for the planner while watching
lanes or reacting to turns that end. The foreman does not decide
whether the queue changed: `hyp plan` does, by the hash of the queue (see "Planning"), so a run
on a queue it has planned makes no call, writes nothing and journals nothing, and a changed queue
gets one call. Because a plan holds the claim lock from before the planner is asked until its
writes are done, a plan never runs beside a claim or another plan: while a background plan is
running the foreman starts no second plan and holds any pending claim until the next tick after
it finishes (and if a claim hits a plan run by hand, the lock refuses it and the foreman retries
on the next tick). The foreman logs when a plan is still running across a tick, one line when a
plan finishes (its source, whether it called the planner, the writes and how many failed; or
`up to date` if it had logged as running) and any failed run; the journal is `hyp plan`'s own
(`plan`, `plan_fallback`, `shaped`, `plan_held`). A planner that is down is a fallback, not an
error, and is asked again after ten minutes at the earliest. Its time limit is 8 minutes, over
the planner's own timeout and the board writes. The foreman starts no plan while the pause of a
project's first run stands (see **The first run**); any other pause or a halt does not hold it.

**Pushes and rebases.** A `hyp push` the plan asks for runs `commands.pre_pr`, and a
`hyp rebase` runs `commands.verify`, either of which may take as long as a lane's turn, so the
foreman starts each as its own bounded background process and goes on to the other lanes and to
claims.

`hyp rebase` ends itself at its own limit, which is the longer of:

- two hours, plus twice `lane_turn_minutes` with `host.verify_slots` set;
- twice `lane_turn_minutes` (a `rebase` runs `verify` and then its push's `pre_pr`), four times
  with `host.verify_slots` set (each may first wait as long for a slot), plus 15 minutes.

So only a rebase in which something hangs reaches it. It then puts the branch back and journals
`rebase_failed` with kind `stopped`, not a failed verify or push, and the item goes to Needs you
without waking the lane. A branch already on GitHub stays where it was pushed.

The foreman's bound, the same for a push and a rebase, is that limit plus five minutes, so that
`hyp rebase` reaches its own first, and at least two hours and five minutes. With
`lane_turn_minutes = 90` and slots set it is six hours and twenty minutes. It is read from the
adapter each time a push or rebase starts. At most two run at once, pushes and rebases together, so
that parallel test suites do not overload the host. A lane that finds no free slot is not
queued: the foreman logs the wait once and looks at the lane again as soon as one ends, and the
plan says again what to do. While any runs, the foreman checks every 2 seconds whether one has
ended. It then logs `push finished` or `rebase finished`, or the failure as `stopped: ...` (a
timeout names the limit), and after a success looks at the lane again at once, so auto-merge is
armed without waiting for the interval; that look never starts another push or rebase. Both
journal the outcome themselves, as they do run by hand. With `--once` the foreman waits for
every one before it stops.

**What may run beside a tick.** The foreman acts on one thing at a time, except for two kinds of
background process: one `hyp plan`, and up to two `hyp push` or `hyp rebase`, each of a
different lane. So while they run, the ticks, wakes, claims and a plan go on beside them.

- **A pushing or rebasing lane gets no second act.** The foreman does not look at it, and
  `hyp push` and `hyp rebase` hold the lane's push lock (`<item>.push.lock`, an `flock` in the
  state directory, so it is gone with the process) for as long as they run: `hyp tick` answers
  `none` for the lane, without reading its pull request, and a second push or rebase of it is
  refused, with nothing journaled. A foreman started while one still runs therefore starts no
  second one. A merged pull request closes the lane on the first tick after it.
- **A claim** may fast-forward the main checkout while a `pre_pr` or `verify` runs, so a script
  that either names under `{root}` can change between two runs, or during one.
- **`hyp reviewer` still runs inside the tick** and holds it until it ends. A push or rebase
  that ends meanwhile is logged once the tick is over.
- **Stopping the foreman stops its pushes and rebases.** A push stopped that way journals
  nothing, and the next foreman pushes again. A rebase stopped before its push puts the branch
  back and journals no failure. For a conflicting branch the start is already journaled
  (`rebase_started`), so the next foreman does not rebase that head again: it wakes the lane.

**The base.** Before a claim, the foreman runs `hyp fetch --ff -C DIR` (the App, a read-only
token), so `project.base` and the main checkout (which holds the adapter that governs every
lane) stay current with the default branch. `--ff` fast-forwards the checkout only when it is
on the default branch with no tracked changes, running with hooks off and no token in the
environment; it never resets or stashes. When the checkout is dirty, on another branch, on a
detached `HEAD`, diverged, or in the middle of a git operation, `hyp fetch --ff` exits `3` with
the reason, and the foreman logs why and claims nothing until a person fixes it (running lanes
go on). `hyp claim` itself still does not fetch. A transient fetch failure (exit `1`: no
network, no App) is logged as `fetch failed, claiming from the checkout as it is` and the claim
goes ahead; a stale base costs a rebase, a skipped claim costs a lane. A `--dry` foreman
only says it would fetch. Its time limit is 330 seconds, over fetch's own 5 minutes.

**Pause and per-run budget.** Two guards stop new claims without touching running lanes (no
lane's session is ever killed to enforce either):

- `hyp foreman pause [-C dir] [--reason text]` writes `foreman.pause` in the project's state
  directory (`~/.hyperion/state/<project>/foreman.pause`, mode 0600); `hyp foreman
  resume [-C dir]` removes it. Neither needs a GitHub credential. While paused, `hyp status`
  prints a leading pause line (`--json` stays the lane array), `hyp tick` withholds
  `claim_next` (setting `claim_blocked: "paused"`), and the foreman claims nothing;
  running lanes go on, and once the pause is cleared the foreman claims again.
- `--max-claims N` (at most `N` successful claims in one foreman run) and `--until TIME` (RFC 3339,
  `YYYY-MM-DDTHH:MM`, or `HH:MM`) or `--for DUR` (resolved once at startup to an RFC 3339
  end time) cap a run. A form without an offset is read in the host's zone, and the start line
  prints the end time in UTC and in that zone (`can-claim --json` gives `until` and
  `until_local`). An `HH:MM` that has already passed today is refused with both readings,
  not moved to tomorrow. Past either, `hyp foreman can-claim` and `hyp tick` withhold claiming
  (`max_claims` or `until`), and the foreman logs that it will claim nothing more in this run
  while continuing to watch running lanes. `hyp foreman can-claim [-C dir] [--claims n]
  [--max-claims n] [--until time | --for dur] [--json]` runs the same decision from the
  command line and writes nothing; the foreman takes it before every claim (prior to the
  fetch) and fails closed on a damaged pause file.

**Halt.** `hyp foreman halt [-C dir] [--reason text]` is the one stop for the whole project: it
writes `foreman.halt` beside `foreman.pause` (same directory, mode 0600, same shape) and journals
`foreman_halt` with the reason on the project's `foreman` journal item. While it stands,
`hyp foreman can-claim` stops with `halted` (checked before the pause), `hyp tick` plans no act for any
lane (action `none`, no ops, no failure record: no wake, reopen, push, rebase, escalation, park
or Needs you), and the foreman, which carries out only what is planned, claims nothing and
logs why; it keeps the claim it owes, so it claims again once the halt ends. No lane is killed: turns,
worktrees and journals stay as they were. A merged pull request still closes its lane (a board fact),
with `claim_blocked: "halted"`. `hyp status` prints a leading halt line (`--json` stays the lane
array); `hyp next` and `hyp brief --me` show it too (`foreman.halted` in their `--json`). `hyp foreman
resume` clears the halt and the pause together and journals `foreman_resume` when a halt was cleared;
`hyp lane release` does not clear a halt. A damaged halt file fails closed, like a damaged pause file,
until `resume` removes it. `hyp plan` still shapes the board during a halt: it claims nothing.

### Operator intercepts

Decided in `docs/adr/0024-operator-intercepts.md`, and built, but for one part: the foreman does
not yet wake an idle lane just to read a note (`docs/lane-contract.md`). Only the operator runs
them, from a session on a host that holds the project's state and outside any lane's worktree; a
lane runs only `hyp lane report`. None adds a board Status, and a note or reason is scanned with
`commands.scan` and kept to one size-capped line.

| Command | Journal | Status after | The foreman next |
|---|---|---|---|
| `hyp lane say <item> "<msg>"` | `say` | unchanged | Carries the note under Operator note in the lane's next brief, shown once; a working lane reads it next turn. No wake budget spent. **Not built:** waking an idle lane once to read it. Refuses an item with no lane |
| `hyp lane hold <item>` | `hold` | unchanged | Takes no act on the lane: no wake, reopen, escalation, deadline failure or move to In review. The slot stays taken; `hyp status` shows it held; a merged pull request still closes it. Idempotent |
| `hyp lane release <item>` | `release` | unchanged | Resumes normal ticks; deadlines and the wake budget count from the release. Idempotent; does not clear a halt |
| `hyp lane stop <item> [--to Ready\|Inbox]` | `stop` | Ready (default) or Inbox, Lane cleared | Ends the lane's turn with its processes and frees the slot; keeps the branch, worktree and any open pull request. A later claim refuses to overwrite the kept branch and names it |
| `hyp lane override <item> --reason <text>` | `override` (reason, gate, head SHA), then a `say` carrying the reason | the status it left (In progress), lane intact | The reason reaches the lane as an operator note in its next brief; the wake budget for that kind starts over, as at any Needs you. Refuses without a reason (exit 2), an item not in Needs you, or an unlisted gate, changing nothing. `hyp stats` counts overrides |
| `hyp foreman halt [--reason text]` (see Halt above) | `foreman_halt`, `foreman_resume` | unchanged | Claims nothing and acts on no lane, as if all were held, until `hyp foreman resume` (which clears a pause too). No session is killed; `hyp status` and `hyp brief` show it |

`override` lifts only the same-failure Needs you (the same failure kind and signature twice in a
row, a kind a wake can fix, whose reason says "same failure twice") and the one `hyp lane report`
made (failure kind `blocked`). The gate is read from the item's latest `needs_you` entry, not
named by the operator; an item in any other Needs you is refused with the kind named. It never lifts the owner's approval, a human gate
(`gates.human`, the tier L gate), CI, or the verdict at the head; the list is closed.

### Quota split: `hyp stats`

The split of the weekly quota between operator and factory is an estimate, and `hyp stats` says
so and names its basis (`estimate_basis` in `--json`). With a `lane_hours` budget it is the
factory lanes' hours against the budget. Otherwise each factory lane counts as the median weekly
cost of the last 10 finished lanes of its pool, Size and model class, where at least 3 have a
reading, and as the pool's `per_lane` where they do not. The operator has the rest of what the
account used.

A factory estimate larger than what the account used is not clamped: the split is unknown.
`split_unknown` says why, the factory and operator figures are left out, and so is merged per
factory quota-week (`factory_per_quota_week_unknown`). With several pools, one unknown pool
makes the host's sum unknown.

### Cost by model: `hyp stats`

`hyp stats` prints one row per exact model, effort level and Size (`cost_by_model` in `--json`),
so a new release or level can be judged on measured cost and outcome. It takes every lane of the
period, operator-run ones included; aborted claims are left out. A row has its lanes, the median
weekly and short window cost with the number of lanes that had a reading, the first-push green
rate and the wakes per lane. A median of fewer than 3 readings is marked as too few to compare
(`too_few`). The model is the claim's, never its class, so two releases of one family are two
rows. A lane the foreman escalated reads `first>second`, since its cost covers both. A lane with
no recorded effort or model shows `unknown`. A quota reading covers the whole account, so lanes
that ran side by side share it. The report predicts nothing: pacing still buckets by model class.

### Comparing runners: `hyp stats`

`hyp stats` sets headless lanes beside the pane lanes of periods before ADR 0035 (operator-run
lanes are neither): lanes,
first-push green, wakes per lane, turn-end delay (the median time from the Stop hook's passing
verdict to the push) and cost per merged change (what every closed lane spent, over those that
merged). Cost is the quota estimate for both and, for headless lanes, the measured dollars and
tokens. `--by size,model` prints the same per Size x harness/model cell, as claimed, and marks
a cell with fewer than 5 lanes as `thin`.

### Looking at CI: `hyp watch <pr>`

One pass, never a wait. `<pr>` is `12`, `#12`, `owner/name#12` or the pull request's URL. It
prints a JSON verdict:

| Verdict | Meaning | Kind |
|---|---|---|
| `pending` | Checks are running or queued, inside their deadlines | |
| `green` | Every check that counts passed (`success`, `neutral`, `skipped`) | |
| `red` | A check failed, or the branch conflicts with its base | `ci_failed` (`failure`, `timed_out`), `ci_cancelled`, `ci_infra` (`startup_failure`, `stale`, a job never started), `action_required`, `conflict` |
| `no-start` | A check was still queued, or none reported, `deadlines.ci_start_minutes` after the push (`deadlines.ci_minutes` while GitHub has not judged mergeability, below) | `ci_no_start` |
| `deadline` | Checks were not done `deadlines.ci_minutes` after the push | `ci_deadline` |
| `merged`, `closed` | The pull request itself ended; `closed` means without a merge | `pr_closed` |

Rules the verdict keeps:

- Every terminal state is mapped. A conclusion GitHub adds later, or a completed check with
  none, counts as failed: nothing advances on a state nobody has read. A status that is not
  completed (`queued`, `in_progress`, `waiting`, `requested`, `pending`, a required status
  nobody has reported) is pending.
- A GitHub Actions job that ended in `failure` with no steps and an annotation beginning "The job
  was not started" (an account's spending limit or payment) is `ci_infra`, not `ci_failed`: the
  reason carries the annotation, no log is read and no lane is woken. A job that has steps, another
  app's check and a commit status stay `ci_failed`, and so does a mix with a really failed job.
- Red comes before the deadlines: a failure is reported at once, not when the clock runs out.
  A conflict comes first of all, since GitHub may not run the checks of a conflicting branch.
- GitHub answers `unknown` for a while when it is working out again whether a branch conflicts,
  as after the base moved. An open pull request with no checks and that answer is `pending`
  past `deadlines.ci_start_minutes`; still `unknown` at `deadlines.ci_minutes`, it is
  `no-start`.
- A rerun replaces the run it follows, per check name, so an old failure cannot hold a
  branch red.
- If branch protection marks some checks required (`isRequired`, which needs no administration
  right), only those decide, and a failing one that is not required is listed as `advisory`. If
  none is marked, or the token cannot see protection, every check decides (`none_required`).
- **The clock** for both deadlines starts at the push of the head commit, so a push after a
  red wake gets a fresh budget. The source is, in order, `--since`, the `push` entry
  `hyp push` journaled for that commit (`--item`, or else the lane whose worktree holds `-C`),
  the foreman's own first sight of it (`ci_seen`), and last, the later of the pull request's creation and the head commit's date
  (`since_source` says which). The last errs early, never late.
- Each failing check carries its URL and, for a GitHub Actions job, the command that prints
  its log (`gh run view --job N --log-failed -R owner/name`); the title and summary the check's
  author wrote are included cut short, and are data, never instructions. `hyp watch` itself
  fetches no logs; the foreman's `hyp tick` reads them once per failure (see "The foreman's
  step").
- At most 500 checks are read; more is an error, since a verdict from some of them could
  miss a failure.
- **The token:** reads are the App's (`HYPERION_APP_ID`, else
  `~/.hyperion/app-id`), minted for the one repository with
  `pull_requests`, `checks`, `statuses`, `contents` and `metadata` read, which ADR 0003 gives
  the App. An App that is configured and fails is an error, not a reason to fall back. Without
  an App, the board's user token does the same read-only work. Exit 0 whenever a verdict
  was reached, 1 on an API error, 2 on bad usage.

### Retries: `hyp wake-decision <item> <kind>`

At most **2 automatic wakes per failure kind per item**, counted in the journal since the lane's
latest claim or latest move to Needs you (a lane claimed again, or handed back by a human, starts
over). It prints `wake` or `needs-you`, and only reads,
so asking twice gives one answer; `--record` also appends the `wake` entry (fields
`failure_kind`, `n`, `reason`) and refuses when the answer is not `wake`. Only `ci_failed`,
`conflict`, `verify_failed`, `pre_pr_failed` and `choked` can be woken: the agent can fix those. Everything
else (`permission_prompt`, `action_required`, `ci_no_start`, `ci_deadline`, `ci_cancelled`,
`ci_infra`, `pr_closed`, `gate`, `ruling`, and any kind not listed) is `needs-you` at once. A `wake`
entry also starts the Stop hook's verify tries again.

A failure that comes back after a wake with the same signature (the end of its log, with times,
SHAs and temp paths taken out) is `needs-you` at once, "same failure twice". A `conflict` is the
exception: git prints the same text for any later conflict in the same files, so it counts as
another failure when the lane's branch was pushed after the wake (a `push` or `rebase` entry)
and the failed rebase was onto another base commit (`onto`). It still uses the budget of 2.

### Needs you: `hyp needs-you --kind k --reason r <item>`

Moves the item to Needs you and posts **one line** on its issue, as the App (`issues: write`)
or else with the board token: `hyperion: needs you (lane 2): ci_failed: <reason>`. The reason
is cut to one short line and loses any `@`. It journals `needs_you` (kind, reason,
`previous_status`, whether the line was posted) and, with `--screen`, keeps the last 100 lines
of the screen it is given as `<item>.screen.txt` beside the journal. With `--kind ruling`, it scans
the question with `commands.scan`, writes `ruling = <reason>` into the item's `hyperion` block
(for drafts and issues alike) before moving the item to Needs you, and posts the one-line
comment when the item is an issue (ADR 0020). It is safe to call on every tick: an item already
in Needs you whose line was posted is left alone, and a line that failed to post is posted by
the next call without moving the item again (exit 1 until it is). `hyp board move <item> "Needs
you"` stays a plain status change and posts nothing.

### Recording a ruling: `hyp ruling <item> --answer <text>`

Records the operator's decision for an item in Needs you that is awaiting a ruling (ADR 0020).
Accepts `--answer <text>` or `--answer-file <file|->` (non-empty, no `\x00`, at most 4000 bytes)
and `--json`. Refuses without writing if the item is not in Needs you, if it is not awaiting a
ruling (neither a non-empty `ruling` field in its `hyperion` block nor a pending `needs_you`
journal entry of kind `ruling`), or if `commands.scan` stops the answer or updated body.
Otherwise it appends a dated entry (question and answer) under `## Rulings` in the item's body
and clears `ruling` from its `hyperion` block, moves the item back to `previous_status` from
the local journal (`Ready` still checks the Ready contract and falls back to `Inbox` if unmet;
with no `previous_status`, moves to `In progress` when `Lane` is set, else `Inbox`), and
journals `ruling` (`question`, `answer`, `from_status`, `to_status`).

### Telling a stalled lane from a working one: `hyp choke <item>`

Given the pane as `--screen-hash h`, its text with `--screen file|-` (hyp hashes it), or its
state with `--pane alive|exited|missing`, it answers `working`, `turn-ended`, `choked`,
`stale`, `permission-prompt`, `parked` or `operator`. It compares the lane's heartbeat with
the history of the screen's hash, kept beside the journal in `<item>.choke`.

| Answer | When |
|---|---|
| `operator` | The lane is operator-run (`hyp claim --self`): it has no pane or heartbeat to compare, and is never judged |
| `parked` | The lane hit a harness usage limit (`parked` entry in its journal) and waits for its reset |
| `permission-prompt` | The last beat is a `permission_prompt` notification, or the screen asks for a yes in its last lines and has not changed for 20 seconds (a harness with no hooks) |
| `turn-ended` | The Stop hook beat after the lane's latest claim, wake or resume, or (for a harness with no Stop hook) the pane stayed at its idle prompt with a clean worktree. A Stop the foreman already answered with a wake or resume does not count |
| `stale` | The lane's pane is missing or its harness exited, or both the heartbeat (or claim/wake) and the last screen sample in `<item>.choke` are older than `--frozen-minutes` (default 10) |
| `choked` | On a fresh screen sample, the heartbeat and the screen were both still for `--frozen-minutes` (default 10), or a `verify` ran past `lane_turn_minutes` plus 2 minutes |
| `working` | Anything else: a recent beat, or a fresh screen sample that changed |

The heartbeat of a lane that has not beaten yet is its claim; with no live pane or no sign of
life (beat or screen sample) within the frozen window, a lane reads as `stale` with its age
rather than `working`. `hyp choke` judges by what it is
given; the foreman judges a lane by its turn lock ("Headless lanes"). A choked or stale lane is
reopened within the wake budget for `choked`; past it, the item goes to Needs you.

### The lanes: `hyp status`

`hyp status [-C dir] [--max-lanes n] [--no-checks] [--json]` prints a leading line showing the
number of running lanes and the width in force (`lanes: <running>/<width>`, with `(ceiling
<project.max_lanes>)` when narrowed by `--max-lanes`, `$HYPERION_MAX_LANES` or `[host] lanes`). When
`foreman.pause` is set, a line shows the pause even when no lanes are running. Without
`--no-checks`, a line says when the foreman's claims wait because the default branch's CI is red
(see "A red default branch"). A line also says when claims wait because the agent-context check
refused one, with the file, the commit and what makes it trusted (`docs/lanes.md`, "Claiming a
lane"). Then one
tab-separated line per lane (an item whose Lane is set), by slot: item id, issue reference,
board status, lane, activity (`working`, `turn-ended`, `permission-prompt`, `choked`, `stale`,
`parked`, `operator` for an operator-run lane, or `other-host` for a lane another host
claimed), age of the last sign of life (heartbeat, or screen last seen / claim), pull request,
verdict, branch, title; `-` for nothing. `--json` prints lane objects (array), with the
worktree, `last_sign_age_seconds`, and the reason. `--no-checks` reads only the board and local
state. Without it, one more line per stale claim lock follows
the lanes (`stale claim lock on <item>: host <id>, <age> old, and the board shows no lane`, with
the `hyp lane done --force` that clears it); `--json` stays the lane rows.

### The operator's brief: `hyp brief --me`

`hyp brief <item>` writes a lane's brief; `hyp brief --me [--json | --markdown] [--peek]` is the
other reader of the same word: it briefs the operator on the project, from the board, the
journals and open pull requests, as `hyp next` reads them (it runs the same code once, so the
two cannot disagree). It changes nothing on GitHub or the board. Sections, in this order:

1. **Needs you**: first, claims waiting because the agent-context check refused one
   (`agent-context`) or the default branch's CI is red
   (`default-branch`, with the commit and failing checks); pull requests with green CI that await review or are approved, items in
   Needs you and why, stale claim locks (`stale-lock`: a lock on GitHub older than 15 minutes
   on an item the board shows with no lane, with the `hyp lane done --force` that clears it;
   `hyp next` lists them too, and none is deleted by reading), and Ready items a human gate
   (`[gates] human`) holds back.
2. **In flight**: each lane with its pull request and CI verdict (`hyp status`'s rows).
3. **Since last brief**: the journal's events after the last brief, and Inbox items created
   after it. Events are `claimed`, `in-review`, `closed` (the lane was closed, which the
   foreman or `lane done` does after a merge, or `forced`), `failed` (a try budget, a taken-back
   claim, a failed push, `pre_pr` or rebase) and `needs-you`. The journal holds no "merged":
   a merge is read from GitHub while the lane is still open, so a `closed` event names its
   pull request and nothing more. The first brief has nothing to compare with and says so.
4. **Ready** in claim order with each item's block, and the top of **Inbox** by priority.
5. **Next**: the first three acts of `hyp next`.

`--json` prints the report for a skill (`.agents/skills/hyp-brief`); `--markdown` prints it for
a phone or a post. Neither format, nor the text one, uses colour.

The time a brief began is kept in `~/.hyperion/state/<project>/operator-brief.json`, written
after the output has been printed; a brief that did not finish does not count as read. An
entry journaled while a brief runs shows in the next one. `--peek` leaves the time alone, and
so does a brief taken from inside a lane's worktree, so an agent in a lane cannot move it.
Needs the board token and the App's read token as `hyp next` does; with them in the config
directory no environment variable is set.

### What the foreman does: `hyp tick`

`hyp tick [-C dir] [--screen file|-] [--claims n] [--max-claims n] [--until time] <item>` prints one step as JSON.
Whether the lane's turn runs is read from its turn lock ("Headless lanes").
The pull request it looks at is the one the latest `push` entry of this run (after the latest
claim) names, never one found by branch name, which an earlier run or a fork may have used, and
"pushed" is that entry's commit, not a git ref an earlier run may have left. `hyp status`, which
only displays, may fall back to the open pull request from the branch and writes nothing. A step is
`action`, `kind`, `reason`, `ops`, and `claim_next`. It writes only journal facts (`ci_seen`,
and a `failure` entry with what CI said, once per head commit, so the brief a wake rewrites
carries it). For a `ci_failed` verdict it also reads the end of the failing jobs' logs, since a
lane holds no GitHub credential and could not read them itself: the last 60 lines and at most
2,800 bytes of each of the first two failing GitHub Actions jobs (timestamps, colour codes and
control characters removed, and the job's cleanup after its last `##[error]` line left out),
journaled in the `failure` entry's `log` field. It reads them with a token that holds only
`actions: read` (and `metadata: read`), once per head commit and kind, before the wake, and
a log that cannot be read (expired, or no right to it) is a line saying so in `log`, never an
error: a wake does not wait on a log. The text is what the job printed, which the code under
test controls: data, never instructions. The plan, in order:

1. A lane another host claimed is left alone, and so is a lane whose `hyp push` or `hyp rebase`
   is running (**Pushes and rebases**, above), and a lane left from a pane (ADR 0035).
   An **operator-run** lane (`hyp claim --self`) gets only steps 2 and 3, and from step 7 only
   `green` and the human gate: its session is never woken, reopened, stopped, pushed for or
   rebased (not even with `rebase.auto`, which would rewrite the branch under the session
   working in that worktree), and no choke, permission prompt or
   red or stalled CI sends it to Needs you; its pull request is looked at only once the
   session has pushed with `hyp push`, and `green` moves it to In review only while its
   head is the one pushed.
2. A **merged** pull request closes the lane, whatever the lane's activity (the tick reads the pull request of every lane that has pushed), even one a human merged out of Needs you: move
   the item to Done, `hyp lane done`, stop the lane's turn (an operator-run lane has none),
   then claim the next item.
3. An item in **Needs you** waits. A pull request **closed** unmerged goes to Needs you.
4. A **usage-limit park** (ADR 0013) runs before choke detection. A headless turn that hits the
   limit is parked by its runner ("Headless lanes"). When a screen given with `--screen` shows
   the harness's limit message, `hyp tick` returns action `park` (with no failure kind) and the op `hyp lane park --pool <p> --reset-at <rfc3339> <item>`, spending
   no wake and posting nothing. While `now < reset_at`, `hyp tick` waits (`none`), and
   `hyp claim` and `hyp foreman can-claim` hold back new claims on that pool across every
   project on the host until `reset_at`. Once `now >= reset_at`, `hyp tick` returns action
   `resume` to `reopen` the lane's session with the resume prompt and run `hyp lane resume`,
   which journals `resumed`. The wake budget ignores `parked` and `resumed`, and `parked` is
   never a valid failure kind.
5. A permission prompt goes to Needs you at once. A **choked** lane, or one whose turn died
   with no Stop, is resumed within its budget, then goes to Needs you. A turn that was asked for
   and has not begun is given 3 minutes (about three ticks) to take the turn lock before the lane
   is judged. A `choked` wake journaled within 3 minutes of a claim does not count against the
   two wakes.
6. A turn that ended with verify failed twice is woken (`verify_failed`), within its budget.
7. A turn that ended with commits not pushed — or with a non-empty `.hyperion/review-reply.md`
   written after a review wake, even with no code change — gets **`hyp push`** from Hyperion: a
   lane holds no credential. When the branch was already pushed in this run and its history was
   rewritten (the last pushed commit is no longer an ancestor of `HEAD`, for example after the
   lane rebased itself to resolve a conflict), the op passes `--force`, leased on what `hyp`
   last pushed so no commit someone added on GitHub is ever dropped. If `.hyperion/review-reply.md`
   is present (a regular file, never a symlink), `hyp push` scans it with `commands.scan`
   (`comment`) before minting any token, posts it as a pull-request comment from the App,
   removes the file once posted, and requests the review again. No commits at all, or two
   failed pushes (`push_failed` entries `hyp push` journals), go to Needs you. A push stopped by
   `commands.pre_pr` is not a failed push: `hyp push` journals `pre_pr_failed` for that commit,
   and while the branch is still at that commit the foreman does not push again but wakes the
   lane (`pre_pr_failed`), within its two wakes, after `hyp brief` has put the command's output
   in the brief; then Needs you. A new commit is pushed (and checked) again. The foreman gives
   `hyp push` and `hyp rebase` long enough for every slot wait and check they may run, and the
   push after them (**Pushes and rebases**).
   **Tier M reviewer.** Before it pushes a head, when the item is tier M, the plan is action
   `reviewer` with the op `hyp reviewer`, whether or not `review.reviewer` names a reviewer: with
   `"none"` the step only journals `reviewer_skipped` (`why = "off"`) and the push goes on. It
   runs once per head commit: a `reviewer_passed`, `reviewer_blocked` or `reviewer_skipped` entry
   for that SHA ends it), after the `pre_pr` check above, so no review is spent on a head
   `hyp push` already refused. A passed or skipped review lets the push go on. A blocked one
   wakes the lane (`reviewer_blocked`, within its two wakes, after `hyp brief` has put the
   findings in the brief); a new commit is read again, and the review that blocks after the
   lane was sent back twice goes to Needs you (`reviewer_rounds`). A non-blocking finding never
   stops a push. An operator-run lane is not reviewed: no foreman acts on it.
8. With the push in place, when `[merge] auto` is set in `.hyperion.toml` on the repository's
   default branch (read through GitHub, never from the worktree) and the pull request is open,
   not a draft, not under a human gate, and its diff touches no agent-context files, the foreman
   arms GitHub's auto-merge once per pull request through **`hyp automerge --item <item> <pr>`**
   (immediately after `hyp push` opens the pull request, via a follow-up `hyp tick`) and logs the
   result. When `hyp push` itself armed the pull request (see "Arming auto-merge", below), it
   journaled `automerge` or `automerge_failed` for it, which counts as the one attempt, so the
   foreman does not arm again; a second arm would only find it already on. When `merge.auto` is unset, nothing is armed and nothing is logged as an error. If
   arming fails, `automerge_failed` is journaled so `hyp brief --me` reports it (under In flight
   and Since last brief) and the lane is not failed or blocked.
9. Next, **reviewer feedback** is checked before CI verdicts
   ([`adr/0016-review-requested-wakes.md`](adr/0016-review-requested-wakes.md)): a submitted
   `CHANGES_REQUESTED` review authored by a non-bot login in `[review] reviewers` (read from
   `.hyperion.toml` on the repository's default branch, never from the worktree), of the lane's
   current head or submitted after its last push, and not superseded by a later `APPROVED`
   review from the same reviewer, wakes the lane once (waits for `Stop` during a turn; plain
   `COMMENTED` reviews and anyone else's reviews are ignored). On rounds 1 and 2, `hyp tick`
   moves the item from In review to In progress (when In review), runs `hyp lane review-wake`
   to journal `review_wake` with the review ID (spending no CI wakes), rewrites the brief with
   a bounded "Review to address" section above "Last failure", and wakes the lane with fixed
   text. The lane fixes or pushes back in `.hyperion/review-reply.md` and never resolves review
   threads; ending its turn with neither a commit nor a reply goes to Needs you
   (`review_no_reply`). A third `CHANGES_REQUESTED` review on the same pull request does not
   wake the lane: the item goes to Needs you (`review_rounds`) with
   `three review rounds: the spec may be unclear`.
10. Otherwise the verdict decides: `pending` waits; `red` wakes the lane (after
   `hyp brief` rewrites its brief and `wake-decision --record` spends the budget) or, for a
   kind a wake cannot fix, goes to Needs you; `no-start` and `deadline` go to Needs you;
   `green` goes to In review through `hyp in-review`. When `[rebase] auto = true` is set in the
   project's adapter, an open, non-draft `green` pull request (whether moving to review or
   already In review, not under a human gate, and not `changes_requested`) whose GitHub merge
   state is `BEHIND` on the default branch gets one `hyp rebase` (only while the lane is idle,
   never while working). If `hyp rebase` fails and journals `rebase_failed`, the next tick
   wakes the lane for `conflict` (with the conflicting files in the brief) or `verify_failed`
   within its two-wake budget, or hands `attribution`, `rebase_error`, `stopped` and exhausted
   budgets to Needs you.

   A **conflicting** pull request (`red`, `conflict`) gets `hyp rebase --for-conflict` before
   any wake, with or without `[rebase] auto`: a lane may not fetch, so until Hyperion does,
   its `origin/<default>` holds nothing to conflict with. A rebase that succeeds is pushed and
   wakes nobody. One that fails is answered on the next tick as above, so a conflict wakes the
   lane with the files and the steps in its brief; a failed `commands.pre_pr` wakes it
   (`pre_pr_failed`), and two failed pushes go to Needs you. It is asked for once per head:
   the run journals `rebase_started`, and if it left nothing else to act on (a refusal, a
   failed fetch, one failed push, a branch that already holds the base) the lane is woken for
   `conflict`. A lane whose diff touches agent-context files is not rebased: it goes to Needs
   you, as for any failure. A conflict wake may first `wait` for another lane (**Conflicts
   take turns**).

**Gates.** An item under a `gates.human` label (on the issue or in its `hyperion` block) is
never moved to In review: when its CI is green it goes to Needs you with kind `gate`, and a
person decides. No other item is advanced past In review either. There is no merge code: the
human merges, and the foreman then closes the lane.

A Claude lane woken for a failure (any wake but `choked`) starts a fresh session (ADR 0028):
`hyp lane fresh-session <item>` gives its record a new session ID, and
`hyp lane start --reopen --prompt` runs the next turn with, as its first prompt, the brief and a
short failure note (`docs/lane-contract.md`, "CI, wakes and gates"). A turn that was cut off
resumes its session (`claude --resume`). Either way what runs and the settings come from the
state directory (`hyp lane record`), never from the worktree. CI output is never put in the
prompt; the failure note is part of the harness's arguments, fenced as data.

`hyp in-review [--pr url] [--sha sha] <item>` moves the item to In review and posts
`hyperion: ready for review: <url> (CI is green)`, the same way `needs-you` does; it is repeatable.
When the lane has a pushed head (from `--sha`, which `hyp tick` passes from the green pull request's
head, else its latest `push` entry in the journal) and a pull request, it also posts or updates one
App comment on the pull request carrying the deterministic proof line plus `, CI green at <sha>`
(built from the journal and board with no model text, and scanned with `commands.scan` as `comment`
before any token is minted): a new head appends a new line to that comment, and the same SHA is
never duplicated. It does not request a reviewer, because the adapter names no one to ask.

### Journal entries the foreman adds

`push` (`sha`, `branch`, `pr`, `url`, `summary`, what the change is in the lane's words or those of `--body-file`, `body_hash` when the push wrote a body Hyperion composed, and `review_reply` / `review_reply_error` when `.hyperion/review-reply.md` was present; written by `hyp push` in a lane), `push_failed`, `pre_pr_failed`
(`sha`, `branch`, `reason`, plus `command`, `exit`, `timed_out`, `output` — the last 8000 bytes — when `commands.pre_pr` failed, or `verdict` when refused because the head's verdict was not `pass`; `hyp push`
stopped before pushing, and the brief shows it as the last failure), `pre_pr_skipped` (`sha`, `command`, and `relied_on`: the `time`, `kind` and `source` of the pass; written by `hyp push` in a lane), `automerge` (`pr`, `method`,
and `already` when auto-merge was already on; written by `hyp automerge --item`),
`automerge_failed` (`pr`, `error`; reported in `hyp brief --me`, never fails the lane), `rebase`
(`branch`, `onto`, `from`, `sha`; `hyp rebase` pushed a rebased branch) and `rebase_failed`
(`failure_kind`, `reason`, `output`, `files`, `onto`, `from`; the branch was put back),
`rebase_started` (`from`; written by `hyp rebase --for-conflict`), `conflict_wait` (`on`, `name`, `files`), `ci_seen`,
`failure` (`failure_kind`, `head`, `reason`, `output`, and for `ci_failed` `log`), `wake` (`failure_kind`, `n`, `reason`),
`review_wake` (`review_id`, `pr`, `author`, `head`, `round`, `submitted_at`, `body`, `comments`; written by `hyp lane review-wake`),
`reviewer_passed`, `reviewer_blocked` and `reviewer_skipped` (`sha`, plus findings or `why`; written by `hyp reviewer`, see "The tier M reviewer"),
`parked` (`pool`, `harness`, `reset_at`, `reason`, `screen_hash`; written by `hyp lane park`),
`resumed` (`pool`, `reset_at`; written by `hyp lane resume`), `needs_you` (`failure_kind`, `reason`, `previous_status`, `commented`), `report` (`reason`; written by `hyp lane report`, followed by `needs_you` with kind `blocked`), `ruling` (`question`, `answer`, `from_status`, `to_status`; written by `hyp ruling`), `follow_up` (`id`, `act`: `added` or `dropped`, `draft`; written by `hyp follow-ups`) and `review_requested`. Names are in `internal/lanerec`. Decided and not yet built (ADR 0024): `say`, `hold`, `release`, `stop`, `override`, `foreman_halt` and `foreman_resume`.

The claim lock adds three, written by `hyp claim` and `hyp lane done`: `lock_broken` (`ref`, `host`,
`since`, `age_seconds`: a claim deleted a stale lock), `lock_release_failed` (`ref`, `error`) and
`lock_released` (`ref`: a rerun of `lane done` deleted what a failed delete had left).
