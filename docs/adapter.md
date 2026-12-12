# The adapter: `.hyperion.toml`

The adapter is the only Hyperion file a project holds. It names the project's own commands,
the gates where a human decides, and the limits Hyperion keeps. Hyperion never learns how a
project builds or what "safe" means there; it calls what the adapter names. The design is in
[`plan.md`](plan.md); the machine-readable form is [`../schema/adapter.json`](../schema/adapter.json).

Check a file with `hyp adapter check [-C dir]`. Every `hyp` command that needs the adapter
checks it first and stops at the first error.

## Where it lives

`.hyperion.toml` sits in the project's root. Hyperion looks for it from the working
directory (`-C dir`) upward and stops at the repository root, the first directory holding
`.git` (a directory, or a file in a linked worktree). A file above the root is never used: it
belongs to another project. No file is an error; Hyperion does not guess.

A lane's worktree holds its own copy of the file (it is tracked), so a lane reads the
adapter of the branch it works on.

## The file

An example for a made-up project, `acme-widgets`:

```toml
[project]
name      = "acme-widgets"               # optional; default: the directory's name
board     = "acme/3"                     # GitHub Project (user or org) number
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
order = ["claude"]                       # first available wins

[deadlines]
ci_minutes        = 45
ci_start_minutes  = 10
lane_turn_minutes = 30

[attribution]
enabled        = true
trailer        = "Assisted-by"           # value "<harness>:<model>", one line per tool
bots           = ["acme-bot@users.noreply.github.com"]   # authors whose commits need it
human_coauthor = "Dana <dana@example.com>"                # the supervising human
```

A test parses this block, so the example is always a valid file.

### `[project]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `name` | string | the directory holding the file | Names the project in the journal (`~/.local/state/hyperion/<name>/`) and in output. Letters, digits, `.`, `_`, `-`; at most 100. Set it if the file is read in a linked worktree, whose directory name differs |
| `board` | string, **required** | | The GitHub Project as `owner/number`, for a user or an organization. Its Status field must offer Inbox, Ready, In progress, In review, Needs you and Done; `hyp board` checks this and names what is missing |
| `base` | string | `origin/main` | The ref a lane's branch starts from. No spaces |
| `worktree` | string | `../<name>-{slug}` | A lane's worktree path, relative to the adapter's directory. `{slug}` is required, so two lanes never share a directory; `{type}` (the branch type, such as `feat`) is allowed; no other placeholder |
| `max_lanes` | integer | `1` | Lanes that may run at once, 1 to 16 |

### `[commands]`

Each value is one line: a shell command, or for `deliver` a harness command. Hyperion only
calls them; it does not parse them.

| Key | Default | Meaning |
|---|---|---|
| `verify` | **required** | Must pass before a lane's turn ends as done |
| `pre_pr` | none | Runs before a pull request is opened |
| `deliver` | none | Hands a finished lane over |
| `cleanup` | none | Removes what a finished lane left behind |

A key that is present must not be empty; leave it out instead.

### `[gates]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `human` | list of labels | `[]` | Labels the foreman never advances by itself. A label has no comma and no newline; none repeats |

### `[harness]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `order` | list of harnesses | `["claude"]` | First available wins. Known: `claude`, `agy`. At least one; none repeats |

### `[deadlines]`

Whole minutes, 1 to 1440. Every wait the foreman keeps ends at one of these.

| Key | Default | Meaning |
|---|---|---|
| `ci_minutes` | `45` | CI must reach a terminal state within this long of the push |
| `ci_start_minutes` | `10` | A required check still queued after this long counts as "CI did not start". Must not exceed `ci_minutes` |
| `lane_turn_minutes` | `30` | A lane's turn may run this long without a sign of life |

### `[attribution]`

The project's policy for AI-assisted commits; see
[`adr/0001-ai-attribution.md`](adr/0001-ai-attribution.md).

| Key | Type | Default | Meaning |
|---|---|---|---|
| `enabled` | boolean | `true` | Stamp and check the trailer |
| `trailer` | string | `Assisted-by` | The trailer key (letters, digits, `-`); its value is `<harness>:<model>` |
| `bots` | list of emails | `[]` | Author emails whose commits need the trailer; none repeats |
| `human_coauthor` | string | none | The supervising human as `Name <email>`, added as `Co-authored-by` |

## Rules for the whole file

- **Unknown keys are errors**, tables and keys alike, so a misspelling never falls back to a
  default silently.
- **Every problem is reported at once**, one per line, as `file: key: message`. A key in a
  list is named with its index, as in `gates.human[1]`. A syntax or type error stops at the
  first and gives its line.
- **Defaults are filled in after reading**, so a missing table is the same as an empty one.
- The schema cannot state two rules, which only the Go check holds: `ci_start_minutes` must
  not exceed `ci_minutes`, and `bots` addresses are compared without regard to case.
