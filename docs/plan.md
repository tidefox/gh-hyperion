# Hyperion plan

The design and the build order. Each part below says what is built; the contracts the code keeps
are in the other files of `docs/`.

## What it is

A harness enhancement, not a new agent. A project already has an agent (Claude Code, and
others), its own build and test commands, its own CI and its own review rules. Hyperion
adds what a single agent session lacks:

- a **board** of work, captured and ordered;
- **lanes**: one agent session per item, each in its own git worktree;
- a **foreman** that waits on CI and wakes lanes, so no agent ever waits;
- **gates**: the human decides only where the project says so;
- a **journal** of attempts, so a retry starts informed.

Hyperion never knows how a project builds or what "safe" means there. It reads one adapter
file in the project and calls the project's own commands.

## Shape

| Choice | Pick | Why |
|---|---|---|
| Process model | Stateless CLI + one foreman loop (`hyp foreman run`, ADR 0034) | No daemon that holds state; anything can crash and restart, and the foreman rebuilds its view from GitHub |
| State | GitHub (board, issues, PRs) and git, plus a local journal | Humans and every harness can read it; nothing hidden |
| Coordinator | None. Deterministic code | An LLM coordinator spends budget on bookkeeping that code does for free |
| LLM role | Planner only: proposes in checked JSON | It can't act, so it can't advance a gate |
| UI | Board (web, mobile), `hyp status`, and a minimal terminal UI (`hyp ui`) | The TUI keeps no state, reads only the state directory and the foreman's snapshot, and acts only through `hyp` commands (ADR 0027); its design is `docs/ui-design.md` (ADR 0031) |
| Language | Go | One static binary |

Other shapes considered: event-driven in CI (agent runs in Actions; good later for small items),
session managers (tmux + worktrees; attended only), local daemon with its own database (more to
run, state hidden from GitHub).

## The adapter: `.hyperion.toml` in the project

The only Hyperion file a project holds. Example for a made-up project:

```toml
[project]
name      = "acme-widgets"               # optional; default: the directory's name
board     = "owner/3"                    # GitHub Project (user or org) number
base      = "origin/main"
worktree  = "../acme-widgets-{slug}"     # created with: git worktree add -b {type}/{slug} <path> <base>
max_lanes = 2

[commands]                               # the project's own entry points; Hyperion only calls them
verify  = "make verify"
pre_pr  = "make pre-pr"
deliver = "/deliver"                     # a harness command or a shell command
cleanup = "make clean-worktrees"

[gates]
human = ["needs:human", "risk:high"]     # labels the foreman never advances by itself

[harness]
order = ["claude"]                       # first available wins; adapters below

[deadlines]
ci_minutes      = 45
ci_start_minutes = 10
lane_turn_minutes = 30

[attribution]                            # on by default; see "Attribution" below
enabled        = true
trailer        = "Assisted-by"           # value "<harness>:<model>", one line per tool
bots           = ["acme-bot@users.noreply.github.com"]   # authors whose commits need it
human_coauthor = "Dana <dana@example.com>"                # the supervising human
```

The schema lives in `schema/adapter.json` and the contract, key by key, in `docs/adapter.md`;
the CLI validates the file on every run (`hyp adapter check`). A test keeps the schema, the
Go types and the examples in step.

## The board

- A GitHub Project. Status: Inbox, Ready, In progress, In review, **Needs you**, Done. Fields:
  Priority, Size, Lane.
- **The backlog is draft items.** A draft becomes a real issue only when a lane claims it, so the
  Issues tab shows only work in flight, and `Closes #n` still works.
