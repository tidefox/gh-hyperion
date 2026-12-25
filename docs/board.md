# The board

What the board and an item's text must hold, how the board is shaped, and how it is planned.

This is part of the reference that starts at [`adapter.md`](adapter.md). A section named here
and not found in this file is in the index there.

## What the board and the item's text must hold

`hyp claim` reads the board and the item. The adapter says nothing of them; the project's
board and its issues do.

### The board's fields

| Field | Type | Meaning |
|---|---|---|
| Status | single select, **required** | Inbox, Ready, In progress, In review, Needs you, Done |
| Priority | single select, text or number | Claim order, best first: `P0`, `P1`, ... (`P` and a number), or `urgent`/`critical`, `high`, `medium`/`normal`, `low`, or a bare number. An unset or unknown value comes last |
| Size | single select or text | Written by `hyp plan` (a single select needs the options it offers; a text field takes `XS`, `S`, `M`, `L` or `XL`). Number fields are not written. A board with no Size field is planned without sizes |
| Lane | text, number or single select, **required** to run lanes | The slot a running lane holds, `1` to `max_lanes`. Hyperion writes it at claim and clears it at `hyp lane done`. A single select needs an option per slot. A board with no Lane field cannot run lanes: `hyp claim` says so before it changes anything, and `hyp board list` and `hyp adapter check` warn of it on standard error |
| Tier | single select | `S`, `M` or `L`, the review tier (ADR 0023): written by `hyp push` for a lane's pull request, derived in code from the item's class and Size and the pushed diff against the default branch's `CODEOWNERS` (see "Recording the review tier"). Never set by hand. A board with no single-select Tier field is left alone |

Status and Lane are the two fields a board must have. An item is **running** while its Lane is
set, whatever its status.

### Archiving Done items

A board read downloads every item that is not archived, so old Done items make each command
slower. `hyp board archive [-C dir] [--keep N] [--dry-run] [--json]` archives the Done items
beyond the newest `N` (default 30), oldest first, and prints them; `--dry-run` prints the same
list and writes nothing. Newest is by when the item last changed on the board, else by when it
was added. It never archives an item that an open item's `depends_on` names, a part (at any
depth) of an open split parent, an item holding a lane, or a redacted item. Nothing is
deleted and no issue is closed or edited; an archived item can be restored in the project.
`hyp stats` is unaffected: it counts from the journal and GitHub. A write that fails stops
the run (exit 1), naming what was already archived.

`hyp lane done` runs the same step after a merge (not with `--force`), with the default 30, at
most 5 items at a time, and never the item it just closed. A failure there is a warning and
the lane still closes.

### Setting a board up

A new GitHub Project has a Status field with Todo, In Progress and Done, which `hyp board`
refuses. `hyp board setup [-C dir] [--dry-run] [--keep-unused]` fits the project named by
`project.board`; its token is
the board's (`$HYPERION_BOARD_TOKEN`, else the `board-token` file in `~/.hyperion` or
`HYPERION_HOME`, else in the old `$XDG_CONFIG_HOME/hyperion/`, mode 600 or it is refused, else
`gh auth token`). **Scopes (ADR 0022):** a classic token with `project` for the board itself; a
user-owned board with a private repository also needs `repo`, because converting a draft to an
issue (`hyp board convert`, and the `hyp claim` that does it) fails with `Could not resolve to a
Repository` when the token cannot see the repository. `repo` reaches every private repository of
the account; an organization board, where the App can hold the Project permission, is the later
option.

- **Status.** An option that matches one of the six without regard to case is renamed to the
  spelling above (`In Progress` becomes `In progress`), keeping its ID, so its items stay. Any
  other option is removed if no item holds it. If an item holds it, **it is kept** and named in
  the output: move those items (`hyp board move`) and run setup again. Archived items count as
  holding an option. With `--keep-unused`, an option no item holds is kept and named too.
  Options keep the order they have; missing ones are added at the end. A Status field that is
  missing is created with the six.
- **Lane, Priority, Size, Tier.** Each is created when the project has no field of that name:
  Lane as text, Priority as a single select (`P0` to `P3`), Size as a single select (`XS` to
  `XL`), Tier as a single select (`S`, `M`, `L`). An existing Tier field gains whichever of
  `S`, `M` and `L` it lacks (matched without regard to case), at the end; every option it has
  is kept with its ID, name, color and description. Existing Lane, Priority and Size fields are
  not touched. A field of a type the table above does not allow (for example a date Lane, a
  number Size, or a text Tier) stops setup before it writes anything.