- This document, the schema and the Go types change together; `internal/adapter`'s tests fail
  if they drift: the example here must parse, every schema property must be a field, and the
  schema and the Go check must agree on a table of valid and invalid files.

## What the board and the item's text must hold

`hyp claim` reads the board and the item. The adapter says nothing of them; the project's
board and its issues do.

### The board's fields

| Field | Type | Meaning |
|---|---|---|
| Status | single select, **required** | Inbox, Ready, In progress, In review, Needs you, Done |
| Priority | single select, text or number | Claim order, best first: `P0`, `P1`, ... (`P` and a number), or `urgent`/`critical`, `high`, `medium`/`normal`, `low`, or a bare number. An unset or unknown value comes last |
| Lane | text, number or single select, **required to claim** | The slot a running lane holds, `1` to `max_lanes`. Hyperion writes it at claim and clears it at `hyp lane done`. A single select needs an option per slot. A board with no Lane field cannot run lanes, and `hyp claim` says so before it changes anything |

An item is **running** while its Lane is set, whatever its status.

### The item's `hyperion` block

A draft or issue may carry one fenced block in its body, whose info string is `hyperion` and
whose content is TOML. Every key is optional; a body with no block is the same as an empty one.

````
```hyperion
type      = "feat"                                # commit and branch type; default: the title's, else feat
paths     = ["internal/export/", "docs/export.md"]  # predicted paths
labels    = ["risk:high"]                         # labels the item carries or will carry
done_when = "acme export prints a CSV"            # the check that says it is done
```
````

| Key | Meaning |
|---|---|
| `type` | One of the conventional-commit types (`feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci`, `chore`, `revert`). It names the branch, `{type}/{slug}`. Without it the title's own prefix (`fix(board): ...`) is used, else `feat` |
| `paths` | Where the work is expected to touch: files or directories, relative to the repository root, no globs, no `..`. A path stands for itself and everything below it |
| `labels` | A draft has no labels, since GitHub holds labels on issues only. Labels here count as the item's own when the claim checks `gates.human`; an issue's real labels count too |
| `done_when` | Quoted in the brief as the lane's finish line |

The block is read strictly: an unknown key, a second block, a block never closed or a bad
value makes the claim pass the item over and say why. A block inside another fenced code
block (an example in a longer fence) is not read.

**Path overlap.** Two lanes never run at once if their `paths` could touch the same file:
`internal/x` and `internal/x/y.go` overlap, `internal/x` and `internal/xy` do not, and `.`
overlaps everything. An item with **no** `paths` is unknown, not empty: it overlaps every
other lane, so it is claimed only when no lane runs, and while it runs nothing else is
claimed. That is the price of an item nobody shaped, and the reason the shape step fills
`paths` in.

### Claim order

`hyp claim` takes, from Ready, the item with the best Priority, then the oldest on the board
(the time it was added to it), then the lowest ID. It passes over, and says why for each:

- an item gated by a `gates.human` label (compared without regard to case), unless
  `--attended`;
- an item whose `hyperion` block cannot be read;
- an item whose paths overlap a running lane's;
- anything that is not a draft or issue.

It refuses outright when `project.max_lanes` lanes are running.

## Claiming a lane

`hyp claim [--attended] [--model m] [--repo owner/name] [<item>]` does these, in this order.
Everything that can refuse comes first, before anything changes on GitHub.

1. Load the adapter; check the board has a Lane field and `project.base` names a commit
   (it does not fetch; run `git fetch` first).
2. Take a lock on the project, so two claims on one host cannot pick the same item.
3. Pick the item and its slot (above); choose a free branch `{type}/{slug}` (a numbered
   `-2`, `-3` if the name is taken) and worktree path from `project.worktree`; choose the
   harness (the first of `harness.order` that is installed) and check the model, which is
   `--model` or `$HYPERION_MODEL` and is required, because the attribution trailer names it.
4. A draft becomes an issue, in `--repo`, else the repository of `project.base`'s remote.
   An item that is already an issue is not converted again.
5. `git worktree add --no-track -b {type}/{slug} <path> <base>`.
6. Write `.hyperion/` in the worktree (below), and install the attribution hook.
7. Set Lane to the slot and Status to In progress, and append a `claim` line to the journal.

If anything after step 5 fails, the worktree and branch are removed, the lane is freed and a
`claim_aborted` line is journaled; the item is Ready again, as an issue if step 4 ran. The
command prints the lane as JSON (`hyp claim` is what `rex/lane.lua` runs): item, ref, lane,
branch, worktree, brief, session, harness, model, and `launch` (the argument vector, the
environment to set, and the variables to remove).

### The lane's files

A worktree's `.hyperion/` directory ignores itself (`.gitignore` holds `*`):

