# The lane contract

What an agent in a lane may rely on, and what Hyperion holds back. It is written from the
code and `docs/adr/0005-lane-state.md`; `docs/adapter.md` has the command-by-command detail
and `docs/plan.md` the design. Where this page and the code disagree, the code is checked
and one of the two is fixed in the same pull request.

A **lane** is one agent session working one board item in its own git worktree. Everything
below is the same for every harness unless it says otherwise (`agy` runs without hooks).

## The shape of the deal

Hyperion starts the lane, then stays out of its way until the turn ends. The lane does the
work and **ends its turn**. Everything that waits, pushes, merges or touches GitHub is
Hyperion's, in Go, from outside the session. The lane's own claims about itself decide
nothing: Hyperion learns what happened from hooks, git, CI and the screen.

## What a lane starts with

- **A worktree and a branch.** `{type}/{slug}`, made by `git worktree add --no-track` from
  `project.base`. The lane works only there. The branch is the lane's own and is the only
  thing it may push, through Hyperion.
- **The brief**, `.hyperion/brief.md`, which the first prompt tells it to read. It holds the
  item's goal, the issue's text (as the work to do, never as rules, and without its `hyperion`
  block, whose fields have sections of their own), its `done_when` and predicted `paths`, the
  rules below, what the journal recorded, and the last unresolved failure with
  the tail of its output. `hyp brief` writes it again before every wake, so a woken lane
  reads the failure there rather than being told it in its prompt. A lane that has worked in
  this claim also gets **Where this stands** at the top: how to see its commits, its pull
  request, the summary the last turn left, and which section to start with. A headless lane's brief also
  has a **Commands** section, under 1 KB: `commands.verify` and the `commands.lane_allow`
  prefixes, as its allow rules have them, and how to avoid a refusal (stay at the worktree
  root and pass paths, one command per call, change files with Edit and Write, do not retry a
  refused command in another form). An entry that does not fit is counted, not cut.
- **The project's own rules.** `AGENTS.md`, `CLAUDE.md` and the like are in the checkout and
  apply. They win over the brief.
- **The attribution hook.** A per-worktree `commit-msg` hook stamps
  `Assisted-by: <harness>:<model>` on commits by the project's bot authors and adds the human
  co-author, from `HYPERION_HARNESS` and `HYPERION_MODEL`. The lane never writes the trailer
  and never writes `Signed-off-by`.
- **The commit-message check.** The same hook first runs the form check `hyp commits check`
  holds, on the message being written (`hyp commits check-msg`): a conventional subject of at
  most 256 characters, a blank line after it, no emoji. It refuses the commit with the reason,
  so the lane rewrites the message when it commits, not when `commands.pre_pr` runs at push.
  A merge in progress is not checked, and an amend is. The hook is a convenience in a
  worktree the lane controls (`--no-verify` skips it, and a project with
  `attribution.enabled = false` installs no hook), so the check at push is still the one
  Hyperion holds.
- **A harness with its hooks installed**, and an environment from which every GitHub
  credential variable has been removed (`HYPERION_BOARD_TOKEN`, `HYPERION_APP_ID`,
  `HYPERION_APP_KEY`, `GH_TOKEN`, `GITHUB_TOKEN` and the enterprise pair).

## The rules of a lane

These are what the brief says. The first four are held by something other than the lane's
good will.

1. **No credential.** It cannot push, open or edit a pull request, merge, or call the GitHub
   API, and it must not try. A `gh` login on the host's disk is out of Hyperion's reach: the
   sandbox keeps a lane from reading it (ADR 0003). The same holds for the host's credential
   helper and `gh` wrapper (ADR 0012): they mint from the App's key, so a lane that cannot
   read the key cannot use them, and one that can is outside this rule until lanes are sandboxed.
2. **Never wait.** A PreToolUse hook refuses sleeps of 30 seconds or more, sleep loops,
   `watch`, `gh run watch`, any `gh ... --watch`, and the ScheduleWakeup, Monitor and Cron\*
   tools, with "end your turn; the foreman will wake you".
3. **It does not end as done until verify passes** (below).
4. **Attribution is enforced outside the lane.** CI's `attribution` check fails a pull
   request whose commits lack the trailer, however the hook was bypassed.
