# Lanes

How a lane is claimed, runs, is held by its hooks and is finished.

This is part of the reference that starts at [`adapter.md`](adapter.md). A section named here
and not found in this file is in the index there.

## Claiming a lane

`hyp claim [--attended] [--self] [--model m] [--effort level] [--harness h] [--max-lanes n] [--repo owner/name] [<item>]` does these, in this order.
Everything that can refuse comes first, before anything changes on GitHub; the one change
that comes before the board's is the claim lock (step 5).

1. Load the adapter; resolve the effective lane width (`--max-lanes`, else
   `$HYPERION_MAX_LANES`, else `[host] lanes` of the host overlay, else `project.max_lanes`; 1 to `project.max_lanes`); check the board
   has a Lane field and `project.base` names a commit (it does not fetch; run `git fetch`
   first).
2. Take a lock on the project (a flock in the state directory), so two claims on one host
   cannot pick the same item. It stays, as the cheap first filter; it cannot see another host
   (step 5).
3. Pick the item and its slot (above); choose a free branch `{type}/{slug}` (a numbered
   `-2`, `-3` if the name is taken) and worktree path from `project.worktree`. A name is taken
   when a local branch or the worktree path has it, when `origin` (where `hyp push` sends it)
   has the branch, or when any pull request there, open, merged or closed, ever came from it,
   even with the branch deleted. When GitHub cannot be asked, the claim refuses with the
   reason before anything is written. Then choose the
   harness (the first of `harness.order` that is installed) and resolve the model: `--model`
   or `$HYPERION_MODEL` always wins as `pinned` (for `--self`, the session's model; otherwise
   for every lane in the run); without one, a `model:<class or name>` label on the item (or in
   its `hyperion` block) pins that item, mapping `small`, `medium` or `large` through
   `[models.<harness>]` with nearest-mapped fallback. A model is required because the
   attribution trailer names it.