- It prints one line per change, or `nothing to change`, then a line per option it kept. A
  second run on a set-up board makes no write. Exit 0, 1 on a refusal or API error, 2 on bad
  usage. If a write fails, the lines printed so far are what was done.
- `--dry-run` reads the board, prints the lines a real run would print, removals included, and
  writes nothing; standard error says it was a dry run.

### Shaping the board: `hyp board edit`, `split`, `block`, `unblock`, `apply`

A conversation with a planner agent, or the operator's own words, changes the board through a
**change set**: a list of acts in JSON that code checks (`schema/board-changes.json`). The agent
proposes; `hyp` applies, and only the acts the operator accepted. The model has no way to move
an item, set a label or skip a check: an act has no field for a status or a label. The only
moves a set makes are Inbox to Ready, which carries the operator's own words, and the original
of a split to Done when the act says `close`.

| Act | Fields | What it does |
|---|---|---|
| `add` | `title`, `key`?, `body`?, `priority`?, `size`? | A new draft, in Inbox. `key` names it so a later act of the set can refer to it |
| `edit` | `item`, and at least one of `title`, `body`, `priority`, `size` | Changes an Inbox or Ready draft or issue. A body that has no `hyperion` block keeps the block the item had |
| `split` | `item`, `parts` (2 to 8 of `title`, `body`?, `priority`?, `size`?, `key`?), `close`? | New drafts in Inbox. The original stays as the parent: it waits for its parts (its `depends_on`), its body names them and it is never claimed ("Split parents", under Claim order); each part's body names the parent. A part takes the parent's Priority unless it says its own. With `close` the original goes to Done instead and waits for nothing |
| `block` | `item`, `by` | `item` waits on `by`: an entry in `depends_on` of its `hyperion` block, which a claim honours (see "Claim order") |
| `unblock` | `item`, `by` | Removes that entry |
| `promote` | `item`, `said` | Inbox to Ready. `said` is the operator's own words, shown in the diff; the code cannot check that they were said, so a skill that writes one must quote the session |

An item is named as `hyp board` names it (an ID, a unique prefix of 8 characters or more,
`#12`, `owner/name#12`), or by the `key` of an item added earlier in the set.

The whole set is checked against the board as it is when the command runs, and refused for any
one problem, with every reason listed and nothing written:

- an item that is not a draft or issue, is not in Inbox or Ready, or is in a lane;
- a **cycle** of blocks, counting the blocks the board already holds and those the set adds;
- a blocker that is **Done**, or is not on the board, or an item that waits on itself;
- a promotion with no `said`, of an item that is not in Inbox, of one that does not satisfy
  the Ready contract (missing `acceptance`, `paths`, `done_when` or `class` in its `hyperion`
  block, or an empty `Size` field on the board, judged on the item as the set leaves it), or
  of one a human gate holds (`[gates] human`, read from its labels and its block, as a claim
  reads them), whatever the order of the acts; and any edit whose new body would open or close
  a human gate, since a body's `hyperion` block can carry labels: a person changes a gate;
- a Priority or Size the board's field does not offer, or a field the board lacks;
- a body whose `hyperion` block cannot be read, a body over 65536 bytes, a title over one line
  or 256 bytes, an unknown field or a field the act does not take.

A new or retitled title that matches an open item's closely (the same words, or at least 70% of
three or more shared) is not refused: it is a `!` line at the end of the diff. The scan
(`commands.scan`) reads each title and each body that would be written, as it will stand once
the new items have IDs, before anything is written, so a text it stops stops the set.

- `hyp board apply [--yes] [--json] <changes.json|->` prints the diff (`+ add`, `~ edit`, one
  line to each thing that changes, `!` for a warning) and writes nothing unless `--yes`. Run it
  once without to show the operator, and again with `--yes` after their yes: the second run
  checks the board again. Writes go in a fixed order (new items, then fields, then bodies, then
  moves) and stop at the first that fails; the output says how far it got. The board is not
  rolled back, so a half-applied set is finished by hand or by a smaller set.
- `hyp board edit <item> [--title t] [--body-file f] [--priority p] [--size s]`, `split <item>
  --into file [--close]`, `block <item> --by <item>` and `unblock <item> --by <item>` are each a
  set of one act, run the same way. A person typed them, so they write at once; `--dry-run` shows
  the diff and writes nothing. `--into` is a JSON list of `{title, body, priority, size}` or one
  title to a line.