| File | What |
|---|---|
| `brief.md` | What the lane starts from (below). `hyp brief` writes it again |
| `lane.json` | The lane as `hyp claim` printed it. The hooks find their project and item here |
| `settings.json` | The hook settings Claude Code loads with `--settings` (below) |
| `hooks/`, `bots.txt` | The attribution `commit-msg` hook and the authors it stamps |

**The brief** is plain markdown built from facts, never from a session's account of itself:
the issue's text, its `done_when` and `paths`, the rules of a lane (no credential, never wait,
end the turn, run `commands.verify`), what the journal recorded, and the last failure, if a
later pass has not resolved it. A failure's output is cut to its last 6000 bytes and fenced so
it cannot close the fence.

**The commit-msg hook** stamps `<attribution.trailer>: <harness>:<model>` from
`HYPERION_HARNESS` and `HYPERION_MODEL` (set when the harness starts: `claude-code` or `agy`)
on commits whose author is in `attribution.bots`, and adds `human_coauthor`. It chains to the
project's own `commit-msg`. Git hooks are shared by every worktree of a repository, so the
lane's hooks are installed for the worktree alone: `core.hooksPath` is set in the worktree's
own config (this turns on `extensions.worktreeConfig` for the repository), and each of the
project's other hooks is passed through. With `attribution.enabled = false` nothing is
installed.

## Lane hooks

Three subcommands are what a harness calls. They read the harness's hook JSON on standard
input and answer on standard output, in Claude Code's contract. Outside a lane (no
`.hyperion/lane.json` above the harness's directory) each does nothing and exits 0. They never
touch the board or the App.

| Command | Event | What it does |
|---|---|---|
| `hyp hook heartbeat` | PostToolUse, Notification | Writes `<state>/hyperion/<project>/<item>.heartbeat` (the latest only): time, event, session, tool, and for a Notification its type, so a `permission_prompt` is visible. The Stop heartbeat (`Stop`, or `StopBlocked`, with `failed` when the budget ran out) is written by `verify`, after it has run, so the foreman never sees a turn end that is about to be sent back |
| `hyp hook no-wait` | PreToolUse | Denies waiting: a `sleep` of 30 seconds or more or one in a `while`/`until`/`for` loop, `watch`, `gh run watch`, any `gh ... --watch`, and the ScheduleWakeup, Monitor and Cron* tools. The agent is told "end your turn; the foreman will wake you". Commands are read as shell words, so text that only mentions these (a commit message, a grep) passes, and `sh -c '...'` is looked into |
| `hyp hook verify` | Stop | Runs `commands.verify` in the worktree, within `deadlines.lane_turn_minutes`. A pass lets the turn end. The first failure blocks the stop and gives the agent the output; the second ends the turn as failed (`failure` in the journal, `failed` in the heartbeat). Tries are counted from the journal and start again at a claim or a `wake` |

`hyp claim` writes this to `.hyperion/settings.json`, and `rex/lane.lua` starts
`claude --settings` with it. A project that wants the same hooks without Hyperion's launcher
can put the same under `hooks` in `.claude/settings.json`, with `hyp` on the PATH:

```json
{
  "attribution": { "commit": "", "pr": "", "sessionUrl": false },
  "hooks": {
    "PreToolUse":   [{ "matcher": "*", "hooks": [{ "type": "command", "command": "hyp hook no-wait" }] }],
    "PostToolUse":  [{ "matcher": "*", "hooks": [{ "type": "command", "command": "hyp hook heartbeat" }] }],
    "Notification": [{ "hooks": [{ "type": "command", "command": "hyp hook heartbeat" }] }],
    "Stop":         [{ "hooks": [{ "type": "command", "command": "hyp hook verify", "timeout": 1920 }] }]
  }
}
```

`attribution` turns the harness's own commit trailer, pull request text and session link off,
so the trailer the commit-msg hook adds is not doubled. The Stop hook's `timeout` is
`deadlines.lane_turn_minutes` in seconds plus 120: verify's own limit is the shorter one, so
`hyp` ends a slow verify and records it before the harness would kill it. A hook that cannot read its input, its
journal or its record never blocks the agent: it says so on standard error and exits 0.
The `agy` harness is started without hook settings; its hook contract is not known here, so
its heartbeat falls back to the screen (`docs/plan.md`, "Harnesses").

## Finishing a lane

`hyp lane done [--force] <item>` runs `commands.cleanup` in the lane's worktree (with
`HYPERION_PROJECT`, `HYPERION_ITEM`, `HYPERION_BRANCH` and `HYPERION_WORKTREE` set), removes
the worktree, appends a `close` line to the journal and clears the item's Lane, which frees
the slot. A failing cleanup, or a worktree with uncommitted work, stops it with nothing
removed; `--force` goes past both. The branch is kept: it holds the pushed work. It can be
run again, and skips what is done. A lane this host has no record of claiming is refused
without `--force`, which only frees the slot.