4. Check agent-context files ([`adr/0017-agent-context-trust.md`](adr/0017-agent-context-trust.md)),
   before the first change on GitHub: read `[context] extra` from `.hyperion.toml` on the
   default branch through GitHub, compare the agent-context files on `project.base` against
   the default branch's (refusing before any change on GitHub if they differ), and check
   provenance for each file's last commit on the default branch (either a merged pull request
   into the default branch with a code-owner `APPROVED` review on the final head against
   `CODEOWNERS` of the base before the merge, or an owner's verified signature, never
   `web-flow`). Provenance is cached by commit SHA in the state directory. An API error
   refuses the claim (fail closed). If the files differ or provenance does not hold, the claim
   refuses and `context_refused` is journaled. The cause is the project's, not the item's, so
   **the item stays Ready**: it is not moved, converted or commented on
   ([`adr/0040-context-refusal-holds-claims.md`](adr/0040-context-refusal-holds-claims.md)).
   The refusal is kept in the state directory (`foreman.context`) until a check passes.
   `hyp foreman run` then claims nothing, while running lanes go on: it runs the check again
   before its next claim once the default branch has moved, and every ten minutes besides (an
   approval given after the merge moves nothing). `hyp status`, `hyp brief --me` and the
   foreman's log give the file, the commit and what makes it trusted: a pull request that a
   code owner other than its author approved (or an owner's signed commit).
5. Take the item's **claim lock** on GitHub ([`adr/0019-several-hosts-one-board.md`](adr/0019-several-hosts-one-board.md)):
   create the reference `refs/hyperion/claims/<item>` (the board item's ID) in the repository
   of `project.base`'s remote, through the API as the App, never `--repo`: every host must
   reach the same name. GitHub creates a name once (HTTP 422 the second time), so of two hosts
   that claim one item, one gets it and the other is told. The reference points at an
   annotated tag object whose message is JSON (`project`, `item`, `host`, `time`); `host` is
   a random ID the first claim writes to `host.id` in the state directory, never the
   machine's name, because the repository's references are as public as the repository. Then
   the board is read again, and the item is passed over if it now holds a lane (a host that
   has not upgraded takes no lock).
   - A claim that **loses** says `claimed on another host (host <id>, <age> ago)`. A bare
     claim then takes the next Ready item, from the pick on; a claim that named the item
     refuses, with that message, before any write.
   - A lock older than 15 minutes on an item the board shows with no lane is **stale**. The
     claim says so on standard error, deletes it only if it still names the tag it judged
     stale, appends `lock_broken` to the item's journal and tries the create again, which is
     the tie-break when two hosts do this at once. A lock younger than that is never broken.
   - Any other API error refuses the claim and leaves nothing behind (fail closed).
   - A claim that fails after taking the lock, at any later step, deletes it again.
   - `hyp lane done` deletes it (below); `hyp status`, `hyp next` and `hyp brief --me` list
     the stale ones and never delete one.
   - **Not yet built** from the ADR: the slot locks that hold `max_lanes` across hosts, and
     `hyp doctor`'s list of locks. Until then two hosts can still pick one
     free slot for two different items.
   - The App needs `contents: write` on the repository, which ADR 0003 gives it for pushes.
     That GitHub accepts references outside `refs/heads/` and `refs/tags/` through this API as
     the App, that no branch ruleset or workflow trigger reacts to them, and that it accepts
     a tag object without a `tagger` from an installation token, is not verified here: the
     tests use a fake that behaves as the documented API does.
6. A draft becomes an issue, in `--repo`, else the repository of `project.base`'s remote.
   An item that is already an issue is not converted again. The board's token must see the
   repository: on a user-owned board with a private repository that is a classic token with
   `project` and `repo` (ADR 0022); with `project` alone the conversion fails with `Could not
   resolve to a Repository`.
7. `git worktree add --no-track -b {type}/{slug} <path> <base>`. On a host that sandboxes its
   lanes, a clone instead ("A sandboxed lane's directory", below).
8. Write the lane's record and harness settings to the state directory, and the brief, a
   copy of the record and the attribution hook into the worktree's `.hyperion/` (below).
9. Set Lane to the slot and Status to In progress, and append a `claim` line to the journal
   (recording `harness`, `model`, `model_class`, which is `small`, `medium`, `large` or
   `pinned`, and the `host` ID).

If anything after step 7 fails, the worktree and branch are removed, the lane is freed, the
claim lock is deleted and a `claim_aborted` line is journaled; the item is Ready again, as an
issue if step 6 ran. The
command prints the lane as JSON: item, ref, lane,
branch, worktree, root (the project's main checkout, where the adapter is read from), brief,
session, settings, harness, model, `model_class` (`small`, `medium`, `large`, or `pinned`),
`mode` (set to `operator` for a `--self` lane, else absent), and `launch` (the argument vector,
the environment to set, and the variables to remove).

### A sandboxed lane's directory

With `[host] sandbox = "bubblewrap"` in the host overlay (ADR 0038), a launched lane's directory
is not a linked worktree but a repository of its own, made with `git clone --shared` at the same
path. It borrows the main checkout's objects, so what the lane commits or rebases is written in
the clone alone. A `--self` lane is the operator's session and keeps a worktree. Elsewhere in
these documents, "worktree" means either.

- `hyp claim` writes the clone's config: the main checkout's remotes at their real URLs, its
  remote-tracking refs, the `user.name` and `user.email` in force there, and the lane's branch.
  No other local config is carried over.
- The clone's hooks are its own. The project's hooks are copied into `.git/hooks` at the claim
  (also with attribution off), and the lane's `commit-msg`, which runs the project's after it,
  goes there with its list of authors. A later change to a project hook does not reach the clone,
  and git's checkout hooks do not run at the claim.
- Git that `hyp` runs in the clone has hooks, `core.fsmonitor` and submodule recursion off.
- While any clone borrows from it, the main checkout has `extensions.preciousObjects` set:
  `git gc` removes and repacks no objects there, and `git prune` and `git repack -d` refuse.
  `hyperion.borrower` in its config lists the clones. The last one to go turns pruning on again,
  unless it was already off before `hyp`. Delete a clone by hand and `hyp lane sweep` releases it.
- `hyp lane done` and `hyp lane sweep` fetch the lane's branch into the main checkout before they
  remove the directory, and never move a branch there backwards. Without `--force`, `lane done`
  refuses a clone with uncommitted work, submodules checked out, a branch that cannot be fetched,
  or commits elsewhere that the main checkout does not hold. With `--force`, a branch that cannot
  be fetched as it is goes to `refs/hyperion/saved/<branch>`.
- `hyp lane stop` keeps the clone, and the branch is only in it until the clone is removed.
- `hyp claim` refuses to run from inside a clone.

### Operator-run lanes: `hyp claim --self`

With `--self`, the session that runs the claim works the lane itself, in its worktree: the
operator's own agent, not a harness Hyperion starts. The claim does every
step above, refusals included (the model is still required, since the trailer names it), and
then the lane is marked operator-run: `mode` is `operator` in the record and in the `claim`
journal line, `launch.argv` is empty, no harness settings or hooks are written (nothing starts
a harness to read them), and `launch.env` holds the `HYPERION_HARNESS` and `HYPERION_MODEL`
the session's commits need, for the attribution hook. The harness is `--harness`, else
`$HYPERION_HARNESS`, spelled as the trailer does (`claude-code` or `agy`); none, or any other
name, refuses the claim, since a guess would put the wrong harness in every trailer. No harness
binary has to be installed. `hyp lane start` refuses to start or reopen it.

A Claude Code lane also records the effort level its session ran at, as `effort` in the lane's
record and the `claim` journal line: `--effort`, else `$CLAUDE_EFFORT`, which Claude Code sets
for the commands a session runs. It is the level **at claim time**: a later change of level is
not seen. Nothing is launched, so it is a fact about the lane and never a setting.
`$HYPERION_EFFORT` is for lanes Hyperion launches, and a `--self` claim neither records it nor
refuses because of it. An unknown `$CLAUDE_EFFORT` warns, records no level and lets the claim
go on; an unknown `--effort` is refused. With any other harness `--effort` is refused and
`$CLAUDE_EFFORT` ignored. The `cost` in the `close` line, when there is one, carries the
claim's `effort`.

The brief says the lane is operator-run: the session verifies, pushes with
`hyp push` and rebases with `hyp rebase` itself, and reads CI from `hyp status` or `hyp next`.

The lane still holds its slot and its place on the board, and the foreman still watches it, but
never acts on the session: no wake, reopen, stop, push or rebase, and no
choke or Needs you for want of a turn or a heartbeat (`hyp status`, `hyp choke` and `hyp next`
show it as `operator`). What the foreman still does touches the board only: it closes the lane
after its pull request merges, moves the item to In review when CI is green on the head
the session pushed (and no changes are requested), and sends it to Needs you when it is under
a human gate, its pull request was closed unmerged, or its pull request reaches a third
`CHANGES_REQUESTED` review round. A red pull request or a `CHANGES_REQUESTED` review stays on
`hyp next`'s list for the operator (even while a foreman runs), and `/hyp-advance` addresses
review feedback under the same rules and three-round cap. See "What the foreman does". The
foreman sees a pull request only after a `hyp push` from the lane, which journals it.

### The lane's files

**The rule: nothing that constrains a lane is read from its worktree.** The agent can edit
every file in its worktree, `.hyperion.toml` and `.hyperion/` included, so a hook, the
foreman or a reopen that took a command, a path, an environment or a limit from there would
be taking it from the agent. What constrains a lane lives in the state directory,
`~/.hyperion/state/<project>/` (the journal's own; `docs/adapter.md`, "The host overlay", says
when the old XDG directory is used), which holds, per item:

| File | What |
|---|---|
| `<item>.lane.json` | The lane's record, as `hyp claim` printed it (`mode` is `operator` for a `--self` lane), with `root`: the project's main checkout. Hooks, `hyp push`, `hyp brief` and `hyp lane record` read this one. Mode 0600; removed by `hyp lane done` |
| `<item>.push.lock` | Held by `hyp push` for as long as it pushes the lane (**What may run beside a tick**, below). Empty |
| `<item>.stream.jsonl` | A headless lane's stream, every turn's (`[lab] lane_runner`, above). Mode 0600; kept after `hyp lane done`, without partial messages |
| `<item>.runner.log` | The output of a headless lane's runner started by `hyp lane start`, every turn's. Mode 0600; kept after `hyp lane done` |
| `<item>.settings.json` | The per-lane settings loaded with `--settings`: hooks and attribution for Claude Code, or per-session `trustedWorkspaces` (this worktree only) for `agy` (below). Mode 0600; removed by `hyp lane done`. An operator-run lane has none |
| `<item>.claude/` | A Claude Code lane's private config directory (`CLAUDE_CONFIG_DIR`, "What a lane inherits" below, which also says where it is). Mode 0700; holds `.claude.json`, which `hyp claim` seeds, and what Claude Code adds while the lane runs. Removed by `hyp lane done`, `hyp lane sweep` and the undo of a failed claim. A `--self` lane and an `agy` lane have none |

A file here is replaced whole, through a temporary `.write-*.tmp` beside it, and so is the
worktree's `lane.json`. A process killed during a write leaves that temporary file. Removing any
lane's state also removes the ones here that are more than an hour old; one left in a worktree
goes with the worktree.

The adapter the Stop hook runs `commands.verify` from is `root`'s, not the worktree's: a
branch that edits `.hyperion.toml` is verified by the adapter on the project's main checkout
until that change is merged there. The command itself runs in the worktree. A hook finds its
lane by the project and item on its command line (in the settings file, which is outside
the worktree) or, without them, by the worktree among the records in the state directory;
a verify that cannot read its record fails the lane, with a `failure` in the journal, and
never passes it. A lane claimed before records moved has none: claim it again.

What stays in the worktree is for the agent to read, or is checked elsewhere:

A worktree's `.hyperion/` directory ignores itself (`.gitignore` holds `*`):

| File | What |
|---|---|
| `brief.md` | What the lane starts from (below). `hyp brief` writes it again, and refuses to write through a symlink at `brief.md` or `.hyperion` |
| `lane.json` | A copy of the record, for people and tools to read. Nothing reads it to decide anything |
| `hooks/`, `bots.txt` | The attribution `commit-msg` hook and the authors it stamps |

The attribution hook stays in the worktree on purpose: it is a convenience, not a guard. An
agent that edits it or points `core.hooksPath` elsewhere produces a commit without the
trailer, and CI's `attribution` check fails that pull request. The state directory is
the same user's, so keeping an agent out of it, and out of the project's main checkout, is the
sandbox's job (ADR 0003); what this rule removes is the in-band way, an edit inside the worktree.

**The brief** is plain markdown built from facts, never from a session's account of itself:
the issue's text, its `done_when` and `paths`, the rules of a lane (no credential, never wait,
end the turn, run `commands.verify`), what the journal recorded, a bounded **Review to
address** section above **Last failure** when woken for a reviewer's `CHANGES_REQUESTED`
review (the review body and its inline comments, with the standing of an operator's
`/hyp-advance` steer; quoted text from anyone else stays data), and the last failure, if a
later pass has not resolved it. A failure's output is cut to its last 6000 bytes and fenced so
it cannot close the fence.

**The commit-msg hook** stamps `<attribution.trailer>: <harness>:<model>` from
`HYPERION_HARNESS` and `HYPERION_MODEL` (set when the harness starts: `claude-code` or `agy`)
on commits whose author is in `attribution.bots`, and adds `human_coauthor`. On those commits it
first removes every `Co-authored-by` line (a harness adds its own by default) and adds back only
`human_coauthor`; it does that outside a lane too, where it stamps no trailer. `hyp push`
then refuses, before any token, a commit it would add that breaks the policy: no trailer, a
co-author other than `human_coauthor`, or a sign-off by a bot. It chains to the
project's own `commit-msg`. Git hooks are shared by every worktree of a repository, so the
lane's hooks are installed for the worktree alone: `core.hooksPath` is set in the worktree's
own config (this turns on `extensions.worktreeConfig` for the repository), and each of the
project's other hooks is passed through. With `attribution.enabled = false` nothing is
installed.

The same hook first checks the message with `hyp commits check-msg` (the form `commits check`
holds: conventional subject of at most 256 characters, a blank line after it, no emoji) and
refuses the commit with the reason. It skips a merge in progress and, if the binary cannot run,
says so and lets the commit through: `commands.pre_pr` at push is the check that holds.

## Lane hooks

Three subcommands are what a harness calls. They read the harness's hook JSON on standard
input and answer on standard output, in Claude Code's contract. Each takes `--project` and
`--item`, which the lane's settings file supplies; without them the hook finds its lane by the
harness's directory among the records in the state directory, and outside a lane does nothing
and exits 0. They never touch the board
or the App.

| Command | Event | What it does |
|---|---|---|
| `hyp hook heartbeat` | PostToolUse, Notification | Writes `<state>/hyperion/<project>/<item>.heartbeat` (the latest only): time, event, session, tool, and for a Notification its type, so a `permission_prompt` is visible. An `idle_prompt` notification (the harness waiting after a turn) is not recorded: it is no work, and it would replace the Stop. The Stop heartbeat (`Stop`, or `StopBlocked`, with `failed` when the budget ran out) is written by `verify`, after it has run, so the foreman never sees a turn end that is about to be sent back |
| `hyp hook no-wait` | PreToolUse | Denies waiting: a `sleep` of 30 seconds or more or one in a `while`/`until`/`for` loop, `watch`, `gh run watch`, any `gh ... --watch`, and the ScheduleWakeup, Monitor and Cron* tools. The agent is told "end your turn; the foreman will wake you". Commands are read as shell words, so text that only mentions these (a commit message, a grep) passes, and `sh -c '...'` is looked into |
| `hyp hook verify` | Stop | Runs `commands.verify` in the worktree, within `deadlines.lane_turn_minutes`. With `host.verify_slots` set it first waits for a slot; the wait is journaled, is not part of verify's own limit, and does count toward a headless turn's limit (`docs/adapter.md`, "Verify slots"). A pass lets the turn end. The first failure blocks the stop and gives the agent the output; the second ends the turn as failed (`failure` in the journal, `failed` in the heartbeat). Tries are counted from the journal and start again at a claim or a `wake`. In a lane it signs its answer with `hyperion: hook verify` on standard error, so that a viewer of the stream can tell it from another Stop hook |

**Asking the runner.** With `[host] sandbox = "bubblewrap"` in the host overlay (ADR 0038), a
headless turn's runner alone writes for the lane. It serves a unix socket for as long as
`claude` runs, in a new temporary directory of its own (mode 0700, the socket 0600), and names
it in `HYPERION_RUNNER_SOCKET`. With that set, `heartbeat`, `verify` and `hyp lane report` read
no record and write nothing: they ask over the socket. `no-wait` needs nothing and answers by
itself.

- One connection carries one JSON request and one reply. The requests are `heartbeat`
  (`event` of `PostToolUse` or `Notification`, `session`, `tool`, `notification_type`,
  `message`), `report` (`reason`) and `verify` (`session`). Anything else, any other field
  included, is refused, so a request names no project or item (they are the runner's) and
  carries no verdict.
- For `verify` the runner does what the Stop hook does: it runs `commands.verify` from `root`'s
  adapter in the worktree and journals the exit status it saw. The command runs in a sandbox of
  its own ("A sandboxed turn"). Verifies run one at a time. Once the turn has ended as failed, no further verify runs in it. A verify
  still running when the turn ends is killed and leaves no verdict and no try.
- Everything a lane starts can reach the socket: it inherits `HYPERION_RUNNER_SOCKET`, so a
  test or script that runs `hyp hook` or `hyp lane report` asks the lane's real runner. A
  project's tests should unset it. Nothing is started for an asker whose connection has ended:
  no verify, report or heartbeat, and nothing is journaled for it. A verify lasts only as long
  as that connection: one that runs when the asker goes is killed, with no verdict and no try.
  The Stop hook waits for its reply, so its verify runs and is recorded. A report the runner
  has started is finished, even if its asker goes or the turn ends; the runner waits for it,
  for at most 2 minutes.
- A hook that cannot reach the runner never blocks the agent. A `verify` that cannot writes no
  verdict, so the runner journals the turn as a `failure`.

Without the opt-in there is no socket and the hooks work as above.

### A sandboxed turn

On a host that opted in, the runner starts `claude` inside bubblewrap, so `claude` and all it
starts die with the turn. The sandbox is an empty filesystem holding:

| Shown | What |
|---|---|
| read and write | the lane's clone and its `CLAUDE_CONFIG_DIR`; a private home and `/tmp`, thrown away with the turn |
| read only | the system directories and `host.sandbox_read_only`; `claude` and `hyp`; a copy of the lane's settings; the main checkout's `.git/objects`; the runner's socket |
| read only, inside the clone | `.git/config`, `.git/hooks`, `.git/commondir`, `.git/objects/info/alternates`; `.git`, `.git/objects` and `.git/objects/info` are mounts of their own, so none can be moved aside |

The environment is built from an allow list (`PATH`, the locale, `TERM`, `TZ`, the user and
shell names), with what the claim set, the Claude token, the socket, `XDG_CACHE_HOME` (in
the lane's config directory, so caches that follow it last from turn to turn) and
`HYPERION_SANDBOX=bubblewrap`. The host's deny list is never shown: for a project that asks
for it, `hyp push` checks it on the host (`docs/adapter.md`, "The deny list").

The commands that run the lane's code outside its turn each run in another sandbox of their
own: `commands.verify` (the runner's and `hyp rebase`'s), `commands.pre_pr` (`hyp push`) and
`commands.cleanup` (`hyp lane done`). It holds the clone and the same read-only paths, without
the config directory, token, settings or socket. Its home and caches start empty and are thrown
away with it, so the lane's turn cannot write them and nothing it wrote outside its clone
reaches the command; a toolchain that fetches dependencies does so at every run. The main
checkout is shown, read only, when the command names `{root}`. The turn's sandbox never shows
it, so a lane cannot run such a command itself.

A command there has the environment of the allow list above and `HYPERION_SANDBOX`, and
`cleanup` also its `HYPERION_` variables: no other variable of the host's reaches it. It cannot act on anything
outside the clone, so a `cleanup` that stops containers or removes files elsewhere fails or
does nothing, and it cannot remove the clone's directory itself.

Nothing runs unsandboxed instead:

- `hyp claim` runs a trial before it changes anything, and refuses when it fails. A sandboxed
  lane also needs Hyperion's home (`hyp home move` on a host that still uses the old
  directories).
- Before a turn starts (claim, start, reopen, and in the runner), a trial of the lane's own two
  sandboxes runs. When it fails, or the lane's directory is not a clone made for a sandbox (it
  was claimed before the host opted in), no turn starts and the item goes to Needs you with
  kind `blocked`.

- `hyp push`, `hyp rebase` and `hyp lane done` run a trial of the command's sandbox before the
  command. When it fails, or the lane's directory is not a clone, the command does not run, the
  item goes to Needs you with kind `blocked`, and nothing is pushed, rebased or removed.
  `hyp lane done --force` removes the lane without running its cleanup.

A `--self` lane is the operator's session: neither it nor its commands are sandboxed.

### Resource limits

Each headless turn, and each run of `verify`, `pre_pr`, `cleanup` and a rebase's verify, is a
run of its own under `host.lane_processes` and `host.lane_memory_mb` (`docs/adapter.md`, "Lane
limits"; ADR 0042). `hyp` counts the run's processes every 100 ms: the first one, those in its
process group, and all they start. Processes and threads count alike. Memory is what is resident
or swapped, a shared page counted once.

A run that reaches the process limit, or passes the memory limit, is killed whole. Only that run:
the foreman, the other lanes and the lane's other runs go on. The reason names the key:

- a turn ends as failed: `the headless turn: it reached host.lane_processes (…) and was stopped`;
- a verify or `pre_pr` fails, with that line in place of an exit code and at the end of its
  output.

On Linux 5.14 and later a sandbox also has a kernel limit on processes, a quarter (at least 64)
above `lane_processes`, counted for that sandbox alone: past it `fork` fails, however fast the
processes start. The kernel does not hold root to it. Lane processes are also marked to be
killed first if the host runs out of memory.

The watch is weaker than a kernel limit (ADR 0042, "Limits"). There are no limits on a system
that is not Linux, or on a `--self` or `agy` session, apart from the `pre_pr` that `hyp push`
runs for it.

`hyp doctor` shows the limits in force on a host: each one, whether it is the default or set in
the host overlay, and whether the kernel holds the process limit too or only the watch does. It
notes, without failing, a memory limit that times the host's lanes is more than the host's
memory. On a system that is not Linux it says that there are no limits.

`hyp claim` writes this to `<state>/hyperion/<project>/<item>.settings.json`, outside every
worktree, and the lane's runner starts `claude --settings` with it, at every turn, so an
agent cannot take its hooks out. Each command carries `--project P --item I`. A project that
wants the same hooks without Hyperion's launcher can put the same under `hooks` in
`.claude/settings.json`, with `hyp` on the PATH and no flags (that file is in the checkout, so
it is not protected from the agent):

```json
{
  "attribution": { "commit": "", "pr": "", "sessionUrl": false },
  "hooks": {
    "PreToolUse":   [{ "matcher": "*", "hooks": [{ "type": "command", "command": "hyp hook no-wait" }] }],
    "PostToolUse":  [{ "matcher": "*", "hooks": [{ "type": "command", "command": "hyp hook heartbeat" }] }],
    "Notification": [{ "hooks": [{ "type": "command", "command": "hyp hook heartbeat" }] }],
    "Stop":         [{ "hooks": [{ "type": "command", "command": "hyp hook verify", "timeout": 3720 }] }]
  }
}
```

`attribution` turns the harness's own commit trailer, pull request text and session link off,
so the trailer the commit-msg hook adds is not doubled. The Stop hook's `timeout` is
twice `deadlines.lane_turn_minutes` in seconds plus 120: a wait for a verify slot and then
verify itself may each take up to that limit, so `hyp` ends a slow verify and records it
before the harness would kill it. A lane keeps the `timeout` written at its claim. A hook that cannot read its input, its
journal or its record never blocks the agent: it says so on standard error and exits 0. The
exception is a verify whose record is gone: that cannot pass. Claude Code stores folder trust
in `.claude.json` in its config directory, outside `--settings`; a lane's own directory has that
file, seeded by `hyp claim` to trust the lane's worktree alone, so nobody runs `claude` by hand
to accept a trust prompt and the user's own `~/.claude.json` is never written
("What a lane inherits", below).
`agy` has no headless mode, so Hyperion starts no `agy` lane
(`docs/adr/0035-remove-rex-now.md`): its column below is what the operator's own `agy` session
has, apart from anything Hyperion gives.

### What a lane inherits

A lane runs as the user who runs `hyp`, so its harness loads that user's own configuration
as well as what Hyperion gives it. `hyp doctor` lists these paths (below).

| | Claude Code | `agy` |
|---|---|---|
| **Given by Hyperion** | `--settings` from the state directory: the hooks, attribution off, the status line, and `permissions.deny` (below); a private `CLAUDE_CONFIG_DIR` and the owner's token (below) | `--settings` from the state directory: `trustedWorkspaces` for this worktree only; `--mode auto` |
| **Taken away** | The credential variables (`HYPERION_BOARD_TOKEN`, `HYPERION_APP_ID`, `HYPERION_APP_KEY`, `GH_TOKEN`, `GITHUB_TOKEN` and the enterprise ones) | The same |
| **Still inherited from the user** | Nothing from the user's Claude Code config: the lane's own directory has no `CLAUDE.md`, `settings.json`, skills, plugins or MCP servers (below). What is left is the rest of the user's account: the files, tools and network the lane's user can reach | `~/.gemini/`: `GEMINI.md`, `settings.json`, `config/` (skills, plugins, MCP); `~/.agents/skills` |
| **From the worktree** | The project's agent-context files, trusted only as the default branch holds them (`docs/adr/0017-agent-context-trust.md`) | The same |

`--settings` adds to the user's settings and never replaces them. Hyperion's deny list is
joined to the user's, and a deny wins over any allow. The lane's Claude Code settings deny:

- **Hyperion's acts:** `git push`, `gh pr create`, `gh pr merge`, `gh pr review`, `gh auth`,
  and `push`, `automerge` and `credential` under `hyp`, `gh hyperion` and `gh-hyperion`.
- **Reading credential files:** the App key, the board token and the Claude Code token, in the
  home (`~/.hyperion`, next bullet) or the old `~/.config/hyperion/`; `~/.config/gh/`, `~/.claude/.credentials.json`, `~/.git-credentials` and
  `~/.ssh/`, and the `.credentials.json` in the lane's own config directory (named per lane).
- **Reading and editing Hyperion's own files** (ADR 0037): the old config and state
  directories, and everything in the home but `lanes/`. A lane whose config directory is under
  the old state directory is not denied that one.

These rules catch mistakes, not attacks. A Bash rule matches the start of a command, so
`sh -c`, an alias or a binary called by its full path gets past it. A Read rule does not stop
`cat` in Bash. What holds is that the lane's environment has no credential, and Hyperion, not
the lane, pushes. The App key and board token files are still readable by the lane's user.
`agy` has no deny settings Hyperion relies on, no documented config-dir variable, and
`--settings` only adds keys, so an `agy` lane inherits the user's `~/.gemini/` and cannot be
isolated. That is a known limit, and `hyp doctor` prints an `info` line saying so whenever
`agy` is in `harness.order`.

**A Claude Code lane's private config directory** (`docs/adr/0021-lane-private-claude-config.md`).
`hyp claim` creates `~/.hyperion/lanes/<project>/<item>.claude/` (in `HYPERION_HOME` when set;
`<state>/<project>/` while there is no home; mode 0700), writes
`.claude.json` in it, and starts the lane with `CLAUDE_CONFIG_DIR` set to it, so the lane loads
none of the user's `CLAUDE.md`, `settings.json` (hooks, allow rules), skills, plugins or MCP
servers. `.claude.json` is the only file Hyperion writes there: onboarding marked complete
(`hasCompletedOnboarding`), and for the lane's worktree alone, with symlinks resolved,
`hasTrustDialogAccepted` and `hasCompletedProjectOnboarding`. Claude Code's own session
transcript and caches go there too, so a wake that resumes the session finds them. A relaunch
reuses the directory. `hyp lane done`, `hyp lane sweep` and the undo of a failed claim remove it.
Hyperion's `--settings` file is unchanged. Claude Code does not document the keys in
`.claude.json`; a test checks them against the installed `claude`, and a release that renames
one stops the lane at a prompt, which the foreman sees as it sees any stall.

The lane signs in with a token, not with the user's login. The owner runs `claude setup-token`
and saves what it prints to `claude-oauth-token` in `~/.hyperion`
(beside `board-token`), mode 0600, owned by the user running `hyp`, with nobody else able to
read it. The token goes into the lane's environment as `CLAUDE_CODE_OAUTH_TOKEN` at launch and
nowhere else: the lane record, the settings file, `.claude.json`, the journal, the brief and
every error message hold none. The lane's runner reads the file itself at each turn;
`hyp claim` and `hyp lane record` print no token. The user's own `.credentials.json` is never read, linked or copied,
because Claude Code rotates a refresh token on renewal and two sessions holding one would sign
each other out. A lane can read the token from its environment: revoke it with
`claude setup-token` again. The lane still holds no GitHub credential.

A claim of a Claude Code lane refuses when `claude-oauth-token` is absent, empty, readable by
anyone but its owner, or owned by someone else. It refuses before it makes a worktree, names
the file and says to run `claude setup-token`, and leaves the item Ready. It never falls back to
the user's login or config directory. A lane that falls to `agy` does not need the token, and a
`--self` lane is the operator's own session, with their own config and login, untouched.
`hyp doctor` checks the same file (present, mode, owner, not empty) when `claude` is in
`harness.order`, and never prints it or runs `claude`; its list of outside context shows the
lane's private directory for Claude Code and says it holds nothing from the user.

## Setting up a harness

`hyp harness setup <name>` makes the skills of a Hyperion checkout usable in every project on the
machine, for the user's own sessions. It is not needed for a lane the foreman starts, and it does
not reach a Claude Code lane, whose config directory is its own.

| Harness | Skills | Hooks | Agent definitions |
|---|---|---|---|
| `claude` | a link per skill in `~/.agents/skills`, and one in `~/.claude/skills` (`CLAUDE_CONFIG_DIR`) pointing at it | the plugin's, installed from inside Claude Code; the command says how | none |
| `codex` | the links in `~/.agents/skills`, which it reads | none | none |
| `agy` | the same links, and an entry for that folder in `~/.gemini/config/skills.json` | none | none |
| `opencode` | the links in `~/.agents/skills`, which it reads | none | none |

`AGENT_SKILLS_HOME` moves the shared folder. Each driver declares its row
(`internal/driver/setup.go`). The links point into the checkout named by `--from`, else the one
`hyp` runs from, else the one the working directory is in, so a pull updates every harness.

`--dry-run` lists the changes and makes none. A file or link in the way that the setup did not
make refuses the whole run before anything changes. `--remove` takes out the links that point
where the setup points them, and the list entry that holds the folder's path and nothing else.
The shared links stay while another harness has its own links or entry pointing at them. Codex
and OpenCode leave no such trace, so removing the last other harness takes their skills too.

`scripts/install-skills.sh` runs it for `claude`, `codex` and `agy` from its own checkout;
`--uninstall` removes them.

## Finishing a lane

`hyp lane done [--force] <item>` runs `commands.cleanup` in the lane's worktree (with
`HYPERION_PROJECT`, `HYPERION_ITEM`, `HYPERION_BRANCH` and `HYPERION_WORKTREE` set), removes
the worktree (a sandboxed lane's clone only after its branch is fetched, "A sandboxed lane's
directory" above), deletes the local branch when the lane's pull request merged at its tip or the
branch has no commits beyond the base, appends a `close` line to the journal (recording
`harness`, `model`, `model_class`, `ci_attempts`, `wakes` and `turns`, plus usage and cost when
snapshots are present), removes the
lane's record and settings from the state directory, and clears the item's Lane, which frees
the slot. Only then does it delete the item's claim lock, `refs/hyperion/claims/<item>`: a
lock already gone is not an error, and a failed delete is a warning and a `lock_release_failed`
journal line, never a failed close. Run `lane done` again to retry it: the lane is free by then,
and that run does only the delete (`lock_released`). `--force` also deletes a stale lock on an
item that holds no lane, which is how `hyp brief --me` tells you to clear one. A failing
cleanup, or a worktree with uncommitted work, stops it with nothing removed; `--force` goes
past both. Any other local branch is kept and the output says why:
`lane done` never force-deletes a branch and never touches a remote branch. It can be
run again, and skips what is done. A lane this host has no record of claiming is refused
without `--force`, which only frees the slot. It does not move the item on the board: by hand,
after a merge, run `hyp board move <item> done` as well (the foreman's close step does both).

`hyp lane record <item>` prints a claimed lane's record from the state directory, as JSON. A
Claude Code lane's record holds no token.

## Headless lanes

A lane's runner is `hyp lane headless -C <root> <item>`: one turn, which ends when `claude`
does. A wake, a resume or an escalation runs the next turn with
`hyp lane start --reopen --prompt`. The turn is

```
claude -p --output-format stream-json --verbose --include-partial-messages --include-hook-events
  --permission-mode acceptEdits --settings <item>.settings.json --model <model>
  --session-id|--resume <session> [--effort <level>] -- <prompt>
```

**With no terminal (`hyp lane start`).** A lane needs no terminal and no multiplexer:

```sh
hyp lane start [claim flags] [<item>]                       # claim, then start the runner
hyp lane start --reopen [--prompt text] [--fresh] <item>    # the next turn of a claimed lane
```

The first form takes the flags `hyp claim` takes. It refuses before the claim when the lane it
would make is not headless (the harness is not Claude Code, or `--self`). The runner starts in a session of its own, so it goes on when the command or its
terminal ends. Its environment is the launch's: the variables claim names are removed, and it
reads the token file itself, so the token is in no argument. Its output is appended to `<item>.runner.log`, with the token replaced by `<redacted>`. The command
prints `item`, `ref`, `branch`, `worktree`, `lane`, `harness`, the runner's `pid` and `log`
once the turn has begun. If the start fails after the claim, the lane stays claimed and the
message gives the reopen command.

`--reopen` refuses an operator-run lane and a lane left from a pane, and refuses while the lane's turn lock is held.
`--fresh` gives the lane a new session first, as `hyp lane fresh-session` does.

`hyp status`, `hyp next` and `hyp tick` take a lane as running while its turn lock
(`<item>.turn` in the state directory) is held and as not running otherwise, whatever a
heartbeat or a screen says. While the turn runs
the foreman does nothing to the lane (a merged or closed pull request and the board still
count). Once it has ended, the next tick acts, with no wait for a heartbeat to age; only a turn
that was asked for and has not begun is given three minutes to take the lock.

`hyp lane stop` ends the runner, `claude` and what they started, and holds the turn lock until
the slot is free. The lock file names the runner and `claude` by process id and start time: an
id whose start time differs is another process's by now and is never signalled. If the turn
cannot be ended, nothing on the board or in the journal changes. `hyp lane done` does not stop
a running turn.

A runner that is killed outright (`SIGKILL`) frees the lock and can leave its `claude`
running, and a `claude` that has exited can leave what it started. So each turn has a random
mark: the runner writes it to the lock file before `claude` starts and puts it in `claude`'s
environment as `HYPERION_TURN`, which everything `claude` starts inherits. A turn's processes
are the recorded `claude`, every process with the mark, and all below either. They are ended
when the turn ends, by `hyp lane stop`, and before a new turn starts, which journals
`leftover_ended` (`pid`, the first of them, and `pids`). Each is signalled by its own id, so no
other process is, also when an id is used again. A process meant to outlive its turn (a build
daemon, a dev server) is ended too. If one cannot be ended, no turn starts: a `failure` entry
says why, and the lock file goes on holding the mark.

Linux shows an empty environment for a moment after a process starts, or refuses the read. A
process of this user that reads so is read again, for at most 100 ms, one wait for all of them,
before it is taken to have no mark.

What this cannot find:

- A process that dropped `HYPERION_TURN` from its environment (`env -i`) and whose parent is
  gone.
- A process whose environment the runner may not read: another user's, or one that has made
  itself unreadable (`ssh-agent` does).
- On macOS, the mark is read through `ps -E`, and the system hides the environment of some
  programs, those it ships among them (`/bin/sh`). Such a process is found only while the
  recorded `claude` or a marked parent still runs. This has not been tried on macOS.

- **The stream** goes to `<state>/<project>/<item>.stream.jsonl` (mode 0600), one JSON object
  per line as `claude` printed it, each turn appended after the last. The runner begins each
  turn with a marker line of its own:
  `{"type":"hyperion","subtype":"turn","session_id":...,"wake":...,"resume":...}`. The token is replaced by `<redacted>` in any line that holds it whole.
  It is for viewers: nothing judges a lane from it. It stays after `hyp lane done`, as the
  journal does, but without its `stream_event` lines (partial messages): once the journal is
  closed, `lane done` rewrites it through a temporary file and a rename, every other line byte
  for byte. A failure, or a turn still running, leaves the file and is a warning. The runner's output has the model's text, each tool call and a line every 10 seconds.
- **Watching.** `hyp lane tail <item> [--follow]` prints the stream in plain text, and `hyp ui`
  shows it for the selected item on Enter as a conversation (docs/ui-design.md): the text,
  reading and searching folded to counts, a line per command or edit, and a line when a turn
  ends. For a lane with no stream both show the journal events and heartbeat instead.
- **Sessions.** A failure wake runs its turn in a new session (`--session-id`,
  ADR 0028): the prompt names the brief and carries the failure note. A turn cut off, by a usage
  limit once it resets or by a runner that died, is resumed (`--resume`). The limit is found in
  the turn's stream or the harness's own message.
- **Turns** are journaled as `headless_turn` (`session`, `resume`, `wake`). `wake` is the
  wake's kind (`ci_failed`, `review_changes`, ...), `claim`, `escalate`, `usage_limit`, or
  `reopen` when the journal has nothing newer than the last turn. The stream marker holds the
  same.
- **Quota.** A `rate_limit_event`'s `unifiedWindows` gives the account's `five_hour` and
  `seven_day` utilization and reset times. The runner writes them to the snapshot of the pool a
  limit would park on, with source `claude-stream`, so the pool is read while no interactive
  session is open. A turn writes its first reading and then only a changed one. A reading
  older than the one kept is dropped, whichever source either came from (a count estimate
  still gives way to any reading). An event without `unifiedWindows`, or with a missing or
  out-of-range value in either window, writes nothing. A turn whose values do not change for
  longer than the pool's `max_age` leaves the pool stale until the next change or turn.
- **Allow rules.** No one can approve a prompt under `-p`, so a command with no rule is
  refused. Each turn writes `permissions.allow` into the lane's settings: `git add`, `commit`,
  `rm`, `mv` and `rebase`, `hyp lane report`, and the adapter's `commands.verify` and
  `commands.pre_pr` (as a whole and part by part; a part of more than one word also with more
  arguments), and each `commands.lane_allow` entry, as written and with more arguments. Edits
  in the worktree need no rule (`acceptEdits`). Every deny rule stays and wins. A command a
  lane needs beyond these goes in `lane_allow`.
- **Cost** is journaled as `headless_usage` (`session`, `input`, `cache_write`, `cache_read`,
  `output`, `cost_usd`, and the totals they were taken from, `session_total` and
  `session_cost_usd`). The result line's `modelUsage` and `total_cost_usd` are the session's
  running totals, subagents included, so a turn's spend is those less the session's previous
  turn's. This needs Claude Code 2.1.277 or later, which carries the totals over `--resume`. A
  total that went down counts as started over. A turn that prints no result (killed) journals
  nothing, and the lane's cost says how many turns that was. `cost_usd` is the CLI's estimate
  at list price, not a bill.
- **Lane cost** is the sum of its turns. `hyp lane done` prints it and journals it in the
  `close` entry's `cost` (`source = "turns"`, `turns`). A lane with no turns' cost (an operator-run one) has
  `source = "estimate"`: the drop in the pool's quota over the lane, your own sessions
  included. Quota pacing predicts from that estimate for both, since tokens do not convert to
  a share of a subscription's window.
- **Refusals** are journaled as `permission_denied` (`tool`, `command`, `message`), at most 10
  a turn.
- **Login.** The runner reads the token file itself and gives it, with the lane's private
  `CLAUDE_CONFIG_DIR`, to `claude` alone: the launch `hyp claim` prints holds no token. With
  no usable token or no private directory nothing is started.
- **The end of a turn** is judged from the journal (`verify_passed`, or the Stop hook's
  `failure`), never from the stream's `result` event, which says `success` for a failed lane.
  A turn that ends with neither (no login, a crash, the time limit) is journaled as a
  `failure` that says why; the foreman finds no turn running and wakes the lane within the
  choke budget.
- **The time limit** is `deadlines.lane_turn_minutes`, for the whole turn, verify and any wait
  for a verify slot included.
  Past it `claude` is killed with every process it started. Telling the runner to stop does the
  same, and journals no failure.