- `hyp board add` takes `--priority` and `--size`, refused before the draft is added when the
  board does not offer the value.

Not done here: a note on each item a set touched (a draft has no comments), and an MCP server
for the board.

### The item's `hyperion` block

A draft or issue may carry one fenced block in its body, whose info string is `hyperion` and
whose content is TOML. Every key is optional on an Inbox item; a body with no block is the
same as an empty one. Entering Ready (`hyp board apply` with `promote`) and being claimed
(`hyp claim`) enforce the **Ready contract** below.

````
```hyperion
type           = "feat"                                 # commit and branch type; default: the title's, else feat
class          = "routine"                              # routine or architecture (Ready contract)
goal           = "Export widgets as RFC 4180 CSV"       # optional one-line outcome
why            = "Operators import the table into spreadsheets." # optional motivation or context
out_of_scope   = ["JSON export"]                        # optional explicit non-goals
pointers       = ["docs/export.md"]                     # optional repo paths or URLs to read first
acceptance     = ["export writes one row per widget"]   # acceptance criteria (Ready contract)
paths          = ["internal/export/", "docs/export.md"] # predicted paths (Ready contract)
labels         = ["risk:high"]                          # labels the item carries or will carry
done_when      = "acme export prints a CSV"             # the check that says it is done (Ready contract)
depends_on     = ["PVTI_xxxx"]                          # items (board item IDs) that must be Done first
conflicts_with = ["PVTI_yyyy"]                          # items this must never run beside
```
````

| Key | Meaning |
|---|---|
| `type` | One of the conventional-commit types (`feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci`, `chore`, `revert`). It names the branch, `{type}/{slug}`. Without it the title's own prefix (`fix(board): ...`) is used, else `feat` |
| `class` | `routine` or `architecture` (`docs/adr/0014-proof-and-architecture-gates.md`). Required by the Ready contract |
| `goal` | Optional one-line outcome (`docs/adr/0020-ticket-fields-and-a-ruling-state.md`): no `\n`, `\r` or `\x00`, at most 256 bytes. Shown in the lane brief ahead of the lane's rules when present |
| `why` | Optional motivation or context; may span lines: no `\x00`, at most 1000 bytes. Shown in the lane brief ahead of the lane's rules when present |
| `out_of_scope` | Optional explicit non-goals for this slice: at most 50 non-empty entries (not whitespace-only), no `\x00`, at most 1000 bytes each. Shown in the lane brief ahead of the lane's rules when present |
| `pointers` | Optional repository paths or `http://`/`https://` URLs worth reading first: at most 50 non-empty entries, at most 1000 bytes each. Paths follow the same rules as `paths` (cleaned, relative, no `..` leaving the repository, no globs, backslashes or control characters); URLs must have a host and no whitespace or control characters. Reading hints only: never counted toward path overlap or architecture-path classification. Shown in the lane brief ahead of the lane's rules when present |
| `acceptance` | Non-empty acceptance criteria (at most 50 entries, 1000 bytes each). Required by the Ready contract |
| `paths` | Where the work is expected to touch: files or directories, relative to the repository root, no globs, no `..`. A path stands for itself and everything below it. Required by the Ready contract |
| `labels` | A draft has no labels, since GitHub holds labels on issues only. Labels here count as the item's own when the claim checks `gates.human`; an issue's real labels count too |
| `done_when` | Quoted in the brief as the lane's finish line. Required by the Ready contract |
| `model_class` | Optional proposed model class (`small`, `medium`, or `large`), checked against the deterministic routing rule when `model=auto` or `[models] route = true` is active |
| `depends_on` | Board item IDs (as `board list` prints them) that must be Done before a claim picks this item. An item that is not on the board any more (archived once done) is not waited for |
| `conflicts_with` | Board item IDs this item must never run beside, whatever the paths say. It holds from either side: a running lane that names the claimed item blocks it too |
| `ruling` | Optional open question awaiting an operator ruling (no `\x00`, at most 1000 bytes; ADR 0020). While non-empty, `hyp claim` passes the item over and `hyp board apply` refuses to promote it to Ready. Written by `hyp needs-you --kind ruling` and cleared by `hyp ruling` |

The block is read strictly: an unknown key, a second block, a block never closed or a bad
value makes the claim pass the item over and say why. A block inside another fenced code
block (an example in a longer fence) is not read.

