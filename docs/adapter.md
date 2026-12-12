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