- The tracker is a Go interface (`internal/board`); GitHub Projects (v2, over GraphQL) is the
  first implementation, for a user's or an organization's project (`project.board = "owner/N"`).
  The project's Status field must offer all six statuses; `hyp board` fails, naming the missing
  ones, if it does not. `hyp board setup` fixes a new project (docs/adapter.md, "Setting a board
  up").
- `hyp board list [--status s]`, `add --title t [--body-file f]` (a draft, in Inbox),
  `move <item> <status>` and `convert <item> --repo owner/name` (draft to issue, at claim). Each
  takes `--json`; the plain output is one tab-separated line per item, for scripts. An item is
  named by its id, or an issue by `owner/name#12`.
- **Shaping.** `edit`, `split`, `block`, `unblock` and `apply <changes.json>` change items from a
  conversation. The agent proposes a change set in a schema the code checks
  (`schema/board-changes.json`); `hyp` shows the diff and writes only with the operator's yes. It
  refuses a cycle of blocks, a blocker that is Done, a promotion the operator did not say or a
  human-gated item can take, and flags a title like an open item's (docs/adapter.md, "Shaping the
  board"). The skill `/hyp-plan` runs the conversation.
- An App cannot reach a Project owned by a personal account: the board is read and written
  with a user's token, `HYPERION_BOARD_TOKEN` or else `gh auth token`, held by Hyperion and
  never by a lane (`docs/adr/0004-board-credential.md`).
- The Lane field holds the slot a running lane occupies, `1` to `max_lanes`: set at claim,
  cleared at `lane done`. It is how every host and the human see which lanes run. An item's
  body may carry a fenced `hyperion` block (predicted paths, type, labels, a done-when check);
  `docs/adapter.md` defines it.

## The front door: one conversation, then the factory

Status: accepted. The operator talks to one session, not to every lane. `/hyp-goal` is that
session, in any harness that has a shell and the skill:

1. **Intake.** The operator states a goal. The session questions it until the goal has an
   outcome, a scope and the checks that would prove it done, then writes a short spec.
2. **Slice.** It proposes a change set (`schema/board-changes.json`): thin vertical slices,
   each one lane's work, ordered with `block`, each with the Ready contract below. A slice
   that changes architecture says so.
3. **One yes.** `hyp board apply` shows the diff; the operator's yes writes it and promotes the
   batch. It is still the operator's promotion, said once for the batch.
4. **Leave.** The session ends. The foreman runs the slices in code and spends no tokens
   while it waits; `/hyp-brief` reports when the operator looks again.

The front door is not a coordinator: it proposes and the operator decides, as with the
planner (`docs/adr/0007-planner-proposes-code-applies.md`). It runs on the strongest model
because it is short and rare; lanes run on cheaper ones from a fresh context.

### The Ready contract

An item enters Ready only with, in its `hyperion` block: acceptance criteria, predicted
paths, a done-when check the lane can run, a Size and a class (`routine` or
`architecture`, "Autonomy" below). `hyp board apply` refuses to promote an item without them
and `hyp claim` refuses to claim one. A lane that runs without the operator starts from a
contract, not a guess.

### Operator intercepts

Status: accepted (`docs/adr/0024-operator-intercepts.md`). The front door is for goals; the
intercepts are for a lane already running. Six acts, all the operator's, none adding a board
status, each a `hyp` command with one meaning:

- `hyp lane say <item> "<msg>"` puts a note in the lane's next brief. Waking an idle lane once to
  read it is not built.
- `hyp lane hold <item>` and `hyp lane release <item>` stop and restart the foreman's acts on one
  lane; the session is left alone.
- `hyp lane stop <item> [--to Ready|Inbox]` stops the lane's turn and frees the slot, keeping the
  branch and worktree.
- `hyp lane override <item> --reason <text>` lifts a Needs you from the same failure twice or from
  the lane's own report, and nothing else: never the owner's approval, a human gate, CI or the
  verdict at the head.
- `hyp foreman halt` holds every lane and every claim at once; `hyp foreman resume` clears it.

Each writes a journal entry. A lane's own way to hand itself back is `hyp lane report`.

The conversation that offers these is a lab feature: `[lab] conversation` in the adapter, default
off. With it off, `/hyp` only routes a request to the existing skill or command that fits; with it
on, it also offers the six acts. The commands work either way. Mention mode is a later step.

## Workflow of one item

```
Inbox (draft) --shape--> Ready --claim--> Lane --commit--> push, PR --> CI wait --green--> Gate --> Merged
                planner          draft->issue  session      foreman            human     cleanup,
                proposes,        worktree,     ends its     polls checks       label?    journal close,
                code checks      brief file    turn                            review    next item
                                     |              |
                                     |              +--red--> wake lane (at most 2) --> Needs you
                                     +--choked / permission prompt / unclear --------> Needs you
```

1. **Capture:** a human or an agent adds a draft, or the front door adds a sliced batch.
2. **Shape:** the planner proposes size, predicted paths, a done-when check, dependencies and
   conflicts. Code validates the result, then the item moves to Ready. `hyp plan` does it
   (`docs/adr/0007-planner-proposes-code-applies.md`, `docs/adapter.md`, "Planning").
3. **Claim (code):** a free lane, no predicted-path overlap with a running lane, not human-gated
   unless attended. Draft → issue, worktree, `.hyperion/brief.md` (git-ignored). `hyp claim`
   does it, in the order `docs/adapter.md` ("Claiming a lane") gives, with every refusal
   before the first change on GitHub. A lane is running while its Lane field is set
   (`docs/adr/0005-lane-state.md`).
4. **Lane:** a detached process runs the harness headless on the brief. The project's own rules
   apply. The session commits and **ends its turn**; it holds no GitHub credential. (With
   `hyp claim --self` the operator's own session works the lane instead, and the foreman
   leaves it alone; `docs/adapter.md`, "Operator-run lanes".)
5. **Push (code):** Hyperion mints an App token for this one repository, pushes the lane's
   own branch and opens or updates its pull request (`docs/adr/0003-agent-credentials.md`).
6. **Watch (foreman):** one `hyp watch` pass per tick, to a terminal state or the deadline,
   measured from the push of the head commit. Red: wake the lane with the failure. Green: the
   gate. Hyperion, not the lane, pushes when a turn ends with unpushed commits.
7. **Gate:** a green item that is not human-gated moves to In review with one line on its
   issue; a human-gated item goes to Needs you. No version of the foreman merges: the human
   merges, and the foreman then closes the lane (`docs/adr/0006-foreman-decides-in-code.md`).
8. **Close:** remove the worktree, close the journal, free the lane, claim the next item. `hyp lane done` does the first three.

## The LLM as planner

| Job | Owner |
|---|---|
| Lane free? Claim, worktree, launch | Code |
| Human gates | Code; never advanced by any model |
| Arrange the Ready queue | LLM proposes (`claude -p --json-schema`), code checks: rejects unknown items or anything that skips a gate |
| Conflict prevention | Code: never run two lanes whose predicted paths overlap |
| Conflict detection | Code: `git merge-tree --write-tree` of each open lane against the base after every merge |
| Conflict resolution | The lane's own session (it has the context); two failures → Needs you |
| Item too big or unclear | LLM proposes a split or a question; never splits by itself. `hyp board split` and `apply` make the split once the operator says yes |
| Board changes from a conversation | LLM proposes a change set; code checks it, shows the diff and applies it on the operator's yes (`hyp board apply`) |

One planner call per queue change, not per tick: `hyp plan` caches the answer to a queue by a hash
of it. Planner down, over budget, too slow or rejected by the validator: fall back to board order
(priority, then age) for Ready, shape nothing, and journal why. A human-gated item is never moved out of Inbox by
a plan, and a proposal has no field that could change a label or a status. The Ready order is
written as the board's order, and `hyp claim` follows it after Priority.

## Agents never wait

Failures this prevents: an agent that chokes silently; one that loops on a watch command that
never exits 0; one that waits on CI that went red or never started; one that sets a timer and
never comes back.

1. **Waiting is the foreman's job.** A lane ends at "pushed". A PreToolUse hook in the lane
   blocks in-session waiting (sleep loops, CI watch commands, scheduling tools) with: "end your
   turn; the foreman will wake you". The foreman wakes the lane in a fresh session
   after a failure, and resumes its session when a turn was cut off (ADR 0028).
2. **Every foreman wait is bounded and terminal-complete.** Every terminal check state ends the
   wait (success, failure, cancelled, timed_out, action_required, startup_failure, stale,
   skipped). A required check still queued after `ci_start_minutes` counts as "CI didn't
   start". At a deadline the item fails with a reason; it never keeps waiting.
3. **Choke detection from outside.** A lane is working while its turn holds the lane's turn
   lock, and the runner ends a turn that runs past `deadlines.lane_turn_minutes`. Lane hooks
   (PostToolUse, Stop) write a heartbeat file: Stop = turn ended, read PR state. A turn that dies
   with no Stop counts as choked and is woken within the budget. A tool call that no one can
   approve is refused, not prompted.
4. **Retries are budgeted.** At most 2 automatic wakes per failure kind per item, then Needs
   you. Each timeout, kill and retry is one line on the item's issue (v1 posts a line for the move to
   Needs you and for In review; wakes are in the journal only).