**Ready contract.** An item enters Ready only with all five fields present: `acceptance`,
`paths`, `done_when` and `class` (`routine` or `architecture`) in its `hyperion` block, and a
non-empty `Size` field on the board (`docs/plan.md`, "The Ready contract"). `hyp board apply`
refuses a `promote` of an item without them, naming the missing fields, and `hyp claim`
refuses to claim one before any change on GitHub. `--attended` does not bypass the contract.

**Path overlap.** A claim passes over an item whose `paths` could touch the same file as a
running lane: `internal/x` and `internal/x/y.go` overlap, `internal/x` and `internal/xy` do
not, and `.` overlaps everything. A running lane counts with its item's `paths` plus the files
its worktree changed since the merge base with its base: committed, staged, unstaged and
untracked, but not ignored. The reason names the lane and, where there is one, an overlapping
file or path. Those files are read from this host's worktrees only. For a lane whose changes
cannot be read (another host's, a missing worktree, a git failure) its `paths` are used alone,
and `hyp claim`, `hyp next` and `hyp brief --me` warn. An item with **no** `paths` is unknown,
not empty: it overlaps every other lane, so it is claimed only when no lane runs, and while it
runs nothing else is claimed. That is the price of an item nobody shaped, and the reason the
shape step fills `paths` in.

### Claim order

`hyp claim` takes, from Ready, the item with the best Priority, then the first on the board
(the board's own order, which `hyp plan` writes and a person may drag). An unplanned board is in
the order its items were added. It passes over, and says why for each:

- an item whose issue or draft was not created by the repository owner, the App (the
  installation's bot login, when an App ID is configured), or a login in
  `claim.trusted_authors` (checked before the body is read; `--attended` does not bypass it);
- an item gated by a `gates.human` label (compared without regard to case), unless
  `--attended`;
- an item that was split into parts ("Split parents", below), before its block or Size is
  looked at; neither `--attended` nor `--self` bypasses it, and a named claim refuses with the
  same message;
- an item whose `hyperion` block cannot be read;
- an item with a non-empty `ruling` field in its `hyperion` block (an open question awaiting `hyp ruling`; `--attended` does not bypass it);
- an item missing any Ready contract field (`acceptance`, `paths`, `done_when` or `class` in
  its `hyperion` block, or an empty `Size` field on the board; `--attended` does not bypass
  it);
- an item of Size `L` or `XL`, unless `--self`: `M` is the largest the foreman claims
  ([`adr/0029-foreman-claims-at-most-size-m.md`](adr/0029-foreman-claims-at-most-size-m.md)).
  Split it with `hyp board split` (or `/hyp-plan`), or work it yourself with
  `hyp claim --self` (`/hyp-advance`). A named claim refuses with the same message,
  `--attended` does not bypass it, and `hyp brief`'s Next line skips it and says why;
- an item whose paths overlap a running lane's, or that names, or is named by, a running
  lane's item in `conflicts_with`;
- an item that `depends_on` an item that is not Done;
- anything that is not a draft or issue.

**Split parents.** `hyp board split` without `close` keeps the original as a parent. Its body
carries a `Split into:` line naming the parts, and that line, not its `depends_on`, is what
makes it a parent: the parts carry the work and no claim takes it, while an item that only
depends on others is claimed once they are Done. When `hyp lane done` (or the sweep or the
foreman, which close lanes the same way) closes a part's lane as merged and every part is then
finished, the parent moves to Done, so the items that depend on it can be claimed, and so in
turn does its own parent. A part is finished when it is Done and so are its own parts; a part
no longer on the board is not waited for. A parent that holds a lane is left alone. A part
that reaches Done any other way (moved by hand, say), or a board write that fails, leaves the
parent where it is: `hyp brief --me` lists it, with the command that closes it.

It refuses outright when the effective lane width is full: `--max-lanes`, else
`$HYPERION_MAX_LANES`, else `[host] lanes` of the host overlay, else `project.max_lanes`. The floor is `1` (pausing claims is
`hyp foreman pause` or `claim=false`), and `project.max_lanes` is the project's ceiling: a
value above it is an error naming both numbers, never a silent cap. The override comes only
from the operator's flag or environment, never from a file in a worktree (ADR 0005).

## Planning: `hyp plan`

`hyp plan [-C dir] [--dry-run] [--force] [--json] [--model m] [--budget-usd n] [--timeout d]`
shapes what is in Inbox and orders what is Ready (`plan.md`, "The LLM as planner";
`docs/adr/0007-planner-proposes-code-applies.md`). Only the planner is a model; every check and
every write is code.

1. **Ask.** It lists the board and builds one prompt from the Inbox and Ready items (a draft or
   an issue, not in a lane; at most 60; body text cut at 3000 bytes), plus the other live
   items as context for dependencies, and the repository's directories at `project.base` (top
   two levels, capped at 200, taken from the same tree listing the check uses; paths only, no
   file contents). Items are named `I1`, `I2`, ... in the prompt. The text of an item and the
   directory names are data in a JSON document; the system prompt says so, and states the rule
   that a predicted path must exist or be a new file in a directory that does. It runs
   `claude -p --output-format json --json-schema <schema/planner.json>` with no tools, no MCP
   server, no saved session, an empty working directory, the prompt on standard input, the
   board and GitHub credential variables removed, `--max-budget-usd` (default 1) and a timeout
   (default 3 minutes). The model is `--model`, `$HYPERION_PLANNER_MODEL`, or the harness's own.
2. **Check.** The answer must be one JSON value with exactly the schema's fields. It is
   rejected whole if any of these holds: an unknown or repeated item; an Inbox item under a
   `gates.human` label made Ready; a `size` the board's Size field does not offer; a `type`
   that is not a commit type; no `paths`, or a path that is absolute, has `..`, or has a glob;
   a path that is not in the repository at `project.base` (it must exist there, or be a new
   file whose directory does; a trailing slash says a directory, which must exist; if
   `project.base` cannot be read, no path can be shown to exist); no `done_when`; a
   `depends_on` or `conflicts_with` that is not a live item, is the item itself or repeats; a dependency cycle; an `order` that is not exactly the Ready items plus
   the Inbox items being shaped, or puts an item before what it depends on; a split with
   fewer than two parts; an item both shaped and held. The schema has no status and no label,
   so a proposal that asks for one is not valid.
3. **Write,** unless `--dry-run`, under the claim lock, which a plan takes before it reads the
   board and keeps until its writes are done (so a claim and a plan do not interleave, and two
   plans do not both call the planner for one queue: a plan refuses while a claim or another
   plan runs). For each item to shape: its `hyperion`
   block (the keys it lacks: `type`, `paths`, `done_when`, `depends_on`, `conflicts_with`;
   keys a person wrote stay, `labels` is never touched, the text around the block is kept),
   then its Size if empty, then Inbox to Ready; an item whose write fails stays where it is.
   Then the Ready items are put in the planner's order. A split and a question are printed and
   journaled and change nothing: the item stays in Inbox (or Ready) for a person.
4. **Fallback.** If the harness is not installed, the call times out or exceeds its budget,
   it errors, or its answer fails the check, Ready is ordered by Priority, then age, then ID,
   nothing is shaped, and the reason (`down`, `timeout`, `over_budget`, `error`, `invalid`,
   `too_large`) is printed and journaled as `plan_fallback` in the project's `planner.jsonl`.

**One call per queue change.** The answer is kept in the state directory
(`<project>/planner.cache`), keyed by a hash of the queue: each item's ID, title, text without
its `hyperion` block, labels and Priority, the gates, the Size options, the model and the
prompt version (changing the prompt or its input shape bumps the version and invalidates cached
plans once). The plan's own writes (status, block, Size, position) are not in the hash, so
the run after a plan makes no call; a claim, which takes an item out of the queue, or a
person's edit does. Once a run has carried a plan out, the same queue is **up to date**: later
runs print that and write and journal nothing, so a person's drag of an item or move back to
Inbox is not undone. A cached plan that was only dry-run is checked again against the board as
it is, then applied. A failed call is cached for ten minutes. `--force` plans again. `--dry-run` also caches, so the real run
that follows makes no second call, and writes nothing to the board.

The output is a line for the source, then one tab-separated line per write (`done`, `would`,
`FAILED` or `skipped`, the op, the item, the detail), each hold and the order; `--json` prints
the whole report. Exit 0 when a plan was made (a fallback is a plan), 1 if a write failed or the
board could not be read, 2 on bad usage. Journal entries: `plan` (in `planner.jsonl`),
`shaped` and `plan_held` (on the item).

A body of an issue is written with the board's token, which then needs `repo` as well as
`project` on a user-owned board with private repositories (ADR 0022); drafts are written as
drafts. A write the token cannot make is reported and
leaves the item in Inbox.