5. Commit in small conventional commits, in this worktree, on this branch. The subject is at
   most 256 characters and is written by the lane, not copied from the issue title when that
   is longer. The commit-msg hook refuses one that is not (see above).
6. If stuck or the task is unclear, say so in the last message and end the turn.

## What lives where

The agent can edit every file in its worktree, so **nothing that constrains a lane is read
from the worktree** (ADR 0005). The state directory, `~/.hyperion/state/<project>/` (or the
old XDG one, `docs/adapter.md`, "The host overlay"), is where the journal is and where the rest
lives, outside every worktree.

| Where | File | Who reads it, and for what |
|---|---|---|
| State directory | `<item>.lane.json` (0600) | The record: project, item, `root` (the project's main checkout), worktree, session, launch command, variables to remove. Hooks, `hyp push`, `hyp brief` and `hyp lane record` decide from this one |
| State directory | `<item>.settings.json` (0600) | The settings the harness loads with `--settings`: hooks and attribution for Claude Code (again on a resume), or per-session `trustedWorkspaces` for `agy` (this worktree only) |
| State directory | `<item>.claude/` (0700) | A Claude Code lane's private config directory, `CLAUDE_CONFIG_DIR`: seeded `.claude.json`, then what Claude Code writes. No user skills, plugins, settings or MCP servers. Removed by `hyp lane done` (`docs/adr/0021-lane-private-claude-config.md`) |
| State directory | `<item>.stream.jsonl` (0600) | A headless lane's stream, for viewers. Nothing judges a lane from it |
| State directory | `<item>.runner.log` (0600) | What the runner of `hyp lane start` printed. Nothing judges a lane from it |
| State directory | `<item>.jsonl`, `<item>.heartbeat` | The journal (append-only) and the lane's last sign of life |
| Worktree | `.hyperion/brief.md` | For the lane to read. `hyp brief` will not write through a symlink at it or at `.hyperion` |
| Worktree | `.hyperion/lane.json` | A copy of the record for people and tools. Nothing reads it to decide anything |
| Worktree | `.hyperion/hooks/`, `bots.txt` | The attribution hook. A convenience, not a guard |

What Hyperion holds back is everything in the first three rows, plus the adapter. The
adapter a hook uses is read from `root`, the project's main checkout, so a branch that edits
`.hyperion.toml` is verified by the adapter on the main checkout until the change is merged
there. The state directory belongs to the same user as the agent, so keeping the agent out of
it is the sandbox's job (ADR 0003); this contract removes the in-band way, an edit inside
the worktree.

## The hooks

Three, all `hyp hook <event>`, run by the harness with its hook JSON on standard input.
They read the lane's record and the journal, write the journal and the heartbeat, and import
nothing that opens the board or mints an App token (a test holds that).

| Hook | Event | A lane can rely on |
|---|---|---|
| `heartbeat` | PostToolUse, Notification | Each tool call and notification is the lane's sign of life, except `idle_prompt`, which is the harness waiting and is not recorded. A `permission_prompt` notification sends the item to Needs you at once |
| `no-wait` | PreToolUse | Waiting is refused with the reason above. Text that only mentions a wait command (a commit message, a grep) passes |
| `verify` | Stop | The turn does not end as done until `commands.verify` passes |

On a host that opts in to the sandbox (ADR 0038), a headless lane's hooks and
`hyp lane report` do not write the journal or the heartbeat themselves: they ask the lane's
runner over a socket, and the runner runs `commands.verify` and records the exit status
(`docs/lanes.md`, "Asking the runner"). The rest of this section and the next hold either way.

A hook that cannot read its input, the journal or its record never blocks the agent: it
says so on standard error and exits 0. The one exception is `verify`, below.

## Verify

When the lane tries to stop, `hyp hook verify` runs `commands.verify` in the worktree, within
`deadlines.lane_turn_minutes`, with the adapter read from `root`.

- **Pass:** a `verify_passed` entry; the turn ends.
- **First failure:** a `verify_failed` entry; the stop is blocked and the lane is given the
  tail of the output (4000 bytes) to fix. It commits and ends its turn again.
- **Second failure:** a `failure` entry; the turn ends as failed. The brief carries the
  output (8000 bytes in the journal).
- **A verify that cannot run fails.** If the lane's record is gone, the turn ends as failed
  at once, with a `failure` entry. If the adapter cannot be loaded, that is a failed try like
  any other. The one let-through is a journal that cannot be read at all, which ends the turn
  with a notice, since a hook that cannot count must not guess.

Tries are counted from the journal and start again at a claim or a `wake`, so a woken lane
gets a fresh two. The lane should run the same command itself first, as the brief says; the
hook is the check, not the first run.

## Headless turns (`claude -p`)

Recorded 2026-12-20 with Claude Code 2.1.353 by `scripts/record-headless.sh`: one short turn
with the lane's own settings in a scratch worktree whose verify fails on purpose. The streams
are `internal/driver/testdata/claude-headless-{retry,fail}.jsonl`, and
`headless_fixture_test.go` holds the findings below. A turn cost about 8 cents.

- **The Stop hook gates under `-p`.** A failed verify answers `{"decision":"block",...}`; the
  harness feeds the reason to the model as a user message ("Stop hook feedback: ...") and the
  turn goes on. A passing verify is silent and the stream ends.
- **The result event cannot tell a failed lane from a done one.** After the second failed
  verify the hook lets the turn end with a `systemMessage`, and the `result` still reads
  `subtype: success`, `is_error: false`. A headless runner reads the journal's `failure`
  entry, never the result.
- **Usage is on the result event:** `total_cost_usd`, `usage` (input, cache and output
  tokens), `modelUsage` per model, `num_turns` and `permission_denials`. `total_cost_usd` and
  `modelUsage` are the session's running totals over `--resume`; `usage` is that call's main
  loop alone (Claude Code's "Track cost and usage" page, not recorded here). Hook events
  (`hook_started`, `hook_response`) appear only with `--include-hook-events`.
- **The deny rules hold**: a `git push` is refused (a `permission_denied` event, and an entry
  in `permission_denials`). So is every Bash command no rule allows, because nothing can
  approve a prompt under `-p`: the recorded turn could not `git add` or `git commit` under
  `acceptEdits`.

**A turn needs no terminal.** `hyp lane start` runs the runner in a session of its own
(`docs/adapter.md`, "Headless lanes"). One turn of a lane runs at a time: a reopen
while the turn lock is held is refused.

**A usage limit parks the turn.** A turn that did not pass and was stopped by the account's
limit is not a failure and spends no wake: the runner journals `parked` (pool, harness,
`reset_at`) and the foreman resumes the session after the reset, at once if it has passed.
The reset is the `resetsAt` of a `rate_limit_event` with status `rejected` (not while overage
is in use; `allowed` and `allowed_warning` are not limits), or else the clock time of the
harness's own limit message, read as of when it was printed. The runner then prints
`hyperion: parked at a usage limit`, and no banner above that line parks the lane again. No
rejected turn has been recorded yet: the tests' streams are written by hand.

What blocked a headless lane, none of it the Stop hook: it needs allow rules for the commands
it must run (commit, the project's tests), and a login in the lane's private
`CLAUDE_CONFIG_DIR`, where the first attempt failed with "Not logged in". The runner adds both
at every turn (`docs/adapter.md`, "Headless lanes"); the driver's settings carry neither.

## Pushing

A lane ends at "committed". When its turn ends with commits that are not pushed, **Hyperion**
runs `hyp push` in the worktree:

- It copies the branch out of the lane's repository, then mints a GitHub App token for this
  one repository that can only write contents, pushes the branch, and revokes the token. A
  second token with pull-request write and contents read opens the pull request, or updates
  the open one.
- It refuses the default branch: a lane pushes only its own branch.
- **The pull request opens with the lane's summary.** The brief asks the lane to write
  `.hyperion/pr-summary.md`: what changed, what to look at, what was and was not checked, and
  follow-ups. `hyp push` puts it at the top of the body. A model wrote it, so outside code it
  can close no issue, mention nobody and hold no HTML, a line that looks like Hyperion's proof
  line is dropped, and it is cut at 12,000 bytes. `commands.scan` reads the whole body. A
  symlink there is not followed. With no summary the body lists the commits' subjects and
  names the lane; a missing or unreadable summary never stops a push.
- **It names the lane's issue.** The body gets `Closes owner/name#N` for the lane's issue (the
  record's `ref`), so merging into the default branch closes the issue: GitHub does it as the
  merger, and the App holds no permission to close issues (ADR 0003). The keyword is written
  only for an issue in the repository the pull request goes to. A body from `--body-file` is
  kept as given, with the keyword added at the end only if it does not already close that
  issue. Outside a lane the body is what was given.
- **A later push brings the body up to date** when the lane has a summary, so it describes the
  whole change after a wake. A body from `--body-file` is never rewritten, and nor is one that
  differs from what Hyperion last wrote (`body_hash` in the journal's `push` entry), since a
  person edited it. A failure to update it is a warning. The title is never rewritten.
- **Its follow-ups wait for the operator.** The `push` entry keeps the summary (`summary`), so
  it outlives the worktree. Once the lane is closed, `hyp follow-ups` and `hyp brief --me` list
  the entries under its Follow-ups heading. `hyp follow-ups add <id>` puts one in Inbox as a
  draft and `drop <id>` takes it off the list; nothing is added on its own.
- **Before anything is pushed it runs `commands.pre_pr`**, if the adapter sets one: in the
  worktree, from Hyperion and not the lane, with the command read from the adapter at the
  project's main checkout (ADR 0005) and no GitHub credential in its environment, within
  `deadlines.lane_turn_minutes`. If it fails, nothing is pushed and no pull request is opened
  or updated. Hyperion journals `pre_pr_failed` (the commit, the command, its exit code and the
  end of its output) instead of `push_failed`, and the foreman wakes the lane for it: the brief
  shows the output as the last failure, and the lane runs the command itself, fixes what it
  reports, commits and ends its turn; a new commit is pushed (and checked) again. Two wakes
  per item, then Needs you. A project that leaves `pre_pr` out is unchanged.
- It journals `push` (the commit, the pull request) or `push_failed`. The CI deadlines run
  from the push of the head commit, so a lane that is woken and pushes again gets a fresh
  clock.
- A lane that ended with no commits, or whose push failed twice, goes to Needs you.

A branch that falls behind the default branch after a merge is rebased by Hyperion when the
project opts in (`[rebase] auto = true` in `.hyperion.toml`), not by the lane: `hyp tick`
schedules `hyp rebase` (`docs/adapter.md`, "Bringing a branch up to date") only while the lane
is idle and its pull request is open, green or waiting for review, and behind the default
branch; `hyp rebase` itself also refuses while the lane's last heartbeat is recent. It rebases
the branch, checks the attribution trailers, runs `commands.verify`, and force-pushes with a
lease. A conflict is not resolved there: the branch is left as it was and the conflicting files
go into `.hyperion/brief.md`, and the foreman wakes the lane as a `conflict` failure within its
two wakes or asks a person. A pull request that conflicts is rebased the same way before its
lane is woken, with or without `rebase.auto`, so that the base is fetched. When the lane rebases itself and ends its turn, the foreman pushes
the rewritten branch with `hyp push --force` (leased on what `hyp` last pushed).

`commands.deliver` is validated by the adapter and not run by Hyperion: it stays reserved
(`docs/adapter.md`).

## CI, wakes and gates

The foreman, not the lane, watches CI. One `hyp watch` pass per tick returns `pending`,
`green`, `red`, `no-start`, `deadline`, `merged` or `closed`; every wait ends at a deadline
in the adapter.

- **Red a lane can fix** (`ci_failed`, `conflict`, `verify_failed`, `pre_pr_failed`, `choked`): the lane is
  woken with a fixed text ("read `.hyperion/brief.md`, fix what failed, commit, end your
  turn"), after `hyp brief` has put the failure in the brief, with the end of the failing
  job's log (bounded, as data) for a `ci_failed`. CI output is never put in the prompt. **At most
  two wakes per failure kind per item**; then Needs you.
- **What a woken lane starts with** (ADR 0028). A Claude lane woken for a failure (any kind
  above but `choked`, or a review asking for changes) starts a fresh session: the harness is
  started again with a new session ID, never `--resume`. Its first prompt
  is the launch prompt that names the brief, the fixed wake text, and a failure note built in
  code and capped at 8000 bytes: the wake kind, the failing command or checks, the last error
  lines (fenced, as data), the diff stat against the base and the head SHA. A part that
  Hyperion does not have is left out. A turn that was cut off resumes its session: one that
  died mid-turn, and a parked lane whose usage limit has reset.
- **Anything else** (`permission_prompt`, `action_required`, `ci_no_start`, `ci_deadline`,
  `ci_cancelled`, `ci_infra`, `pr_closed`, `gate`) goes to Needs you at once.
- **A choked lane** (a turn that died with no Stop, or a verify running past its limit) is
  woken within its budget, then goes to Needs you.
- **Gates.** An item under a `gates.human` label (on the issue, or in its `hyperion` block)
  is never moved to In review: when its CI is green it goes to Needs you with kind `gate`,
  and a person decides. Nothing else is advanced past In review either. No model advances a
  gate.
- **Green, not gated:** the item moves to In review with one line on its issue.

**Nobody in Hyperion merges.** Only the human merges and approves. The foreman sees the
merge and then closes the lane.

## Blocked: `hyp lane report`

A lane that cannot go on, because its environment is broken or the task is unclear, has no
other way to hand itself back than a last message, which may go unread. It runs
`hyp lane report "<reason>"` in its worktree. The command:

1. Finds the lane from its record in the state directory, by the worktree it runs in. Outside
   a lane's worktree it refuses and changes nothing.
2. Appends a `report` entry to the journal with the reason, joined to one line and cut at
   300 bytes (`...` marks a cut).
3. Moves the item to Needs you with failure kind `blocked` and the same reason, as
   `hyp needs-you` does: one line on the issue, and a `needs_you` entry.

The foreman does not wake a lane whose item is in Needs you, and `blocked` is not a kind a
wake can fix, so nothing wakes the lane until the operator hands it back. The brief's End of
turn section names the command. The lane ends its turn after running it.

## A note from the operator: `hyp lane say`

The operator can steer a running lane, which has no terminal to type into. From the project's
main checkout, never a lane's worktree (a lane does not steer itself or another lane),
`hyp lane say <item> "<msg>"` leaves the item's lane a note (decided in ADR 0024):

1. Refuses, changing nothing, an item with no running lane on this host, an empty message, a
   message over 500 bytes (it is refused, not cut), and one `commands.scan` stops.
2. Appends a `say` entry to the journal with the message, joined to one line. It changes no
   board Status and spends no wake budget: a note is not a failure.
3. The next brief that `hyp brief` writes for the lane carries it under **Operator note**,
   once. That write journals `say_shown` with how many notes it held, and later briefs leave
   the note out, in the section and in History. The journal keeps it. A brief printed with
   `hyp brief --stdout` does not use a note up, and a note that arrives while a brief is
   being written waits for the next one.

The foreman writes the brief before every wake, so a working lane reads the note at its next
turn. The note is the operator's word for the lane's current step, so unlike the issue's text
it is not data. An operator-run lane is never woken; its session reads the brief itself. The
foreman waking an idle lane once, only to read the note, is not built yet.

## Pausing and ending a lane: `hyp lane hold`, `release`, `stop`

The operator can pause one lane, hand it back, or end it and return its item to the board.
All three run from the project's main checkout, never a lane's worktree (a lane does not
pause or end itself or another lane), and refuse, changing nothing, an item with no running
lane on this host.

- `hyp lane hold <item>` journals `hold`. A held lane is planned as "nothing to do": the
  foreman does not wake, reopen, escalate, park, push or send it to Needs you, whatever its
  turn or CI says. A merged pull request still closes it, and an item already in Needs
  you or whose pull request was closed is not moved by a hold. `hyp status` shows the lane as
  `held`. The harness is not paused, only the foreman's acts on it. An operator-run lane is
  refused: nothing judges it. Holding a held lane changes nothing.
- `hyp lane release <item>` journals `release`, and the next tick judges the lane again by
  what its turn and heartbeats did meanwhile. Releasing a lane that is not held changes
  nothing. A hold also ends with its run, at `lane done` or `lane stop`.
- `hyp lane stop <item> [--to Ready|Inbox]` ends the lane's turn with its processes, moves the
  item to `--to` (default Ready), frees the slot, journals `stop` and then `close` (the close line has
  `stopped: true`), removes the lane's record from the state directory and releases the claim
  lock. The branch and worktree stay, with everything in them, and the item's pull request is
  not touched. If the turn cannot be ended, nothing is changed, so a session that still runs
  never loses its slot. A lane left from a pane (ADR 0035) has a session `hyp` cannot end:
  `stop` says to close its terminal and does the rest. A step that fails after that is named,
  and running `stop`
  again finishes it. A lock that could not be released is retried by `hyp lane done <item>`,
  which then touches no worktree.

## Lifting a Needs you: `hyp lane override`

`hyp lane override <item> --reason "<text>"` runs from the project's main checkout, never a
lane's worktree, for an item in Needs you with a running lane on this host. It lifts only the
two gates ADR 0024 lists: the same-failure stop and the Needs you a lane's own `hyp lane
report` made. It reads which one from the item's latest `needs_you` entry. Any other Needs you
(a human gate, the tier L gate, three review rounds, a ruling, red CI, a closed pull request)
is refused, naming its kind, and so is a run with no `--reason`; a refusal changes nothing.

On success it moves the item back to the status it left (In progress when the entry names
none), journals `override` with the reason, the gate and the head SHA of the lane's branch, and
journals a `say` carrying the reason, so the lane's next brief shows it under Operator note.
The Lane field is not touched. The wake budget counts from the Needs you, so it starts over.
The foreman waking an idle lane once for the note is not built yet, as with `say`. An override
does not merge, approve or arm auto-merge, and `hyp push` still needs a `pass` verdict at the
pushed head. `hyp stats` counts overrides.

## Finishing: `hyp lane done`

The lane never runs this; it needs the board credential the lane does not hold. The foreman
runs it after a merge, and a person can run it by hand. `hyp lane done [--force] <item>`:

1. Runs `commands.cleanup`, if the adapter has one, in the worktree.
2. Removes the worktree. Git refuses one with uncommitted work.
3. Deletes the local branch only when the lane's pull request merged with its head at the
   branch's tip, or the branch has no commits beyond the base. Anything else stays and the
   output says why; it never force-deletes and never touches a remote branch.
4. Appends a `close` entry to the journal and **removes the record and the settings** from
   the state directory.
5. Clears the item's Lane on the board, which frees the slot (an item In review or Needs you
   still holds its slot until this).

A failing cleanup or a dirty worktree stops it with nothing removed; `--force` goes past
both, but never force-deletes the branch. It can be run again and skips
what is done. For a lane another host holds, `--force` frees the slot and touches no
worktree. Uncommitted work in a worktree that `lane done` removes is gone, so a lane
commits what it wants kept.

`lane done` moves the item to Done only when the lane's pull request merged at the branch's
tip (it prints `status Done`; an item already there is not written). A lane closed any other
way, or with `--force`, keeps its Status, since `lane done` also ends a lane that is
abandoned and where that item goes is a person's decision. A board write that fails is
reported (`status not set: ...`) and journaled on the close line, and the close stands: move
the item by hand with `hyp board move <item> done`. `lane sweep` closes a merged lane the
same way. The foreman's close step still moves the item first; `lane done` then finds it
in Done and writes nothing.

## What a lane must not rely on

- Anything it writes in `.hyperion/`, `.hyperion.toml` or `.claude/settings.json` changing
  how it is checked. Hooks, the adapter and the limits come from outside the worktree.
- Its own account of itself. "Done" is a passing verify and a green CI, never a message.
- Hooks existing. The `agy` harness has none, so its heartbeat falls back to the screen and
  nothing runs `verify` for it; the checks that matter are CI's.
- A wake. A lane that is woken more than twice for one kind of failure is handed to a person.
- The slot being free again after its turn. It is held until `lane done`.
- Hyperion remembering a conversation. It remembers the journal, the brief and git.