The foreman learns state from hooks, GitHub and the turn lock, never from the agent's own claim.

## Pacing on a subscription

Status: accepted (`docs/adr/0026-pacing-modes.md`, which supersedes
`docs/adr/0013-subscription-pacing.md`). Hyperion runs on the operator's
subscriptions, not on a metered account, and not as a lights-out factory: lanes run while the
operator's host is up, in their working hours, and the operator checks in as they would on
any work. A subscription has fixed quotas that reset and that the operator's own sessions
share, so the foreman paces against them.

- **Pools are the host's, not a project's.** Each subscription is a pool, named in host config
  (`~/.hyperion/`), shared by every project on the host. A project's adapter
  may at most ask for a share. The usage ledger lives in the state directory, beside the
  journals.
- **Each pool has a mode** (ADR 0026): `gradual` (allowed burn = (target - used) / time left,
  recomputed at each claim, so a quiet day leaves room and a heavy one makes the next wait),
  `race` (all slots until a target share of the period is used, then wait for the reset) or
  `off` (no claims). A working-hours schedule applies to every mode, a timed override (at most
  24 hours) changes a pool's mode for a night, and `shadow` decides and journals without
  refusing, to tune a setting before it bites.
- **The short window keeps a reserve.** Within the provider's rolling window, `hyp claim`
  leaves a reserve for the operator's own sessions. Every number is a host setting; none is
  written into code.
- **A claim must fit.** `hyp claim` estimates the item's cost from the journal (usage per lane,
  by Size and class) and refuses when it does not fit the day's allowance or the window
  minus the reserve. The refusal is a reason in the brief, like a path overlap.
- **A limit is a state, not a failure.** When the foreman sees a harness's usage-limit message,
  it parks the lane (`parked`, with the reset time), spends no wake and pings no one, and
  resumes the session after the reset.
- **Read the quota where the harness reports it; estimate only what it does not.** A harness
  that reports its quota (a status line, a usage command) gives the account's own reading,
  which counts the operator's sessions too; it is the source, normalized into one harness-free
  reading. The journal's estimates (cost per lane, by Size and class) predict what a claim will
  spend, and stand in for a pool with no reading. A reading that is missing or stale refuses
  the claim; it never counts as plenty.
- **Fewer tokens per merged change:** small slices, a brief ordered from stable to volatile so
  a prompt cache hits, scripts before any model review, two wakes at most, one planner call per
  queue change, and nothing that waits spends tokens.

## Verification before CI

Status: partly built (`docs/adr/0023-prove-a-lane-by-tier.md`; checked against the code on
2026-12-26).

**Built:**

- **Verify.** The lane's Stop hook runs the adapter's `verify` command, read from the project's
  main checkout and not the lane's worktree. A turn that fails it is sent back once; the second
  failure ends the turn as failed, with the output in the journal, and the foreman acts on it.
- **A verdict at the head.** Each run is journaled with the head SHA as `pass`, `fail` or
  `blocked`; a commit with no run, or a run over a dirty tree, reads as `not_verified`. `hyp
  push` of a lane goes on only on `pass`. A passing `commands.pre_pr` also writes a `pass`, so
  a lane with no Stop hook can push.
- **The tier M reviewer**, the second opinion that is left: before a tier M head is pushed, a
  fresh reviewer with no tools and no GitHub credential reads the item, the diff and the
  verdict. Blocking findings wake the lane, up to a cap. It is off unless `review.reviewer`
  names one, and only a Claude reviewer exists. Operator-run lanes are not reviewed.
- **Small changes.** The planner's prompt asks for a split above about 400 changed lines
  (applying a split is not built, phase 5).

**Not built:** a reviewer from another vendor, and the tier counting `CODEOWNERS` before the
first push: until then the reviewer step reads only class and Size.

**Dropped by ADR 0023:** the done-when check and `hygiene` as stages Hyperion runs (`done_when`
is prose: the tier M reviewer judges it, and on other tiers the owner does), the test that
fails at the base for a bug fix, and from ADR 0010 the `[second_opinion]` table, the pinned
harness with no fallback and the pull-request line naming the reviewer.

## Autonomy: proof for routine work, people for architecture

Status: accepted (`docs/adr/0014-proof-and-architecture-gates.md`, narrowed by
`docs/adr/0023-prove-a-lane-by-tier.md`), partly built (checked against the code on
2026-12-26). The operator is asked where the project's direction is decided, not at every step.

**Built:**

- **Two classes.** An item's block says `routine` or `architecture`, and the Ready contract
  requires one. `/hyp-goal` marks a slice `architecture`; the planner's proposal has no class
  field. A model may raise a class, never lower it: the skill says so and `hyp board apply`
  writes only on the operator's yes, but no code refuses a lower class.
- **The tier follows.** Code derives S, M or L from class, Size and `CODEOWNERS`;
  `architecture` is tier L, which no model reviews.
- **Proof.** The verify verdict at the head is in the journal ("Verification before CI"), and
  the agent's own account is no verdict. The pull request gets one line: tier, verdict at the
  SHA, paths in scope or the files outside them, and, in the App's comment, CI at the SHA.
- **Routine work goes ahead:** claim, lane, push, CI, In review. The operator reviews and
  merges. A project may opt into auto-merge (`docs/adr/0008-auto-merge.md`) under its own
  branch rules.

**Not built** (decided, and still to build):

- Code marking an item `architecture` from predicted paths the adapter names (ADRs, schemas,
  the adapter contract, dependency manifests, package boundaries); the adapter has no key for
  them.
- The spec gate before Ready: the agent writes the design or a proposed ADR, and the operator
  settles it with the agent before any code.
- The human gate on a tier L lane, which also sends the item to Needs you.
- The stop on a stray diff: a lane whose diff touches an architecture path it did not predict
  goes to Needs you. `hyp push` only lists the files outside the predicted paths.

**Dropped by ADR 0023:** the done-when check and `hygiene` as stages of proof, the
fail-at-base test for a bug fix, the rule that a routine item with full proof needs no
question, and the proof as fixed lines in the pull-request body (now the one line).

## Attribution

Every commit an agent writes says which tools helped, in one trailer per tool, the form the
Linux kernel's guidance for AI coding assistants uses:

```
Assisted-by: claude-code:claude-opus-5-5
Co-authored-by: Dana <dana@example.com>
```

The author is the bot (the GitHub App, ADR 0003); the supervising human is `Co-authored-by`, and
the only co-author: an AI tool is named in `Assisted-by`, never as a co-author (ADR 0009). An agent never
writes `Signed-off-by`: a sign-off certifies origin, and only a human can give it.

Hyperion supplies the mechanism; the project supplies the policy and the enforcement.

1. **Stamp:** each lane's worktree gets a `commit-msg` hook that appends the trailer from the
   lane's harness and model (`HYPERION_HARNESS`, `HYPERION_MODEL`, set at launch) and the
   `human_coauthor` line. The harness's own attribution is turned off at launch where the
   harness allows it, so the trailer is not doubled. In this repository `scripts/commit-msg` does
   the same for a session outside a lane.
2. **Policy:** the adapter's `[attribution]` table turns it off or changes the trailer.
3. **Catch early:** `hyp attribution check <base> <head>` from the project's pre-push hook.
4. **Enforce:** the same command as a required check in the project's CI, over every commit
   of the pull request: a bot-authored commit needs a well-formed trailer, and no bot-authored
   commit and no bot identity carries a sign-off. This repository runs it on itself.

A rule an agent only promised to follow is not enforced; the check is. See
`docs/adr/0001-ai-attribution.md`.

## Pings

GitHub only, at first: the App requests reviews, assigns or @-mentions the human, and
GitHub Mobile delivers the push. Pings carry a bare pointer (an item link), never detail.
Approvals stay in GitHub. Known gap: no "repeat until acknowledged" and no dead-man ping when
the host sleeps; a push-service sink (ntfy, Pushover, webhook) can be added behind the `notify`
interface later.

## Memory

| Kind | Home |
|---|---|
| Project knowledge: rules, decisions, lessons | The project repo, reviewed by PR |
| Work state: queue, owner, blocked, handoffs | GitHub: board fields, issue and PR bodies |
| Lane journal: attempts, wakes, timeouts, session ids | `~/.hyperion/state/<project>/<item>.jsonl` |

The journal is `internal/journal`: one JSON object per line, `{"time": <UTC, RFC 3339>, "kind":
<lowercase word>, "fields": {...}}`, in `~/.hyperion/state/<project>/<item>.jsonl` (or the old
XDG state directory, ADR 0037; `<project>` is the adapter's `project.name`). It is only appended to. A
damaged line makes a read fail, naming the line; an append refuses a file cut mid-entry, so
a crash can't be papered over. Claims write `claim`, `claim_aborted` and `close`; the Stop hook
writes `verify_failed`, `verify_passed` and `failure`; the foreman writes `wake`, `needs_you`,
`review_requested`, `ci_seen` and its `failure` entries, and `hyp push` writes `push`,
`push_failed` and `pre_pr_failed`, and `hyp rebase` writes `rebase` and `rebase_failed`; `hyp plan` writes `plan`, `plan_fallback` (in the project's `planner.jsonl`) and `shaped`
and `plan_held` on the item. The names are a vocabulary the brief and the hooks read, kept in
`internal/lanerec`. A lane's last sign of life is a separate file beside the journal,
`<item>.heartbeat`, only ever the latest.

The brief (`hyp brief` writes it again) is plain markdown built from the issue, the journal and
the last failure, so any harness or human resumes from the same text. `/hyp-retro` proposes a
problem seen twice as an Inbox draft; what is learned lands in the project by PR, never in
hidden memory.

## Harnesses

Status: partly built (checked against the code on 2026-12-26). Each harness is a driver behind
one interface (`docs/adr/0025-harness-drivers.md`).

Contract of a lane Hyperion starts: launch with a brief and a session id, hooks for heartbeat
and wait-blocking, resume by id, and a headless mode (`docs/adr/0035-remove-rex-now.md`). The
planner also needs headless JSON.

| Harness | Built | Not built |
|---|---|---|
| Claude Code | Lanes (`--settings` for the lane's hooks, `--session-id`/`--resume`), the planner (`-p --json-schema`), the reviewer | |
| Antigravity CLI (`agy`) | Named in `harness.order`; an operator-run lane (`hyp claim --self`), pool readings, skills (`hyp harness setup`) | A lane Hyperion starts (it has no headless mode here, so `hyp claim` refuses), hooks, the planner, the reviewer |
| Codex CLI, OpenCode | A driver and skills (`hyp harness setup`) | Lanes (`harness.order` does not take them), the planner, the reviewer |

Use each model vendor's own harness where one exists.

**Harnesses by role** (phase 12) is partly built. The aim is that the front door, lanes, the
reviewer and the planner each get a harness, a model and a pacing pool, so the scarcest model
goes to the short, rare work (the front door, review) and lanes spread across subscriptions.

- Lanes: **built**, the harness is the first installed one in `harness.order` and the model
  comes from a pin or, by class, from `[models]`. **Not built:** spreading them across
  subscriptions.
- Reviewer: **built**, `review.reviewer` turns it on and names its model; code picks the vendor
  and pool. ADR 0023 dropped ADR 0010's pinned harness.
- Planner: **not built** as a role. It runs on Claude Code, with a model from `--model` or
  `HYPERION_PLANNER_MODEL` and no pool.
- Front door: **not built** as a role. It runs in whatever session the operator opens. Its
  skills are in the open `SKILL.md` form, so it can run wherever there is a shell.

## Processes, not terminals

Status: accepted (`docs/adr/0034-foreman-and-lanes-without-rex.md`), and built. The foreman is
`hyp foreman run` and a lane is a detached process, so Hyperion needs no multiplexer
(`docs/adr/0035-remove-rex-now.md`). On each tick the loop plans each lane, as `hyp tick` does,
and carries out the plan's ops; the decisions are Go. A lane's turn is `hyp lane headless`,
which runs the harness `claim` chose from the lane's record.

## Repo layout

Each package's own comment says more (`go doc ./internal/<name>`).

```
cmd/gh-hyperion/   the commands: flags, output, and the calls into internal/
internal/
  adapter/ home/ settings/ trust/    .hyperion.toml, the host's files and settings, trusted repositories
  board/ changes/ labels/            GitHub Projects behind a Tracker, change sets, label sync
  ghapp/ tokencache/ push/           acting as the GitHub App: tokens, push, fetch
  lane/ lanerec/ hook/ driver/       the claim, worktree and brief; the lane record; lane hooks; harness drivers
  sandbox/ cmdenv/                   the bubblewrap command, and the environment commands run in
  foreman/ watch/                    what the foreman decides, and one bounded look at CI
  planner/                           the planner's and the reviewer's call, and the check of the answer
  usage/ stats/ ciledger/            quota pools and pacing, factory figures, CI minutes
  view/ opbrief/ tui/ conductor/     the read model, the operator's brief, the terminal UI and its conversation
  journal/                           append-only JSONL per item
  agentctx/                          the check of agent-context files against the default branch
  attribution/ commitmsg/ checkfix/  checks of commits
  gittest/                           keeps tests that run git off the real repository
schema/      adapter, board changes, planner output
docs/        this plan, the contracts, adr/
plugins/     the Claude Code sidebar
.agents/     the skills
testdata/    fake gh responses and state directories
scripts/     scrub.sh (gitleaks, deny list, commit checks before a push), hooks, setup
.github/     ci.yml, the main ruleset, CODEOWNERS, hyperion-bots.txt
```

## Build order (each phase works alone, by hand first)

0. **Repo hygiene:** `scripts/scrub.sh` (gitleaks, the private word list and the attribution
   check) and a CI workflow that runs `go vet`, `go test`, gitleaks and `hyp attribution
   check` with no secrets. The attribution check is a required status check on `main`.
1. **Board:** `hyp board` commands (add draft, list, move, convert at claim) on GitHub
   Projects. Exit: a project runs its queue on the board for a week, by hand.
2. **Credentials:** the GitHub App, `hyp` minting a token per act, and Hyperion pushing a
   lane's branch and opening its pull request; the bot user retires (ADR 0003). Exit: a pull
   request opened by the App, from a session that held no GitHub credential.
3. **Lanes:** `hyp claim` and `hyp lane start`; a human starts each lane. Each worktree gets
   the attribution `commit-msg` hook. Built, against fakes: `hyp claim`, `hyp brief`,
   `hyp lane start`, `hyp lane done` and the three `hyp hook`s. Exit: five items delivered
   through lanes with no hand edits to the queue.
4. **Foreman:** `hyp foreman run` + `hyp watch` + the lane hooks, one lane, attended. Exit: a
   week with no hang and no wrong advance. Built, against fakes: `hyp watch`, `status`, `tick`,
   `wake-decision`, `needs-you`, `in-review`, `choke` and `hyp foreman run`. The contract is in
   `docs/adapter.md` ("The foreman").
5. **Planner:** queue shaping with the validator and fallback. Built, against fakes: `hyp plan`
   (and `--dry-run`), the proposal schema `schema/planner.json`, the validator, the fallback
   order, the cache by queue hash and the board writes (block, Size, status, position); one
   run of the real `claude -p --json-schema` against a made-up queue returned a plan the
   validator accepted. The foreman runs `hyp plan` on every tick, and the cache by queue hash
   makes that one call per change of the queue. Not built: a call to `agy`, and applying a split
   or a question. Exit: a queue of
   unshaped drafts goes to Ready with no hand edits, and a wrong or missing planner answer
   changes nothing but the order.
6. **Two lanes, operator nearby**: in working hours, on routine items with the Ready contract,
   within the pacing budget. The operator checks in rather than watches.

From 7 on, in this order, each marked built, partly built or not built (checked against the
code on 2026-12-25):

7. **Ready contract:** `apply` and `claim` refuse an item without it. Built.
8. **Front door:** the `/hyp-goal` skill, intake to a promoted batch in one yes. Built.
9. **Pacing:** host pools with a mode each, the window reserve, the claim's fit check and
   the `parked` state (ADRs 0013, 0026). Built.
10. **Proof and architecture gates** (ADR 0014, narrowed by ADR 0023). Partly built. Built:
    the verify verdict at the head that `hyp push` requires, the tier, the proof line on the
    pull request, the `architecture` class in an item's block and the tier M reviewer (off
    unless `review.reviewer` names one; only a Claude reviewer exists). ADR 0023 dropped
    `hygiene` and the done-when check as stages and the fail-at-base test. Missing:
    - the tier does not count `CODEOWNERS` before the first push, so an XS or S item on an
      owned path is pushed unreviewed;
    - code does not mark an item `architecture` from its predicted paths;
    - no spec gate before Ready;
    - a tier L lane gets no human gate and does not go to Needs you for being tier L;
    - a diff that strays into an architecture path does not stop: `hyp push` only lists the
      files outside the predicted paths.
11. **The factory measures itself:** `hyp stats` (merged changes per week of quota, the
    operator's share against the factory's, first-push green rate, rework). A retro
    (`/hyp-retro`) proposes rule changes and the number each should move. Built.
12. **Harnesses by role.** Partly built. A lane takes its harness from `harness.order` and
    its model by class from `[models]`; the reviewer's model is `review.reviewer`, and code
    picks its vendor and pool. Missing: the front door and the planner cannot be given a
    harness, model and pool as roles (the planner runs only on Claude Code, with a model from
    `--model` or `HYPERION_PLANNER_MODEL` and no pool), and lanes are not spread across
    subscriptions (the first installed harness wins).

Next, before what is left of 7 to 12:

13. **Hardening** (from the audit of 2026-12-25). Partly built:
    - **Leftover sessions.** A new turn first ends a `claude` that outlived its runner. Built
      (`docs/lanes.md`).
    - **Overlap on changed files.** A claim also compares an item's predicted paths with the
      files that running lanes on this host have changed. Built (`docs/board.md`, "Path
      overlap").
    - **The sandbox.** bubblewrap around each turn, opt-in per host
      (`docs/adr/0038-lanes-sandboxed-with-bubblewrap.md`). Built (`docs/lanes.md`, "A
      sandboxed turn").
    - **A verify limit.** Partly built: `host.verify_slots` limits how many Stop-hook
      `verify` runs go at once on a host (`docs/adapter.md`, "Verify slots"). Missing:
      `verify` has no time limit of its own (it is cut off after
      `deadlines.lane_turn_minutes`), and the slots and the foreman's cap of two pushes and
      rebases at once do not count each other.
    - **Three recorded runs**, added to `docs/exit-test.md`. Partly built: the hard kills and
      several lanes editing the same files are recorded. Missing: a one-lane ramp on a large
      compiled project.

### Later

- An unattended second harness.
- A reviewer from another vendor.
- A guided GitHub App setup.
- `hyp commits check-fix` for languages other than Go.

### Not planned

- A service manager unit (`docs/adr/0036-bare-hyp.md`).
- Trackers other than GitHub.
- A merge queue while the repository belongs to a user (`docs/adr/0015-merge-behind-main.md`).
- Container images per lane (`docs/adr/0038-lanes-sandboxed-with-bubblewrap.md`).

## Open questions

- The board's credential on a personal account: ADR 0004 proposes a user's token. Whether a
  `project`-only token can also convert a draft into an issue (it creates one in the repository)
  is unchecked against the live API.
- Usage budget source: how the foreman reads remaining agent usage before opening a lane.
  Proposed answer (ADR 0013): the harness's own quota reading where it has one, normalized;
  the journal's estimates where it has none; the harness's own limit messages as the last word.
  Each harness's reading needs a parser built from a real sample, never a guessed layout.
- Whether drafts stay out of the Issues tab in practice (check once in the UI).
