# The adapter: `.hyperion.toml`

The adapter is the only Hyperion file a project holds. It names the project's own commands,
the gates where a human decides, and the limits Hyperion keeps. Hyperion never learns how a
project builds or what "safe" means there; it calls what the adapter names. The design is in
[`plan.md`](plan.md); the machine-readable form is [`../schema/adapter.json`](../schema/adapter.json).

Check a file with `hyp adapter check [-C dir]`. Every `hyp` command that needs the adapter
checks it first and stops at the first error. When a board token is at hand (`$HYPERION_BOARD_TOKEN`
or the `board-token` file; `gh` is not asked), `adapter check` also opens the board and warns on
standard error if it has no Lane field, so lanes cannot run; a board it cannot read is a note.
Neither changes the exit code.

## Where it lives

`.hyperion.toml` sits in the project's root. Hyperion looks for it from the working
directory (`-C dir`) upward and stops at the repository root, the first directory holding
`.git` (a directory, or a file in a linked worktree). A file above the root is never used: it
belongs to another project. No file is an error; Hyperion does not guess.

A lane's worktree holds its own copy of the file (it is tracked), so a lane reads the
adapter of the branch it works on.

### The host overlay

A host may choose who runs a lane and where without a commit, in a file of its own:
`$XDG_CONFIG_HOME/hyperion/<project>.toml` (default `~/.config/hyperion/`), named by
`project.name` (ADR 0019). It is read after `.hyperion.toml`, by `hyp` commands that load the
project's adapter, and from there only: never from the checkout or a lane's worktree, which an
agent can write. A missing file changes nothing.

It takes a closed list of host keys, and nothing else:

| Key | Type | Meaning |
|---|---|---|
| `[host] name` | string | A label for this host: letters, digits, `.`, `_`, `-`, at most 40 |
| `[host] lanes` | integer | This host's lane width, 1 to `project.max_lanes`. It sits below `--max-lanes` and `HYPERION_MAX_LANES` and above the ceiling, so `hyp claim`, `hyp status` and `hyp foreman can-claim` use it as the width |
| `[host] worktree` | string | This host's worktree path, in the form of `project.worktree` (`{slug}` is required; `{type}` is allowed). It replaces `project.worktree` here |
| `[harness] order` | list of harnesses | As in `[harness]` |
| `[models]` | | `route`, `large_min_remaining` and `[models.claude]`, `[models.agy]`, as in `[models]` |

For a host key the precedence is the flag, then the environment, then the overlay, then
`.hyperion.toml`, then the default. Any other key or table in the overlay is an error that
stops the command (`hyp claim` among them) and names the file and the key; it is never
ignored. A policy key (`merge`, `gates`, `attribution`, `review`, `claim`, `context`,
`commands`, `deadlines`, `rebase`, `labels`, and `project`) is called out as such. Policy
stays in the adapter on the default branch, because it decides what a lane may do or what
reaches `main`, and a file an agent can write must not decide that (ADR 0008, 0017). Every
place that reads the adapter from the default branch (`hyp automerge`, `hyp foreman`'s policy
reads, the agent-context check) goes through `Parse` and never sees the overlay. `[host]` in
`.hyperion.toml` is an unknown key.

`hyp adapter check` prints, after its summary line, `overlay: <file> sets <keys>` and every
host key with its value and the file it came from (the overlay, `.hyperion.toml`, or
`default`); with `--json`, the adapter's `host`, `overlay` and `host_origins`. `hyp doctor`
prints an `info  host overlay: <file> sets <keys>` line when there is an overlay, and fails
"the adapter loads", naming the key, when the overlay is not valid.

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
scan    = "make scan-text"               # a filter for every text sent to GitHub
deliver = "/deliver"                     # a harness command or a shell command
cleanup = "make clean-worktrees"
lane_allow = ["go test", "go vet"]       # what else a headless lane may run, with any arguments

[gates]
human = ["needs:human", "risk:high"]     # labels the foreman never advances by itself

[harness]
order = ["claude"]                       # first available wins

[models]
route               = false              # opt in to routing model classes from the item (or pass model=auto)
large_min_remaining = 30                 # refuse routed large claims when remaining quota is below this % (0 disables)

[models.claude]                          # maps model classes to concrete model names per harness
small  = "claude-haiku-4-5"
medium = "claude-sonnet-5-5"
large  = "claude-opus-5-5"

[models.agy]
small  = "gemini-4-flash"
medium = "gemini-4-neon-medium"
large  = "gemini-4-neon-high"

[deadlines]
ci_minutes        = 45
ci_start_minutes  = 10
lane_turn_minutes = 30

[merge]
auto = "squash"                          # let hyp automerge arm GitHub's auto-merge; absent: off

[rebase]
auto = true                              # let the foreman call hyp rebase on out-of-date PRs; default: false

[review]
reviewers = ["dana"]                     # users hyp push asks to review; absent or empty: nobody
teams     = ["maintainers"]              # team slugs in the repository's organization
reviewer  = "claude:acme-reviewer-model" # tier M reviewer: "none" or "<harness>:<model>", read from the default branch; default: "none"

[reviewer]
timeout_minutes = 10                     # the longest one review may take
budget_usd      = 1                      # the most one review may spend, in whole dollars
weekly_cap      = 20                     # reviews that may run in any seven days

[claim]
trusted_authors = ["dana"]               # extra logins whose items hyp claim may claim

[context]
extra = ["docs/agent-rules/**"]          # extra agent-context globs, read from the default branch

[brief]
habits = "ab"                            # habit block in the lane brief: "ab" (half of the lanes), "on" or "off"

[labels]
file = ".github/labels.yml"              # reviewed label file for hyp labels sync

[lab]
lane_runner = "pane"                     # how a Claude Code lane runs: "pane" or "headless"
conversation = false                     # whether /hyp offers the operator intercepts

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
| `board` | string, **required** | | The GitHub Project as `owner/number`, for a user or an organization. Its Status field must offer Inbox, Ready, In progress, In review, Needs you and Done; `hyp board` checks this and names what is missing; `hyp board setup` makes it so |
| `base` | string | `origin/main` | The ref a lane's branch starts from. No spaces |
| `worktree` | string | `../<name>-{slug}` | A lane's worktree path, relative to the adapter's directory. `{slug}` is required, so two lanes never share a directory; `{type}` (the branch type, such as `feat`) is allowed; no other placeholder |
| `max_lanes` | integer | `1` | Project ceiling on lanes that may run at once, 1 to 16. An operator may choose a smaller width (1 up to this ceiling) locally with `--max-lanes`, `HYPERION_MAX_LANES`, or `[host] lanes` in the host overlay |

### `[commands]`

Each value but `lane_allow`, a list, is one line: a shell command, or for `deliver` a harness
command. Hyperion only calls them; it does not parse them.

| Key | Default | Meaning |
|---|---|---|
| `verify` | **required** | Must pass before a lane's turn ends as done. Runs in the lane's worktree; `{root}` expands to the project's main checkout (below) |
| `pre_pr` | none | A check `hyp push` runs before it pushes a lane's branch and opens its pull request. It runs in the lane's worktree, but from Hyperion and not the lane: the command is read from the adapter at the project's main checkout, never the worktree (ADR 0005), `{root}` expands to the project's main checkout (below), with no GitHub credential and no `HYPERION_` variable in its environment, and must finish within `deadlines.lane_turn_minutes`. When it passes at the head, `hyp push` journals a `pass` verdict (`verify_passed`, recording whether the worktree was dirty or `HEAD` moved) for that commit so an operator-run lane or harness with no Stop hook can still push. A non-zero exit or a timeout stops the push: nothing is pushed and no pull request is opened or updated. It is journaled as `pre_pr_failed` with the end of the output, and the foreman wakes the lane to fix it (below). A project that leaves it out runs no command, and a push with `--no-pr`, or outside a lane, does not run it. **Not run twice:** `hyp push` skips it when the worktree is clean and the journal shows that the identical expanded command (usually the Stop hook's `commands.verify`, when the two are the same) already passed at the head, in the current claim, with `dirty` false. The latest run of that command at that commit decides, and the head's verdict must still be `pass`. A command that differs in any character runs. The skip prints one line and is journaled as `pre_pr_skipped` |
| `scan` | none | A filter for the text Hyperion sends to GitHub that someone or something other than Hyperion wrote: a pull request's title and body, an issue's, a comment, a draft's title and body (`hyp push`, `hyp needs-you`, `hyp in-review`, `hyp issue`, `hyp board add`, `hyp board convert`, `hyp claim`; the list below says what is and is not covered). The text arrives on standard input, whole and unchanged. `HYPERION_SCAN_KIND` says which text it is: `pr_title`, `pr_body`, `issue_title`, `issue_body` or `comment`. It runs in the project's main checkout, never a lane's worktree, so it is the project's own code and not the lane's, with no GitHub credential in its environment (the lane's environment, as `pre_pr` has it) and no `HYPERION_` variable but `HYPERION_SCAN_KIND`, and must finish within 60 seconds. A non-zero exit or a timeout means the text is not posted; the end of its output is shown. It runs before any token is minted. A project that leaves it out sees no change. **Whose filter it is:** in a lane, the adapter is the project root's, named by the lane record, so the lane cannot change it. Outside a lane, it is the adapter of the repository at `-C`, and a directory with no adapter has no filter; so outside a lane the filter is the caller's own choice, the operator's tool, and not a boundary against the caller |
| `deliver` | none | Reserved, and **not run**: it is validated so a project may name it, but nothing in Hyperion hands a finished lane over, and what that would mean (which harness, what it may touch) is not decided. A decision to run it is its own change |
| `cleanup` | none | Removes what a finished lane left behind. Runs in the lane's worktree; `{root}` expands to the project's main checkout (below) |
| `lane_allow` | `[]` | Command prefixes a headless lane may run beyond its own (below). A pane lane is not changed by it |

A command that is present must not be empty; leave it out instead.

**What else a headless lane may run (`lane_allow`).** Nobody can approve a command under
`claude -p`, so a headless lane is refused every command with no allow rule ("Headless lanes",
below). Name here what a lane needs to check its own work, such as `go test`, so that it can
test one package and need not wait for the full `verify`. Each entry allows the command as
written and with more arguments: `go test` allows `go test` and `go test ./internal/lane`,
and not `go vet`. An entry is refused, with the reason, when it is:

- empty, or a single word, which would allow that program with any arguments;
- repeated, or more than one line;
- holding a shell operator (`;`, `|`, `&`), a redirect (`<`, `>`), a substitution (`$`,
  backtick), a wildcard (`*`, `?`, `[`, `]`), a parenthesis or a backslash, quoted or not;
- holding `{root}`, which is not expanded here.

**A deny wins over `lane_allow`:** every deny rule stays in the lane's settings ("What a lane
inherits", below), and an entry cannot lift one. Like them it matches the start of a command,
so the check above does not make an entry safe: two words that run whatever follows them
(`sh -c`, `env NAME=value`, `npm exec`) allow everything, a denied act behind them included.
Name the narrowest command that does the job.

The list is read at each turn from the adapter at the project's main checkout, never a lane's
worktree, and it is not a host overlay key. A `hyp` older than the key rejects the adapter
that sets it, so rebuild `hyp` before merging one
([`adr/0032-commands-a-headless-lane-may-run.md`](adr/0032-commands-a-headless-lane-may-run.md)).

**Scripts from the main checkout (`{root}`).** `commands.pre_pr`, `commands.verify` and
`commands.cleanup` all run with the lane's worktree as their working directory, so a relative
path such as `scripts/scrub.sh` runs the lane's copy, which the agent can edit. Writing
`{root}/scripts/scrub.sh` expands `{root}` to the resolved path of the project's main checkout
while still running the command in the lane's worktree, so the script that runs is the
operator's copy and not the lane's (while commands without `{root}`, such as a project's own
test suite in `commands.verify`, still run the lane's code as before). `{root}` is shell-quoted
for its quoting context when the path holds spaces or shell metacharacters. It is not expanded
in `commands.scan` (which already runs in the main checkout) or `commands.deliver`. Every
`{root}` reference must stand alone (for example `make -C {root} pre-pr`) or start a path
inside the main checkout (`{root}/scripts/scrub.sh`): no path or word prefix before it, no
suffix without `/`, no `..` path segment (checked when the adapter is parsed), and at run time
no symlink along that path may be broken or resolve outside the main checkout.

**The environment an adapter command gets.** `commands.verify` (the Stop hook's and the one
`hyp rebase` runs), `commands.pre_pr` and `commands.scan` are the project's own code, and its
tests may exercise its own Hyperion integration. So that they behave under a lane as they do
in CI, each runs with hyp's environment minus:

- every variable whose name starts with `HYPERION_`: the lane's (`HYPERION_HARNESS`,
  `HYPERION_MODEL`), the operator's (`HYPERION_MAX_LANES`, `HYPERION_PLANNER_MODEL`) and the
  credentials (`HYPERION_APP_ID`, `HYPERION_APP_KEY`, `HYPERION_BOARD_TOKEN`);
- the GitHub credentials (`GH_TOKEN`, `GITHUB_TOKEN` and their enterprise forms), and the
  variables that point git at another repository (`GIT_DIR`, `GIT_WORK_TREE`, and the like),
  as for every act of a lane's code (ADR 0003). The Stop hook's verify already runs in the
  lane's own environment, which has none of them.

The allow-list is what hyp sets for one command on purpose, added after the removal:
`HYPERION_SCAN_KIND` for `commands.scan` (the table below), and nothing for the others. No
`HYPERION_` variable passes through from outside, and the adapter cannot ask for one. Anything
else in the environment (`PATH`, `HOME`, `CI`, the project's own variables) is left as it is.
`commands.cleanup` is not an adapter check: `hyp lane done` gives it `HYPERION_PROJECT`,
`HYPERION_ITEM`, `HYPERION_BRANCH` and `HYPERION_WORKTREE` (see "Finishing a lane").

**What `commands.scan` covers.** Each place Hyperion sends text it did not generate itself
runs the filter first, before the text leaves:

| Text | Kind | Where |
|---|---|---|
| a pull request's title and body, and any `.hyperion/review-reply.md` | `pr_title`, `pr_body`, `comment` | `hyp push`, when it may open or update a pull request |
| a comment, including the line `needs-you` and `in-review` post | `comment` | `hyp needs-you`, `hyp in-review`, `hyp issue comment`, `close` and `reopen` with `--comment-file` |
| an issue's title and body | `issue_title`, `issue_body` | `hyp issue create` and `edit` |
| a draft's title and body | `issue_title`, `issue_body` | `hyp board add` (on the board), `hyp board convert` and the `hyp claim` that turns a draft into an issue (the draft's text as it stands on the board) |
| the title and whole body of each item a change set adds or rewrites | `issue_title`, `issue_body` | `hyp board edit`, `split`, `block`, `unblock` and `apply`, all before the first write, and in a dry run too |
| a ruling question or answer and the updated item body | `issue_body` | `hyp needs-you --kind ruling` and `hyp ruling`, before any write |

It does not cover what Hyperion writes from fixed words and values it has checked, or what is
not text a person reads: the block `hyp plan` writes into an item's body (its type, paths that
exist at the base, and item IDs; the rest of the body is the item's own text, sent back
unchanged), the board's status, lane, size, tier and order, the fields and options `hyp board setup`
creates, labels and milestones in `hyp issue`, the name of a pushed branch, and the commit
messages and files a push carries (git objects; `commands.pre_pr` and the project's CI are the
check there).

### `[gates]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `human` | list of labels | `[]` | Labels the foreman never advances by itself. A label has no comma and no newline; none repeats |

### `[harness]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `order` | list of harnesses | `["claude"]` | First available wins. Known: `claude`, `agy`. At least one; none repeats |

### `[models]`

Maps the three model classes (`small`, `medium`, `large`) to concrete model names per harness,
under `[models.claude]` and `[models.agy]`, and configures opt-in model-class routing.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `route` | boolean | `false` | Opt in to deterministic model-class routing and escalation on repeated failure when no named model is pinned (equivalent to passing `model=auto`) |
| `large_min_remaining` | integer | `30` | Minimum remaining quota percentage (`0` to `100`) on a harness's configured host quota pools before a routed run may claim a `large`-class item; `0` disables this floor while normal ADR 0013 pacing still applies |
| `<harness>.small` | string | none | Model name for the `small` class on `<harness>` (one word, no spaces or `:`) |
| `<harness>.medium` | string | none | Model name for the `medium` class on `<harness>` (one word, no spaces or `:`) |
| `<harness>.large` | string | none | Model name for the `large` class on `<harness>` (one word, no spaces or `:`) |

Every harness class key is optional; a key that is present must not be empty. When a lane asks
for a class that its harness does not map, it falls back to the nearest mapped class for that
harness (`small` <-> `medium` <-> `large`; when `medium` is unmapped and both `small` and
`large` are mapped, `large` wins rather than downgrading). If the harness maps no classes at
all, a class request is refused.

**Pinned by default.** A named model always wins and is never second-guessed:

1. `hyp claim --self` uses the session's own model (`--model` or `$HYPERION_MODEL`) and records
   `model_class` as `pinned`. (`--model auto` is refused with `--self`.)
2. A foreman run with `model=<name>` (`hyp claim --model <name>` or `$HYPERION_MODEL`, where
   `<name>` is not `auto`) uses that model for every lane and records `model_class` as `pinned`,
   even when `[models] route = true`.
3. When no run-level named model is set, an item labelled `model:<class or name>` (on the issue
   or in its `hyperion` block's `labels`) pins that item: a class (`small`, `medium`, `large`)
   maps through `[models.<harness>]` with nearest-mapped fallback and records the mapped class;
   any other name is used as-is and records `pinned`. Conflicting `model:` labels refuse the
   claim. Pinned lanes never escalate.

**Opt-in routing (`model=auto` or `[models] route = true`).** When a run opts in via
`model=auto` (`hyp claim --model auto`, `HYPERION_MODEL=auto`, or `rex/foreman.lua model=auto`)
or `[models] route = true` in `.hyperion.toml`, and no pin above applies, code picks the model
class by a deterministic rule:

1. **Size**: `XS`/`S` -> `small`, `M` -> `medium`, `L`/`XL` -> `large` (an unknown or empty
   size defaults to `medium`). The foreman claims nothing above `M`
   ([`adr/0029-foreman-claims-at-most-size-m.md`](adr/0029-foreman-claims-at-most-size-m.md)),
   so Size alone brings none of its claims to `large`.
2. **`docs`/`chore` step-down**: items of commit type `docs` or `chore` move one class down
   (`large` -> `medium`, `medium` -> `small`), unless a rule below floors them at `large`.
3. **`large` floor ("at least large")**: an item with `class = "architecture"`, any predicted
   path under an ADR directory (`adr` or `adrs`, such as `docs/adr/...`), or any predicted path
   owned in `CODEOWNERS` at `project.base` is at least `large`.

The planner (`hyp plan`) may propose an optional `model_class` (`small`, `medium`, or `large`)
on shaped items; code checks it against the rule above and rejects the proposal when it breaks
the rule (falls below the rule's minimum class for that item). When accepted, `model_class` is
written to the item's `hyperion` block and re-checked at claim time.

**Escalation on failure (routed runs only).** For a routed lane (`routed: true`), when the lane
is red in CI twice (`ci_failed` after a prior `ci_failed` wake on the current class) or runs
out of choke wakes (`choked`), the foreman moves the lane up one class (`small` -> `medium` ->
`large`, mapped through `[models.<harness>]`), journals an `escalate` entry with the reason,
updates the lane record, rewrites `.hyperion/brief.md`, and restarts the harness on the higher
model with a fresh wake budget. When the lane is already at the highest mapped class, or when
its diff touches agent-context files (ADR 0017), it goes to Needs you instead. A pinned lane
never escalates and goes to Needs you as before.

**Quota floor for large claims.** In a routed run, when any configured host quota pool window
for the chosen harness has remaining quota (`1 - used`) below `models.large_min_remaining`
percent (while normal ADR 0013 pacing gates are still open), `large`-class claims are refused
(and passed over when picking from Ready) while `small` (and `medium`) claims are let through.

### `[deadlines]`

Whole minutes, 1 to 1440. Every wait the foreman keeps ends at one of these.

| Key | Default | Meaning |
|---|---|---|
| `ci_minutes` | `45` | CI must reach a terminal state within this long of the push |
| `ci_start_minutes` | `10` | A required check still queued after this long counts as "CI did not start". Must not exceed `ci_minutes` |
| `lane_turn_minutes` | `30` | A lane's turn may run this long without a sign of life |

### `[merge]`

Whether Hyperion may arm GitHub's auto-merge on its own pull requests; see
[`adr/0008-auto-merge.md`](adr/0008-auto-merge.md).

| Key | Type | Default | Meaning |
|---|---|---|---|
| `auto` | string | none (off) | `squash`, `merge` or `rebase`: the method `hyp automerge` asks GitHub to merge with once the branch rules are met. Absent or empty, `hyp automerge` refuses and names this key |

The key is read from the adapter on the repository's default branch, never from a local file
(see "Arming auto-merge" below). Hyperion never merges: it only asks GitHub to. A project that
sets `auto` must have branch rules that keep a human in the loop (required reviews, code
owners, required checks), because those are what stop the merge until a person has looked. It
must also dismiss stale approvals when new commits are pushed, or require approval of the most
recent push: Hyperion may push to the branch after arming it, and without that rule an earlier
approval could carry commits nobody reviewed. `hyp doctor` checks these rules on the base
branch; `hyp automerge` does not re-check them on each arm.

"A recommended profile for a project that turns on auto-merge" (below) puts the adapter keys
and the ruleset together.

**Behaviour by merge method:**

| Method | `hyp push` & `hyp automerge` | `hyp attribution check` | `hyp doctor` |
|---|---|---|---|
| `squash` | `hyp push` gives the pull request a conventional subject of at most 72 characters (the item's title when it qualifies, else the single commit's subject, else normalized); `hyp automerge` passes the distinct attribution trailers as the squash commit body (`squashBody`), leaving the headline as GitHub's default (the pull request title) | Checks non-merge commits in `base..head`; with `--pr-title`, also checks the pull request title as a conventional commit subject of at most 72 characters | Checks `allow_auto_merge`, `allow_squash_merge`, base rules, and that the repository's default squash commit uses `PR_TITLE` and `COMMIT_MESSAGES` ("Pull request title and commit details") so a manual squash merge keeps the title and trailers |
| `rebase` | `hyp push` gives the pull request a conventional subject of at most 72 characters; `hyp automerge` arms rebase with no custom commit body (each commit lands verbatim) | Checks non-merge commits in `base..head` as before (`--pr-title` is ignored unless `--merge-method squash` is passed) | Checks `allow_auto_merge`, `allow_rebase_merge` and base rules; squash commit template settings are not checked |
| `merge` | `hyp push` gives the pull request a conventional subject of at most 72 characters; `hyp automerge` arms merge commits with no custom commit body (each non-merge commit lands verbatim) | Checks non-merge commits in `base..head` as before (`--pr-title` is ignored unless `--merge-method squash` is passed) | Checks `allow_auto_merge`, `allow_merge_commit` and base rules; squash commit template settings are not checked |

When `merge.auto` is unset and no `--merge-method` flag is given, passing `--pr-title` to
`hyp attribution check` still checks the pull request title as a conventional commit subject.

### `[rebase]`

Whether the foreman (`hyp tick`) may call `hyp rebase` on an open, green pull request that is
behind the default branch.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `auto` | boolean | `false` | Let the foreman call `hyp rebase` when a pull request is out of date with the default branch. Off by default |

`hyp rebase` runs `commands.verify` (the lane's code) as the user that holds the App key, with
credentials removed from its environment but the key file readable (the same holds for
`commands.cleanup`). Until lanes run sandboxed ([`adr/0003-agent-credentials.md`](adr/0003-agent-credentials.md)),
the owner opts in here from the project's main checkout; the worktree's copy is never read.

### `[review]`

Who `hyp push` asks to review a lane's pull request.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `reviewers` | list of logins | `[]` | GitHub users to request. Each is a login: letters, digits and single `-`, at most 39; none repeats (case aside) |
| `teams` | list of slugs | `[]` | Teams in the repository's organization to request, by slug |
| `reviewer` | string | `"none"` | The tier M reviewer: `"none"` (off) or `"<harness>:<model>"`, e.g. `"claude:acme-reviewer-model"`. The harness is one of `claude` or `agy`, the model one word with no spaces or `:`. Anything else is refused by `hyp adapter check` |

With neither, `hyp push` requests nobody, as before. Otherwise it requests them each time it
opens a pull request and each time it updates one, forced or not: a reviewer who already
reviewed is asked again, so a rebase or a new commit reaches them (see "Asking for a review"
below). The App and the pull request's author are never asked.

`review.reviewers` (read from `.hyperion.toml` on the repository's default branch, never from
a lane's worktree) is also the allow-list of GitHub user logins whose `CHANGES_REQUESTED`
review may wake a lane (see "What the foreman does" and
[`adr/0016-review-requested-wakes.md`](adr/0016-review-requested-wakes.md)). `review.teams`
is not expanded for review wakes.

**`review.reviewer`** is the one setting that decides whether the tier M reviewer
([`adr/0023-prove-a-lane-by-tier.md`](adr/0023-prove-a-lane-by-tier.md), and "The tier M
reviewer: `hyp reviewer`" below) runs: one fresh, toolless model session that reads a lane's
head commit once, before it is pushed. Its default is `"none"`: no reviewer, so off is a choice
the file can state, not a gap left by a missing model. With `"none"`, a tier M lane is pushed as
before and `hyp reviewer` journals `reviewer_skipped` with `why = "off"` for its head. With
`"<harness>:<model>"` the reviewer runs on that model; the vendor that reviews a given lane is
still chosen per lane (see "The tier M reviewer"). It is read from `.hyperion.toml` on the
repository's default branch (the lane's base), never from a lane's worktree, so a branch cannot
switch its own review off or weaken it. `hyp adapter check` and `hyp doctor` print the setting
and where it came from: the adapter file, or the default.

The old `[reviewer] model` key is retired: a file that sets it is refused, naming the key.

### `[reviewer]`

The limits of the tier M reviewer, once `review.reviewer` turns it on.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `timeout_minutes` | integer, 1 to 1440 | `10` | The longest one review may take. A review that takes longer is skipped as `timeout` |
| `budget_usd` | integer, 1 to 50 | `1` | The most one review may spend, in whole dollars (`--max-budget-usd`). A review that runs over is skipped as `over_budget` |
| `weekly_cap` | integer, 1 to 1000 | `20` | Reviews the project may run in any seven days, counted from the journal (a review that passed or blocked, and a skip after a call). At the cap a review is skipped as `weekly_cap` |

### `[claim]`

Who `hyp claim` trusts to have authored a board item (an issue or a draft) whose text becomes
a lane's brief.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `trusted_authors` | list of logins | `[]` | Extra GitHub logins whose items `hyp claim` may claim, in addition to the repository owner and the App (the installation's bot login). Each is a GitHub login (letters, digits and single `-`, at most 39), optionally ending in `[bot]` for a bot account; none repeats (case aside). A user login never matches a bot, and a `[bot]` login only matches a bot |

### `[context]`

Extra repository-relative globs for agent-context files, added on top of Hyperion's built-in
set (`AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, `.claude/**`, `.agents/**`, `.gemini/**`,
`.hyperion.toml`, `.mcp.json`, and the other supported harness paths); see
[`adr/0017-agent-context-trust.md`](adr/0017-agent-context-trust.md).

| Key | Type | Default | Meaning |
|---|---|---|---|
| `extra` | list of globs | `[]` | Additional repository-relative globs to include in the agent-context file set. Single-line, no leading or trailing spaces, no leading `!`, `/` or `\`, no `..` segment, valid glob syntax, and no duplicates |

The key is read from `.hyperion.toml` on the repository's default branch through GitHub,
never from a lane's worktree or the local checkout (as `merge.auto`, ADR 0008). The adapter
can only add globs; it can never remove or negate any built-in glob.

### `[brief]`

What goes into a lane's brief beyond the item.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `habits` | `"ab"`, `"on"` or `"off"` | `"ab"` | Whether the brief carries the habit block, five short working habits with their reasons that the binary holds (`internal/lane/habit.go`). `ab` gives it to half of the lanes, chosen by a stable hash of the item ID, so a reclaim of the same item gets the same variant; `on` and `off` force it for every lane |

The environment variable `HYPERION_HABITS` (`ab`, `on` or `off`) overrides the key for the
claims made from that session. The variant a lane ran is fixed at its claim: it is journaled
in the `claim` entry as `habits` and kept on the lane record, so a rebuilt brief and a wake
carry the same block. `hyp stats` splits first-push green, wakes, `pre_pr` failures and files
outside the predicted paths by it. A lane claimed before this key existed has no variant and
is in neither group.

### `[lab]`

Switches for what is still being tried; each is off by default.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `lane_runner` | `"pane"` or `"headless"` | `"pane"` | How a Claude Code lane runs. `pane` is the harness's terminal UI in a Rex pane. `headless` runs each turn as `claude -p` (below). Fixed for a lane at its claim, so changing it moves no running lane. An `agy` lane and an operator-run lane are not changed by it |
| `conversation` | boolean | `false` | Whether the `/hyp` skill offers the operator intercepts (`docs/adr/0024-operator-intercepts.md`), and whether the operator's conversation may run ("The conversation", below). Off, `/hyp` only routes and no conversation starts |

Like the other policy-free keys the table is read from the adapter at the project's main
checkout, never a lane's worktree, and it is not a host overlay key. A `hyp` older than a key
rejects the adapter that sets it, so rebuild `hyp` before merging one.

#### Headless lanes

The lane still has its pane, and the pane runs `hyp lane headless -C <root> <item>`: one turn,
which ends when `claude` does. A wake, a resume or an escalation reopens the lane through
`rex/lane.lua`, which runs the next turn with `--prompt`. The turn is

```
claude -p --output-format stream-json --verbose --include-partial-messages --include-hook-events
  --permission-mode acceptEdits --settings <item>.settings.json --model <model>
  --session-id|--resume <session> [--effort <level>] -- <prompt>
```

**With no terminal (`hyp lane start`).** A headless lane also starts without Rex:

```sh
hyp lane start [claim flags] [<item>]                       # claim, then start the runner
hyp lane start --reopen [--prompt text] [--fresh] <item>    # the next turn of a claimed lane
```

The first form takes the flags `hyp claim` takes. It refuses before the claim when the lane it
would make is not headless (`lane_runner` is `pane`, the harness is not Claude Code, or
`--self`). The runner starts in a session of its own, so it goes on when the command or its
terminal ends. Its environment is the launch's: the variables claim names are removed, and it
reads the token file itself, so the token is in no argument. Its output, which a pane would
show, is appended to `<item>.runner.log`, with the token replaced by `<redacted>`. The command
prints `item`, `ref`, `branch`, `worktree`, `lane`, `harness`, the runner's `pid` and `log`
once the turn has begun. If the start fails after the claim, the lane stays claimed and the
message gives the reopen command.

`--reopen` refuses a pane or operator-run lane, and refuses while the lane's turn lock is held.
`--fresh` gives the lane a new session first, as `hyp lane fresh-session` does.

A lane started this way has no pane, and none is needed to see or stop a headless lane,
however it was started. `hyp status`, `hyp next` and `hyp tick` take it as alive while its turn
lock (`<item>.turn` in the state directory) is held and as exited otherwise, whatever a
heartbeat, a screen or `--pane` says, and they run no `rex` command for it. While the turn runs
the foreman does nothing to the lane (a merged or closed pull request and the board still
count). Once it has ended, the next tick acts, with no wait for a heartbeat to age; only a turn
that was asked for and has not begun is given three minutes to take the lock.

`hyp lane stop` ends the runner, `claude` and what they started, and holds the turn lock until
the slot is free. The lock file names the runner and `claude` by process id and start time: an
id whose start time differs is another process's by now and is never signalled. If the turn
cannot be ended, nothing on the board or in the journal changes. `hyp lane done` does not stop
a running turn.

- **The stream** goes to `<state>/<project>/<item>.stream.jsonl` (mode 0600), one JSON object
  per line as `claude` printed it, each turn appended after the last. The runner begins each
  turn with a marker line of its own:
  `{"type":"hyperion","subtype":"turn","session_id":...,"wake":...,"resume":...}`. The token is replaced by `<redacted>` in any line that holds it whole.
  It is for viewers: nothing judges a lane from it. It stays after `hyp lane done`, as the
  journal does, but without its `stream_event` lines (partial messages): once the journal is
  closed, `lane done` rewrites it through a temporary file and a rename, every other line byte
  for byte. A failure, or a turn still running, leaves the file and is a warning. The pane shows the model's text, each tool call and a line every 10 seconds.
- **Watching.** `hyp lane tail <item> [--follow]` prints the stream in plain text, and `hyp ui`
  shows it for the selected item on Enter as a conversation (docs/ui-design.md): the text,
  reading and searching folded to counts, a line per command or edit, and a line when a turn
  ends. For a pane lane both show the journal events and heartbeat instead.
- **Sessions.** A failure wake runs its turn in a new session (`--session-id`,
  ADR 0028): the prompt names the brief and carries the failure note. A turn cut off, by a usage
  limit once it resets or by a dead pane, is resumed (`--resume`). The limit is found in the
  pane, as for a pane lane.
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
  `close` entry's `cost` (`source = "turns"`, `turns`). A pane lane's `cost` has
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
  `failure` that says why; the foreman finds the pane exited and wakes the lane within the
  choke budget.
- **The time limit** is `deadlines.lane_turn_minutes`, for the whole turn, verify included.
  Past it `claude` is killed with every process it started. Closing the pane does the same,
  and journals no failure.

#### The conversation

The operator's own conversation (`docs/adr/0031-ui-design-and-conductor-inside.md`) is run by
`internal/conductor` and drawn by `hyp ui` (`docs/ui-design.md`), which without
`conversation = true` has no conductor at all. It is the operator's Claude Code, on their own
login and config, in the project's main checkout, one turn at a time across processes. A
linked worktree is refused, and `conversation` is read again at each turn. A turn is stopped on
request, when the UI quits, or after 15 minutes, with the processes it started. It reads and proposes, and cannot
write. The launch settings hold that, not the prompt:

```
claude -p --output-format stream-json --verbose --restricted --tools Read,Grep,Glob,Bash
  --permission-mode dontAsk --strict-mcp-config --disallowedTools 'mcp__*'
  --disable-slash-commands --no-chrome --settings <json> --append-system-prompt-file <file>
  [--add-dir <memory>] [--model <model>] [--effort <level>] --session-id|--resume <session>
```

The message goes on standard input. This needs a Claude Code with `--restricted` (2.1.248 or
later); an older one does not start.

- **Settings.** `--restricted` loads no user, project or local settings, and keeps the file
  tools inside the project and the memory directory below. `<json>` denies `Edit`, `Write`,
  `NotebookEdit`, `WebFetch`, `WebSearch`, any command with `--yes`, the lane deny rules and
  reading hyp's config directory and the App key; it allows the commands below.
- **What it knows at the start.** `--restricted` leaves out the project's rules and the
  operator's memory, so the launch adds them after its note on what the session may do: the
  project's `AGENTS.md`, else its `CLAUDE.md` (an `@` import in it is not followed), and the
  index, `MEMORY.md`, of what the operator's Claude Code remembers of this project. At most
  32 KiB of each goes in. The memory's directory, `<Claude config>/projects/<main
  checkout>/memory`, is open to `Read`, `Grep` and `Glob`, so a memory is read when it is
  needed; no tool here can change one. Without a memory, that part is left out. The text goes by a file only the operator can read,
  `<state>/<project>/conductor/prompt.md`, since every user of a host can see a command line.
  Claude Code keeps the prompt a conversation started with, so changed rules or a new index
  reach the next new conversation.
- **The guard.** Claude Code runs some read-only shell commands with no rule, and a rule
  matches only the start of a command. So a `PreToolUse` hook, `hyp hook conductor-guard`,
  refuses every tool but `Read`, `Grep`, `Glob` and `Bash`, and every command that is not one
  of the reads, spelled with the absolute path of `hyp`, with no quote, variable, glob, pipe
  or redirect. A hook that cannot judge a call exits 2, which refuses it.
- **The reads** are `status [--json] [--no-checks]`, `next [--json]`, `brief --me --peek
  [--json|--markdown]`, `board list [--status Inbox|Ready|Done] [--json]`, `stats [--since d]
  [--by size,model] [--json]`, `adapter check [--json]` and `board apply [--json] <file>`
  without `--yes`, on a file inside the project.
- **Environment.** The GitHub tokens, `HYPERION_APP_ID`, `HYPERION_APP_KEY`,
  `HYPERION_BOARD_TOKEN`, the provider API keys and git's redirect variables are removed. The
  reads find the board token in the `board-token` file or through `gh`'s login, and the App's
  key and ID in the config directory. A token that is only in the environment does not reach
  them, and the conversation warns of it.
- **Proposals.** The model cannot write a file. It puts a change set in a fenced block marked
  `hyperion-changes`; the package writes it to `<state>/<project>/conductor/proposals/`, checks
  it with `hyp board apply` without `--yes`, and returns the file, the diff and the command
  with `--yes`, which it never runs. At most 5 a turn. A caller checks the card again at the
  operator's yes: if the file or the diff changed, it is a new proposal and needs a new yes.
- **What is kept.** `<state>/<project>/conductor/conversations.json` holds each conversation's
  session id, title and time, and no text; Claude Code keeps the transcript. The title is the
  caller's, else the first line of the first message, cut to 60 characters.
- **Reported.** The stream's events, the conversation's cost so far (the CLI's estimate), and
  the context it holds out of the model's window.

### `[labels]`

Where `hyp labels sync` reads the repository's reviewed label taxonomy when no file argument is
given.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `file` | string | `.github/labels.yml` | Path to the reviewed YAML label file, relative to the project root. Must be one line and stay inside the project root (no leading `/` or `..` segments) |

### `[attribution]`

The project's policy for AI-assisted commits; see
[`adr/0001-ai-attribution.md`](adr/0001-ai-attribution.md).

| Key | Type | Default | Meaning |
|---|---|---|---|
| `enabled` | boolean | `true` | Stamp and check the trailer |
| `trailer` | string | `Assisted-by` | The trailer key (letters, digits, `-`); its value is `<harness>:<model>` |
| `bots` | list of emails | `[]` | Author emails whose commits need the trailer; none repeats |
| `human_coauthor` | string | none | The supervising human as `Name <email>`, added as `Co-authored-by`. The only co-author a bot's commit may name: an AI tool is named in the trailer, never as `Co-authored-by` ([`adr/0009-no-ai-coauthor.md`](adr/0009-no-ai-coauthor.md)) |

## Rules for the whole file

- **Unknown keys are errors**, tables and keys alike, so a misspelling never falls back to a
  default silently.
- **Every problem is reported at once**, one per line, as `file: key: message`. A key in a
  list is named with its index, as in `gates.human[1]`. A syntax or type error stops at the
  first and gives its line.
- **Defaults are filled in after reading**, so a missing table is the same as an empty one.
- The schema cannot state five rules, which only the Go check holds: `ci_start_minutes` must
  not exceed `ci_minutes`, the addresses of `bots`, the logins of `review.reviewers` and
  `claim.trusted_authors`, and the slugs of `review.teams` are compared without regard to case,
  `{root}` references in `commands.*` (allowed only in `pre_pr`, `verify` and `cleanup`,
  with every named path staying inside the project's main checkout), that `labels.file`
  stays inside the project root (relative, with no `..` segment), and that `context.extra`
  stays inside the project root (no `..` segment) with valid glob syntax.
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
refuses. `hyp board setup [-C dir]` fits the project named by `project.board`; its token is
the board's (`$HYPERION_BOARD_TOKEN`, else the `board-token` file in the config directory,
`~/.config/hyperion/` or `$XDG_CONFIG_HOME/hyperion/`, mode 600 or it is refused, else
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
  holding an option. Options keep the order they have; missing ones are added at the end. A
  Status field that is missing is created with the six.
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

**Path overlap.** Two lanes never run at once if their `paths` could touch the same file:
`internal/x` and `internal/x/y.go` overlap, `internal/x` and `internal/xy` do not, and `.`
overlaps everything. An item with **no** `paths` is unknown, not empty: it overlaps every
other lane, so it is claimed only when no lane runs, and while it runs nothing else is
claimed. That is the price of an item nobody shaped, and the reason the shape step fills
`paths` in.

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
   `-2`, `-3` if the name is taken) and worktree path from `project.worktree`; choose the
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
   refuses the claim (fail closed). If provenance does not hold, the claim refuses, the item
   moves to Needs you naming the file and commit, and `context_refused` is journaled.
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
7. `git worktree add --no-track -b {type}/{slug} <path> <base>`.
8. Write the lane's record and harness settings to the state directory, and the brief, a
   copy of the record and the attribution hook into the worktree's `.hyperion/` (below).
9. Set Lane to the slot and Status to In progress, and append a `claim` line to the journal
   (recording `harness`, `model`, `model_class`, which is `small`, `medium`, `large` or
   `pinned`, and the `host` ID).

If anything after step 7 fails, the worktree and branch are removed, the lane is freed, the
claim lock is deleted and a `claim_aborted` line is journaled; the item is Ready again, as an
issue if step 6 ran. The
command prints the lane as JSON (`hyp claim` is what `rex/lane.lua` runs): item, ref, lane,
branch, worktree, root (the project's main checkout, where the adapter is read from), brief,
session, settings, harness, model, `model_class` (`small`, `medium`, `large`, or `pinned`),
`mode` (set to `operator` for a `--self` lane, else absent), and `launch` (the argument vector,
the environment to set, and the variables to remove).

### Operator-run lanes: `hyp claim --self`

With `--self`, the session that runs the claim works the lane itself, in its worktree: the
operator's own agent, not a harness `rex/lane.lua` starts in a new pane. The claim does every
step above, refusals included (the model is still required, since the trailer names it), and
then the lane is marked operator-run: `mode` is `operator` in the record and in the `claim`
journal line, `launch.argv` is empty, no harness settings or hooks are written (nothing starts
a harness to read them), and `launch.env` holds the `HYPERION_HARNESS` and `HYPERION_MODEL`
the session's commits need, for the attribution hook. The harness is `--harness`, else
`$HYPERION_HARNESS`, spelled as the trailer does (`claude-code` or `agy`); none, or any other
name, refuses the claim, since a guess would put the wrong harness in every trailer. No harness
binary has to be installed. `rex/lane.lua` refuses to
open or reopen it.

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
never acts on the session: no wake, reopen, nudge, keys, pane close, push or rebase, and no
choke or Needs you for want of a pane or a heartbeat (`hyp status`, `hyp choke` and `hyp next`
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
`$XDG_STATE_HOME/hyperion/<project>/` (the journal's own), which holds, per item:

| File | What |
|---|---|
| `<item>.lane.json` | The lane's record, as `hyp claim` printed it (`mode` is `operator` for a `--self` lane), with `root`: the project's main checkout. Hooks, `hyp push`, `hyp brief` and `hyp lane record` read this one. Mode 0600; removed by `hyp lane done` |
| `<item>.push.lock` | Held by `hyp push` for as long as it pushes the lane (**What may run beside a tick**, below). Empty |
| `<item>.stream.jsonl` | A headless lane's stream, every turn's (`[lab] lane_runner`, above). Mode 0600; kept after `hyp lane done`, without partial messages |
| `<item>.runner.log` | The output of a headless lane's runner started by `hyp lane start`, every turn's. Mode 0600; kept after `hyp lane done` |
| `<item>.settings.json` | The per-lane settings loaded with `--settings`: hooks and attribution for Claude Code, or per-session `trustedWorkspaces` (this worktree only) for `agy` (below). Mode 0600; removed by `hyp lane done`. An operator-run lane has none |
| `<item>.claude/` | A Claude Code lane's private config directory (`CLAUDE_CONFIG_DIR`, "What a lane inherits" below). Mode 0700; holds `.claude.json`, which `hyp claim` seeds, and what Claude Code adds while the lane runs. Removed by `hyp lane done`, `hyp lane sweep` and the undo of a failed claim. A `--self` lane and an `agy` lane have none |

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
holds: conventional subject of at most 72 characters, a blank line after it, no emoji) and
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
| `hyp hook verify` | Stop | Runs `commands.verify` in the worktree, within `deadlines.lane_turn_minutes`. A pass lets the turn end. The first failure blocks the stop and gives the agent the output; the second ends the turn as failed (`failure` in the journal, `failed` in the heartbeat). Tries are counted from the journal and start again at a claim or a `wake`. In a lane it signs its answer with `hyperion: hook verify` on standard error, so that a viewer of the stream can tell it from another Stop hook |

`hyp claim` writes this to `<state>/hyperion/<project>/<item>.settings.json`, outside every
worktree, and `rex/lane.lua` starts `claude --settings` with it, and again on a resume, so an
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
    "Stop":         [{ "hooks": [{ "type": "command", "command": "hyp hook verify", "timeout": 1920 }] }]
  }
}
```

`attribution` turns the harness's own commit trailer, pull request text and session link off,
so the trailer the commit-msg hook adds is not doubled. The Stop hook's `timeout` is
`deadlines.lane_turn_minutes` in seconds plus 120: verify's own limit is the shorter one, so
`hyp` ends a slow verify and records it before the harness would kill it. A hook that cannot read its input, its
journal or its record never blocks the agent: it says so on standard error and exits 0. The
exception is a verify whose record is gone: that cannot pass. Claude Code stores folder trust
in `.claude.json` in its config directory, outside `--settings`; a lane's own directory has that
file, seeded by `hyp claim` to trust the lane's worktree alone, so nobody runs `claude` by hand
to accept a trust prompt and the user's own `~/.claude.json` is never written
("What a lane inherits", below).
The `agy` harness is started with `--settings` pointing to its state-directory settings file,
which sets `trustedWorkspaces` to the lane's own worktree alone (per-session, never written
to `agy`'s own `settings.json`, removed by `hyp lane done`), and without hook settings: its
hook contract is not known here, so its heartbeat falls back to the screen (`docs/plan.md`,
"Harnesses").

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
- **Reading credential files:** `~/.config/hyperion/` (the App key, the board token, the
  Claude Code token), `~/.config/gh/`, `~/.claude/.credentials.json`, `~/.git-credentials` and
  `~/.ssh/`, and the `.credentials.json` in the lane's own config directory (named per lane).

These rules catch mistakes, not attacks. A Bash rule matches the start of a command, so
`sh -c`, an alias or a binary called by its full path gets past it. A Read rule does not stop
`cat` in Bash. What holds is that the lane's environment has no credential, and Hyperion, not
the lane, pushes. The App key and board token files are still readable by the lane's user.
`agy` has no deny settings Hyperion relies on, no documented config-dir variable, and
`--settings` only adds keys, so an `agy` lane inherits the user's `~/.gemini/` and cannot be
isolated. That is a known limit, and `hyp doctor` prints an `info` line saying so whenever
`agy` is in `harness.order`.

**A Claude Code lane's private config directory** (`docs/adr/0021-lane-private-claude-config.md`).
`hyp claim` creates `<state>/hyperion/<project>/<item>.claude/` (mode 0700), writes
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
and saves what it prints to `claude-oauth-token` in the config directory (`~/.config/hyperion/`,
beside `board-token`), mode 0600, owned by the user running `hyp`, with nobody else able to
read it. The token goes into the lane's environment as `CLAUDE_CODE_OAUTH_TOKEN` at launch and
nowhere else: the lane record, the settings file, `.claude.json`, the journal, the brief and
every error message hold none. `hyp claim` prints it in the launch's environment, which
`rex/lane.lua` reads; `hyp lane record --with-token` does the same for a reopen, and plain
`hyp lane record` does not. The user's own `.credentials.json` is never read, linked or copied,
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

## Finishing a lane

`hyp lane done [--force] <item>` runs `commands.cleanup` in the lane's worktree (with
`HYPERION_PROJECT`, `HYPERION_ITEM`, `HYPERION_BRANCH` and `HYPERION_WORKTREE` set), removes
the worktree, deletes the local branch when the lane's pull request merged at its tip or the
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

`hyp lane record [--with-token] <item>` prints a claimed lane's record from the state directory,
as JSON; it is what `rex/lane.lua` reopens a lane from. A Claude Code lane's record holds no
token: `--with-token`, which `rex/lane.lua` passes, adds it to the launch environment, and
refuses when the token file is not usable.

## The foreman

The foreman keeps every wait outside the agent (`plan.md`, "Agents never wait"). It is
`rex/foreman.lua` and a handful of `hyp` commands; each command below does one bounded thing
and exits. Nothing here merges a pull request.

```sh
rex do rex/foreman.lua project=DIR lane=rex/lane.lua model=MODEL|auto [max_lanes=N] [max_claims=N] [until=TIME | hours=H] --for 12h
```

Every `interval` seconds (default 60), and when a harness exits, the script reads the lanes
with `hyp status`, and for each lane this host runs it captures the pane, calls
`hyp tick` and carries out the **ops** the answer lists, in order, stopping at the first that
fails. All the deciding is in `hyp tick` (Go, tested); the script holds no state and runs only
what `tick` prints, and only `hyp` commands from a short list (`brief`, `wake-decision`,
`needs-you`, `in-review`, `board`, `lane`, `push`, `rebase`), never anything naming a merge. A
`push` is started in the background and not waited for (**Pushes**, below). On start it
opens and closes a throwaway pane and waits for the exit event, because a misspelled event name
fails silently in Rex; no event, no foreman. It reads its view from GitHub, the journal and
the panes again on every tick, so it may be stopped and started at any time.

**The loop without Rex.** `hyp foreman run [-C dir] [--interval 60] [--max-lanes n]
[--claim=false] [--max-claims n] [--until time | --for dur] [--attended] [--model m]
[--effort level] [--plan=false] [--once] [--dry] [--logfile=false]` watches this host's headless
and operator-run lanes, claims into its free slots and plans the queue
([ADR 0034](adr/0034-foreman-and-lanes-without-rex.md)).

- After the lanes, each tick fills every free slot by the rules of **Filling the slots**, **The
  base**, **Pause and per-run budget**, **Halt** and **A red default branch** here: the same
  gates, the same backoff, the same fetch before a claim, each reason logged once and cleared by
  itself. The flags mean what the script's `claim`, `max_claims`, `until`, `hours` (`--for`),
  `attended`, `model` and `effort` do.
- A claim is `hyp claim` followed by the start of the lane's runner, as `hyp lane start` does.
  It claims only where the lane would be headless (`[lab] lane_runner = "headless"` and Claude
  Code); elsewhere it says so once and claims nothing.
- When the adapter on main is newer than this binary, no tick can read the project: it says so
  once, skips its ticks, and goes on by itself once the adapter loads. Turns that run go on.

- It ticks every `--interval` seconds (at least 5) and, having looked at the turn locks every 2 s,
  as soon as a headless turn ends. A plan's `recheck_seconds` brings one look at that lane.
- It makes each plan itself, with the code of `hyp tick`, and carries out the ops as the script
  does: in order, stopping at the first that fails, only the listed commands, never a merge. A
  `reopen` is `hyp lane start --reopen`; a `close_pane` of a headless lane stops its turn.
- A `push` and `hyp plan` run beside the loop, by the rules of **Pushes** and **The queue** here:
  at most two pushes, each a `hyp push` of a different lane, and one plan, which claims wait for.
  A lane whose push runs is not planned; one that found no free slot is planned again when a push
  ends, and a successful push's lane at once, so auto-merge is armed. While a push runs, the loop
  looks every 2 s whether it has ended; a finished plan is reaped at the next tick. A push has two
  hours and five minutes, a plan eight minutes. `--plan=false` turns the plan off, and `--once`
  waits for what it started.
- A pane lane, and a plan that types into a pane, is logged and left.
- It writes the board snapshot and `foreman.log` as the script does.
- One runs per project on a host: it holds `foreman.run.lock` in the state directory, and a second
  is refused, naming the first. `hyp status`, `next` and `brief` find it by that lock. While it is
  held, `hyp tick` plans nothing and `hyp foreman can-claim` stops with `foreman_run`, so a
  `rex/foreman.lua` left running acts on no lane, pane lanes included, and claims nothing.
- `--dry` prints each tick's ops and runs none, writes no snapshot and takes no lock (planning
  still journals what it sees, as `hyp tick` does).
- An interrupt ends the loop and every command it was running (pushes, the plan, a rebase, a
  reviewer). It stops no lane. A `hyp push` that is interrupted or terminated ends its
  `commands.pre_pr` too, and journals nothing unless the branch had already been pushed.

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
  as it started. Nothing restarts a foreman.

**Looking again sooner.** A harness with no Stop hook ends a turn, as far as the foreman can
tell, when its pane has sat unchanged at the idle prompt for 30 s with a clean worktree. When
a tick finds the pane at the idle prompt but not yet still that long, `hyp tick` says so with
`recheck_seconds` (the time left, rounded up), and the script looks at that one lane again a
second after, instead of at the next interval: a hookless lane is pushed about 30 s plus a few
after its turn ends, not up to a whole interval later. The decision stays in `hyp tick`; the
script only schedules the look, once per lane at a time, and it moves no interval tick. A lane
with a Stop hook names no time and behaves as before. The default `interval` stays 60 s: the
extra look reads the one lane, so the cost does not grow with the interval.

**Filling the slots.** After watching the lanes, each tick claims into every free lane slot, one
claim at a time. Before each claim the script asks `hyp foreman can-claim --running N`, where N is
the board's lanes less the ones this tick closed, and claims only when it answers `try_claim`. Go
says yes while a slot is free; after a claim that found nothing claimable, only when a start or a
closed lane arms a claim (`--armed`), when the Ready items in the board snapshot changed
(`ready_key`, compared with `--idle-ready`), or ten minutes after that answer (`--idle-since`). So a
run started with two free slots fills both, two lanes that close together are both replaced, and an
idle foreman does not run `hyp claim` on every tick. The pause, halt, budget and quota gates are
checked before each claim as before. With an older `hyp` that prints no `try_claim`, the script
claims only when a start or a close armed it, once.

**A red default branch.** A lane started from a broken base spends quota on a failure that is not
its own, so just before each claim (`hyp foreman can-claim` without `--running`, after every other
gate) Go reads the check verdict of the head commit of the default branch of origin's repository,
as it judges a pull request's. While it is red, `can-claim` stops with `base_red` (`base` gives the
branch, commit and failing checks) and the foreman claims nothing, logging that once for each
commit. Pending or missing checks hold nothing, and nor does a read that fails (`base_error`, which
the foreman logs). Claims go on by themselves once the head is no longer red. Branch protection
names required checks only for a pull request, so every check on the commit counts. Only the
foreman's claims wait: running lanes, pushes and closes go on, and `hyp claim` by hand does not
look, for example to take the item that fixes the branch. `hyp status` (not with `--no-checks`) and
`hyp brief --me` read the branch themselves and say that claims wait.

**The log.** Every line the foreman logs goes to standard output and is also appended to
`foreman.log` in the project's state directory (`$XDG_STATE_HOME/hyperion/<project>/`, created
if needed), so the log survives the terminal and needs no redirect. If the file cannot be
opened or written, the foreman prints one line saying so and goes on with standard output alone.
`logfile=false` turns the file off.

**The queue.** After watching the lanes, each tick polls any running `hyp plan -C DIR --json`
process and starts the next one as its own bounded background process (`rex.exec.start`,
`plan=false` turns it off; a `dry=true` foreman only says it would), so a tick never waits for
the planner while watching lanes or reacting to harness exits. The script does not decide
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
the planner's own timeout and the board writes.

**Pushes.** A `hyp push` the plan asks for runs `commands.pre_pr`, which may take as long as a
lane's turn, so the script starts it as its own bounded background process (`rex.exec.start`,
two hours) and goes on to the other lanes and to claims. At most two run at once, so that
parallel test suites do not overload the host. A lane whose push finds no free slot is not
queued: the script logs the wait once and looks at the lane again as soon as a push ends, and
`hyp tick` says again what to do. While any push runs, the script checks every 5 seconds
whether one has ended. It then logs `push finished`, or the failure as `stopped: ...` (a
timeout names the limit), and after a success looks at the lane again at once, so auto-merge is
armed without waiting for the interval; that look never starts another push. `hyp push`
journals the outcome itself, as it does run by hand. With `once=true` the script waits for
every push before it stops.

**What may run beside a tick.** The script acts on one thing at a time, except for two kinds of
background process: one `hyp plan`, and up to two `hyp push`, each of a different lane. So
while pushes run, the ticks, wakes, rebases, claims and a plan go on beside them.

- **A pushing lane gets no second act.** The script does not look at it, and `hyp push` holds
  the lane's push lock (`<item>.push.lock`, an `flock` in the state directory, so it is gone
  with the process) for as long as it runs: `hyp tick` answers `none` for the lane, without
  reading its pull request, and a second `hyp push` of it is refused, with nothing journaled.
  A foreman started while a push still runs therefore starts no second one. A merged pull
  request closes the lane on the first tick after the push.
- **A claim** may fast-forward the main checkout while a `pre_pr` runs, so a script that
  `pre_pr` names under `{root}` can change between two pushes, or during one.
- **`hyp rebase` and `hyp reviewer` still run inside the tick** and hold it until they end;
  `rebase` runs its `verify` and `pre_pr` beside any push that was already running, over the
  two-push limit. A push that ends meanwhile is logged once the tick is over.
- **Stopping the script stops its pushes** (Rex ends a script's commands with it). A push
  stopped that way journals nothing, and the next foreman pushes again.

**The base.** Before a claim, the foreman runs `hyp fetch --ff -C DIR` (the App, a read-only
token), so `project.base` and the main checkout (which holds the adapter that governs every
lane) stay current with the default branch. `--ff` fast-forwards the checkout only when it is
on the default branch with no tracked changes, running with hooks off and no token in the
environment; it never resets or stashes. When the checkout is dirty, on another branch, on a
detached `HEAD`, diverged, or in the middle of a git operation, `hyp fetch --ff` exits `3` with
the reason, and the foreman logs why and claims nothing until a person fixes it (running lanes
go on). `hyp claim` itself still does not fetch. A transient fetch failure (exit `1`: no
network, no App) is logged as `fetch failed, claiming from the checkout as it is` and the claim
goes ahead; a stale base costs a rebase, a skipped claim costs a lane. A `dry=true` foreman
only says it would fetch. Its time limit is 330 seconds, over fetch's own 5 minutes.

**Pause and per-run budget.** Two guards stop new claims without touching running lanes (no
lane's session is ever killed to enforce either):

- `hyp foreman pause [-C dir] [--reason text]` writes `foreman.pause` in the project's state
  directory (`$XDG_STATE_HOME/hyperion/<project>/foreman.pause`, mode 0600); `hyp foreman
  resume [-C dir]` removes it. Neither needs a GitHub credential. While paused, `hyp status`
  prints a leading pause line (`--json` stays the lane array), `hyp tick` withholds
  `claim_next` (setting `claim_blocked: "paused"`), and `rex/foreman.lua` claims nothing;
  running lanes go on, and once the pause is cleared the foreman claims again.
- `max_claims=N` (at most `N` successful claims in one foreman run) and `until=TIME` (RFC 3339,
  `YYYY-MM-DDTHH:MM`, or `HH:MM`) or `hours=H` (resolved once at startup to an RFC 3339
  end time) cap a run. A form without an offset is read in the host's zone, and the start line
  prints the end time in UTC and in that zone (`can-claim --json` gives `until` and
  `until_local`). An `HH:MM` that has already passed today is refused with both readings,
  not moved to tomorrow. Past either, `hyp foreman can-claim` and `hyp tick` withhold claiming
  (`max_claims` or `until`), and the foreman logs that it will claim nothing more in this run
  while continuing to watch running lanes. `hyp foreman can-claim [-C dir] [--claims n]
  [--max-claims n] [--until time | --for dur] [--json]` runs the same decision from the
  command line and writes nothing; `rex/foreman.lua` calls it before every claim (prior to
  fetching or launching `lane.lua`) and fails closed on a damaged pause file.

**Halt.** `hyp foreman halt [-C dir] [--reason text]` is the one stop for the whole project: it
writes `foreman.halt` beside `foreman.pause` (same directory, mode 0600, same shape) and journals
`foreman_halt` with the reason on the project's `foreman` journal item. While it stands,
`hyp foreman can-claim` stops with `halted` (checked before the pause), `hyp tick` plans no act for any
lane (action `none`, no ops, no failure record: no wake, nudge, reopen, push, rebase, escalation, park
or Needs you), and `rex/foreman.lua`, which carries out only what `hyp tick` plans, claims nothing and
logs why; it keeps the claim it owes, so it claims again once the halt ends. No lane is killed: panes,
worktrees and journals stay as they were. A merged pull request still closes its lane (a board fact),
with `claim_blocked: "halted"`. `hyp status` prints a leading halt line (`--json` stays the lane
array); `hyp next` and `hyp brief --me` show it too (`foreman.halted` in their `--json`). `hyp foreman
resume` clears the halt and the pause together and journals `foreman_resume` when a halt was cleared;
`hyp lane release` does not clear a halt. A damaged halt file fails closed, like a damaged pause file,
until `resume` removes it. `hyp plan` still shapes the board during a halt: it claims nothing.

### Operator intercepts

Decided in `docs/adr/0024-operator-intercepts.md`; **not yet built** (each is its own slice, and
changes this section in its pull request). Only the operator runs them, from a session on a host
that holds the project's state and outside any lane's worktree; a lane runs only `hyp lane
report`. None adds a board Status, and a note or reason is scanned with `commands.scan` and kept
to one size-capped line.

| Command | Journal | Status after | The foreman next |
|---|---|---|---|
| `hyp lane say <item> "<msg>"` | `say` | unchanged | Wakes an idle lane once, with fixed text, to read the note under Operator note in its brief; a working lane reads it next turn; shown once. No wake budget spent. An operator-run lane is not woken. Refuses an item with no lane |
| `hyp lane hold <item>` | `hold` | unchanged | Takes no act on the lane: no wake, reopen, nudge, escalation, deadline failure or move to In review. The slot stays taken; `hyp status` shows it held; a merged pull request still closes it. Idempotent |
| `hyp lane release <item>` | `release` | unchanged | Resumes normal ticks; deadlines and the wake budget count from the release. Idempotent; does not clear a halt |
| `hyp lane stop <item> [--to Ready\|Inbox]` | `stop` | Ready (default) or Inbox, Lane cleared | Ends the session (a headless lane's processes, else the pane) and frees the slot; keeps the branch, worktree and any open pull request. A later claim refuses to overwrite the kept branch and names it |
| `hyp lane override <item> --reason <text>` (built) | `override` (reason, gate, head SHA), then a `say` carrying the reason | the status it left (In progress), lane intact | The reason reaches the lane as an operator note in its next brief; the wake budget for that kind starts over, as at any Needs you. Refuses without a reason (exit 2), an item not in Needs you, or an unlisted gate, changing nothing. `hyp stats` counts overrides |
| `hyp foreman halt [--reason text]` (built; see Halt above) | `foreman_halt`, `foreman_resume` | unchanged | Claims nothing and acts on no lane, as if all were held, until `hyp foreman resume` (which clears a pause too). No session is killed; `hyp status` and `hyp brief` show it |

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

`hyp stats` sets headless lanes beside pane lanes (operator-run lanes are neither): lanes,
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
| `red` | A check failed, or the branch conflicts with its base | `ci_failed` (`failure`, `timed_out`), `ci_cancelled`, `ci_infra` (`startup_failure`, `stale`), `action_required`, `conflict` |
| `no-start` | A check was still queued, or none reported, `deadlines.ci_start_minutes` after the push | `ci_no_start` |
| `deadline` | Checks were not done `deadlines.ci_minutes` after the push | `ci_deadline` |
| `merged`, `closed` | The pull request itself ended; `closed` means without a merge | `pr_closed` |

Rules the verdict keeps:

- Every terminal state is mapped. A conclusion GitHub adds later, or a completed check with
  none, counts as failed: nothing advances on a state nobody has read. A status that is not
  completed (`queued`, `in_progress`, `waiting`, `requested`, `pending`, a required status
  nobody has reported) is pending.
- Red comes before the deadlines: a failure is reported at once, not when the clock runs out.
  A conflict comes first of all, since GitHub may not run the checks of a conflicting branch.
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
  `$XDG_CONFIG_HOME/hyperion/app-id`), minted for the one repository with
  `pull_requests`, `checks`, `statuses`, `contents` and `metadata` read, which ADR 0003 gives
  the App. An App that is configured and fails is an error, not a reason to fall back. Without
  an App, the board's user token does the same read-only work. Exit 0 whenever a verdict
  was reached, 1 on an API error, 2 on bad usage.

### Host identity: `hyp credential`, `hyp token`, `hyp doctor`

A host that is set up lets plain `git push` and `gh` act as the App (`docs/host-identity.md`,
ADR 0012). `hyp credential get|store|erase` is git's credential helper for `https://github.com`
only: it needs the repository path (`credential.useHttpPath`), mints a token for that one
repository with `contents` write and `metadata` read, and prints `username=x-access-token` and
`password=<token>`; `erase` drops the cached token; `store` does nothing. `hyp token [-C dir]
[-R owner/repo]` prints a token with `issues` write and `pull_requests`, `contents`,
`checks`, `statuses`, `actions` and `metadata` read, for `scripts/gh-wrapper`; it will not print
to a terminal. Tokens are cached in a 0700 directory as 0600 files until ten minutes before
they expire and are never revoked on exit. `hyp doctor [-C dir]` prints one `ok` or `FAIL`
line per rule (App ID and key, installation, `hyp` on `PATH` and the only helper for github.com,
`useHttpPath`, the wrapper first on `PATH`), a `fix:` line under each failure, and exits 1 when
any fails. With a valid adapter it goes on to the settings Hyperion relies on and that otherwise
show only when a step fails, reading them as the App with a token of `metadata` read (revoked
after): the repository allows auto-merge and the merge method `merge.auto` names (and when
`merge.auto` is `squash`, that the repository's default squash commit title is `PR_TITLE` and
its message is `COMMIT_MESSAGES`, "Pull request title and commit details", so a manual squash
merge keeps both the pull request title and the commits' attribution trailers), the base
branch has a required status checks rule, and when `merge.auto` is set, no rule on the base
branch restricts its pull request merge methods to others than `merge.auto`, its pull request
rule requires at least 1 approving review (or code owner review), and it either dismisses stale
reviews on push or requires approval of the most recent push (ADR 0008); no rule on a lane
branch (`feat/...`) stops the App creating, updating or force-pushing it; and the board token's
`project` scope (a classic
token's `X-OAuth-Scopes`; a fine-grained token lists none and passes on the board opening) and
that the board opens. GitHub may leave the merge settings out of an answer for the App's token
(they need push access): doctor then asks with the board token, a user's, and a setting no
token can read is a `FAIL`, never an `ok`. When `claude` is in `harness.order`, it also checks
that Claude Code has accepted the folder-trust prompt for the repository (`hasTrustDialogAccepted`
in `$CLAUDE_CONFIG_DIR/.claude.json`, else `~/.claude.json`), failing with the fix to run
`claude` once in the repository by hand and never marking a folder trusted on its own (`agy`
carries per-session `trustedWorkspaces` and needs no pre-trust). It last prints an `info`
section for each harness in `harness.order`: for any harness whose user config cannot be
isolated (such as `agy`, which inherits the user's `~/.gemini`), one `info` line stating that
known limit plainly, followed by one `info` line for each path the harness loads from outside
the repository (user instruction files, settings, MCP configuration, skills with where each
link leads, and plugins) and whether the user running `hyp` can write it. Those never fail the
run: that context is a known limit of what a lane is shown, so it is reported, not enforced.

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

### Needs you: `hyp needs-you --kind k --reason r <item>`

Moves the item to Needs you and posts **one line** on its issue, as the App (`issues: write`)
or else with the board token: `hyperion: needs you (lane 2): ci_failed: <reason>`. The reason
is cut to one short line and loses any `@`. It journals `needs_you` (kind, reason,
`previous_status`, whether the line was posted) and, with `--screen`, keeps the last 100 lines
of the lane's pane as `<item>.screen.txt` beside the journal. With `--kind ruling`, it scans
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
rather than `working`. A choked or stale lane is nudged (Esc, then "status?") or reopened
within the wake budget for `choked`; past it, the screen is saved, the item goes to Needs you
and the pane is closed.

### Bringing a branch up to date: `hyp rebase`

Pull requests merge by rebase only, so once one lands, every other open branch is "out of
date with the base branch" without a conflict, and someone has to rebase it. `hyp rebase
[-C dir] [--json]` is that act, run by Hyperion in a lane's worktree and never by the lane.
When the project opts in (`[rebase] auto = true`), `hyp tick` schedules it for an open, green
pull request (including one waiting for review) that is behind the default branch, and
`rex/foreman.lua` carries out the op (ADR 0006). It runs only while the lane's turn has ended.

In order:

1. Refuses outside a lane (the record is read from the state directory), when the worktree is
   not on the lane's branch, when the lane's last heartbeat is recent (an active beat within
   10 minutes, a `verify_start` within `deadlines.lane_turn_minutes` plus 2 minutes, or a
   `wake` after the last `Stop` within 10 minutes; a `Stop` or `idle_prompt` with no later
   wake, or a hookless lane with no heartbeat file, is allowed), when the worktree has
   uncommitted changes to tracked files or is in the middle of a rebase, merge or cherry-pick,
   or when `hyp push` has never pushed the branch (it has no pull request yet, so nothing is
   out of date).
2. Fetches the default branch as `hyp fetch` does (App, read-only token).
3. A branch that already holds `origin/<default>` is **up to date**: nothing is rewritten or
   pushed, since a needless force push restarts CI and its deadlines.
4. Rebases onto `origin/<default>` with the lane's hooks off, no editor, no global git config,
   and no credential in git's environment. Each commit keeps its message, so its attribution
   trailers stay; the committer of the replayed commits is the committer of the old head.
5. Checks attribution over `origin/<default>..HEAD` with the adapter's `[attribution]`, as
   `hyp attribution check` does.
6. Runs `commands.verify` in the worktree, with the credential variables and every
   `HYPERION_` variable left out of its environment (above), within `deadlines.lane_turn_minutes`. It runs the lane's code as the user
   that runs hyp, who can read the App key: like `hyp push`, this relies on lanes running
   sandboxed or as another user (ADR 0003), which it does not provide.
7. Pushes as `hyp push --force` does: first `commands.pre_pr`, if the project sets one, on the
   rebased branch (a failure puts the branch back, is journaled as `pre_pr_failed`, and is an
   error, exit 1); then the App, a token that writes contents and reads pull requests, leased on
   what hyp last pushed, so a commit someone added to the pull request since is never dropped;
   it journals `push` (so the CI clock starts again) and updates the pull request.

A conflict is **not resolved here**. The rebase is aborted, the branch is as it was, and the
result names the conflicting files. The same goes for a failed attribution check, a failed
verify, a rebase git could not do, and a push that was refused: nothing is left half done, and
the branch is put back where it was. `--json` prints the result: `outcome` (`up_to_date`,
`rebased`, `failed`), and for `failed` a `kind` (`conflict`, `verify_failed`, `attribution`,
`rebase_error`), a one-line `reason` (the files, for a conflict), `files`, and `next`: what
`hyp wake-decision` would answer for that kind now, `wake` for a `conflict` or `verify_failed`
within its two wakes and `needs-you` otherwise. `next` only reads: the foreman records the wake
(`wake-decision --record`) or moves the item (`needs-you --kind conflict --reason <reason>`).
A failed rebase is journaled as `rebase_failed`, whose reason and output the brief shows as
the last failure, so a woken lane reads the files, or the failing verify, and runs the rebase
itself. A push that landed but whose pull request step failed keeps the branch at what was
pushed and is an error (exit 1). Exit 0 when the
branch is up to date or was rebased and pushed, 3 when it could not be, 1 on an error (a
refusal, a fetch or push that failed), 2 on bad usage.

### Reading GitHub without a login: `hyp gh`

`hyp gh [-C dir] [-R owner/repo] -- <gh args...>` runs the `gh` CLI once with a short-lived,
read-only installation token of the App, for scripts on a host with no `gh` login. `-C` picks
the Hyperion project directory (default `.`), which must hold a valid `.hyperion.toml`, and
the repository is its `origin`; passing `-C <dir>` from another project's checkout reads that
second project with a read-only token minted for it. A directory with no valid `.hyperion.toml`,
or `-R` naming a repository other than `-C`'s `origin`, exits 2 with a refusal before a token
is minted. The token is narrowed to that repository and to the
read permissions the command needs, exists for one process, and is revoked when `gh` exits,
whether `gh` succeeded, failed or was interrupted. The exit code is `gh`'s. On a host where the
agent shares the user, a concurrent process of that user could read the token from `gh`'s
environment while it runs; that is why the token is read-only and why this door has no write
form (writes are `hyp push`, `hyp needs-you` and the other acts).

Only these commands run; anything else exits 2 with a message, before a token is minted:

| gh command | permissions (all read) |
| --- | --- |
| `pr view\|list\|checks\|diff\|status` | pull_requests, checks, statuses, contents, actions (a check's workflow run), metadata |
| `issue view\|list\|status`, `label list` | issues, metadata |
| `run list\|view\|download` | actions, metadata (`run view` also checks, for annotations) |
| `workflow list\|view` | actions, metadata (`workflow view --yaml` also contents) |
| `release list\|view`, `repo view` | contents, metadata |
| `api <endpoint>` | all of the above |

`api` is a GET of one path: `-X`/`--method` may only say GET, `-f`, `-F`, `--field`,
`--raw-field` and `--input` (which make a request a POST), a header that overrides the method,
a URL for an endpoint and the `graphql` endpoint are refused. Everywhere, `--hostname` is
refused, and so is `-R`/`--repo` or a URL naming another repository than the token's. gh runs
with the lane's environment (no credential, no git redirection) minus every `GH_*`,
`GITHUB_*` and `DEBUG` variable, plus `GH_TOKEN`, `GH_HOST=github.com`, `GH_REPO`,
`GH_PROMPT_DISABLED=1`, `GH_NO_UPDATE_NOTIFIER=1`, and `GH_CONFIG_DIR` set to an empty
directory of its own, removed after: the user's gh config is not read, since a setting there
(`http_unix_socket`, a host entry) could send the token somewhere else.

### The lanes: `hyp status`

`hyp status [-C dir] [--max-lanes n] [--no-checks] [--json]` prints a leading line showing the
number of running lanes and the width in force (`lanes: <running>/<width>`, with `(ceiling
<project.max_lanes>)` when narrowed by `--max-lanes`, `$HYPERION_MAX_LANES` or `[host] lanes`). When
`foreman.pause` is set, a line shows the pause even when no lanes are running. Without
`--no-checks`, a line says when the foreman's claims wait because the default branch's CI is red
(see "A red default branch"). Then one
tab-separated line per lane (an item whose Lane is set), by slot: item id, issue reference,
board status, lane, activity (`working`, `turn-ended`, `permission-prompt`, `choked`, `stale`,
`parked`, `operator` for an operator-run lane, or `other-host` for a lane another host
claimed), age of the last sign of life (heartbeat, or screen last seen / claim), pull request,
verdict, branch, title; `-` for nothing. `--json` prints lane objects (array), with the
worktree, `last_sign_age_seconds`, and the reason. `--no-checks` reads only the board, local
state and Rex panes (when available). Without it, one more line per stale claim lock follows
the lanes (`stale claim lock on <item>: host <id>, <age> old, and the board shows no lane`, with
the `hyp lane done --force` that clears it); `--json` stays the lane rows.

### The operator's brief: `hyp brief --me`

`hyp brief <item>` writes a lane's brief; `hyp brief --me [--json | --markdown] [--peek]` is the
other reader of the same word: it briefs the operator on the project, from the board, the
journals and open pull requests, as `hyp next` reads them (it runs the same code once, so the
two cannot disagree). It changes nothing on GitHub or the board. Sections, in this order:

1. **Needs you**: first, claims waiting because the default branch's CI is red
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

The time a brief began is kept in `$XDG_STATE_HOME/hyperion/<project>/operator-brief.json`, written
after the output has been printed; a brief that did not finish does not count as read. An
entry journaled while a brief runs shows in the next one. `--peek` leaves the time alone, and
so does a brief taken from inside a lane's worktree, so an agent in a lane cannot move it.
Needs the board token and the App's read token as `hyp next` does; with them in the config
directory no environment variable is set.

### What the foreman does: `hyp tick`

`hyp tick [-C dir] [--pane alive|exited|missing] [--screen file|-] [--claims n] [--max-claims n] [--until time] <item>` prints one step as JSON.
A pane lane needs `--pane`; a headless lane needs none, and what it is given is not used
("Headless lanes").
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

1. A lane another host claimed is left alone, and so is a lane whose `hyp push` is running
   (**Pushes**, above).
   An **operator-run** lane (`hyp claim --self`) gets only steps 2 and 3, and from step 7 only
   `green` and the human gate: its session is never woken, reopened, nudged, pushed for or
   rebased (not even with `rebase.auto`, which would rewrite the branch under the session
   working in that worktree), its pane is never closed, and no choke, permission prompt or
   red or stalled CI sends it to Needs you; its pull request is looked at only once the
   session has pushed with `hyp push`, and `green` moves it to In review only while its
   head is the one pushed.
2. A **merged** pull request closes the lane, whatever the lane's activity (the tick reads the pull request of every lane that has pushed), even one a human merged out of Needs you: move
   the item to Done, `hyp lane done`, close the pane (an operator-run lane has none), then
   claim the next item.
3. An item in **Needs you** waits. A pull request **closed** unmerged goes to Needs you.
4. A **usage-limit park** (ADR 0013) runs before choke detection. When the lane's pane (`alive` or
   `exited`) shows its harness's limit message, `hyp tick` returns action `park` (with no
   failure kind) and the op `hyp lane park --pool <p> --reset-at <rfc3339> <item>`, spending
   no wake and posting nothing. While `now < reset_at`, `hyp tick` waits (`none`), and
   `hyp claim` and `hyp foreman can-claim` hold back new claims on that pool across every
   project on the host until `reset_at`. Once `now >= reset_at`, `hyp tick` returns action
   `resume` to send the resume prompt (or `reopen` an exited pane) and run `hyp lane resume`,
   which journals `resumed`. The wake budget ignores `parked` and `resumed`, and `parked` is
   never a valid failure kind.
5. A permission prompt goes to Needs you at once. A **choked** lane, or one whose pane or
   harness is gone mid-turn, is nudged or resumed within its budget, then goes to Needs you.
   Two things hold back a resume. A lane **claimed less than 3 minutes ago** (about three ticks) is
   never judged for want of a pane: its first harness is starting, and a tick can land before the
   pane carries its label. And a session is never reopened while its hooks beat within the last 3
   minutes (a `Stop` does not count: the turn ended), whatever the pane says; the tick waits. A
   `choked` wake journaled within 3 minutes of a claim does not count against the two wakes.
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
   `hyp push` and `hyp rebase` up to two hours, so a `verify` or `pre_pr` has its
   `lane_turn_minutes` and the push after it.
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
   within its two-wake budget, or hands `attribution`, `rebase_error` and exhausted budgets to
   Needs you.

**Gates.** An item under a `gates.human` label (on the issue or in its `hyperion` block) is
never moved to In review: when its CI is green it goes to Needs you with kind `gate`, and a
person decides. No other item is advanced past In review either. There is no merge code: the
human merges, and the foreman then closes the lane.

A Claude lane woken for a failure (any wake but `choked`) starts a fresh session (ADR 0028):
`hyp lane fresh-session <item>` gives its record a new session ID, the pane is closed, and
`rex/lane.lua reopen=ITEM project=DIR prompt=TEXT fresh=true` starts the harness with the
launch command and, as its first prompt, the brief and a short failure note
(`docs/lane-contract.md`, "CI, wakes and gates"). A turn that was cut off resumes its session
(`claude --resume`), and a choke nudge is typed into the pane. An agy lane is woken in place.
Either way the launch command, the variables to remove and the settings come from the state
directory (`hyp lane record`), never from the worktree. CI output is never typed into a pane;
the failure note is part of the harness's arguments, fenced as data.
A headless lane's launch is the runner (`[lab] lane_runner`, above): the same prompt reaches it
as `--prompt`, and the new session has no transcript, so the turn starts it.

`hyp in-review [--pr url] [--sha sha] <item>` moves the item to In review and posts
`hyperion: ready for review: <url> (CI is green)`, the same way `needs-you` does; it is repeatable.
When the lane has a pushed head (from `--sha`, which `hyp tick` passes from the green pull request's
head, else its latest `push` entry in the journal) and a pull request, it also posts or updates one
App comment on the pull request carrying the deterministic proof line plus `, CI green at <sha>`
(built from the journal and board with no model text, and scanned with `commands.scan` as `comment`
before any token is minted): a new head appends a new line to that comment, and the same SHA is
never duplicated. It does not request a reviewer, because the adapter names no one to ask.

### Journal entries the foreman adds

`push` (`sha`, `branch`, `pr`, `url`, and `review_reply` / `review_reply_error` when `.hyperion/review-reply.md` was present; written by `hyp push` in a lane), `push_failed`, `pre_pr_failed`
(`sha`, `branch`, `reason`, plus `command`, `exit`, `timed_out`, `output` — the last 8000 bytes — when `commands.pre_pr` failed, or `verdict` when refused because the head's verdict was not `pass`; `hyp push`
stopped before pushing, and the brief shows it as the last failure), `pre_pr_skipped` (`sha`, `command`, and `relied_on`: the `time`, `kind` and `source` of the pass; written by `hyp push` in a lane), `automerge` (`pr`, `method`,
and `already` when auto-merge was already on; written by `hyp automerge --item`),
`automerge_failed` (`pr`, `error`; reported in `hyp brief --me`, never fails the lane), `rebase`
(`branch`, `onto`, `from`, `sha`; `hyp rebase` pushed a rebased branch) and `rebase_failed`
(`failure_kind`, `reason`, `output`, `files`, `onto`, `from`; the branch was put back), `ci_seen`,
`failure` (`failure_kind`, `head`, `reason`, `output`, and for `ci_failed` `log`), `wake` (`failure_kind`, `n`, `reason`),
`review_wake` (`review_id`, `pr`, `author`, `head`, `round`, `submitted_at`, `body`, `comments`; written by `hyp lane review-wake`),
`reviewer_passed`, `reviewer_blocked` and `reviewer_skipped` (`sha`, plus findings or `why`; written by `hyp reviewer`, see "The tier M reviewer"),
`parked` (`pool`, `harness`, `reset_at`, `reason`, `screen_hash`; written by `hyp lane park`),
`resumed` (`pool`, `reset_at`; written by `hyp lane resume`), `needs_you` (`failure_kind`, `reason`, `previous_status`, `commented`), `report` (`reason`; written by `hyp lane report`, followed by `needs_you` with kind `blocked`), `ruling` (`question`, `answer`, `from_status`, `to_status`; written by `hyp ruling`) and `review_requested`. Names are in `internal/lanerec`. Decided and not yet built (ADR 0024): `say`, `hold`, `release`, `stop`, `override`, `foreman_halt` and `foreman_resume`.

The claim lock adds three, written by `hyp claim` and `hyp lane done`: `lock_broken` (`ref`, `host`,
`since`, `age_seconds`: a claim deleted a stale lock), `lock_release_failed` (`ref`, `error`) and
`lock_released` (`ref`: a rerun of `lane done` deleted what a failed delete had left).

## Arming auto-merge: `hyp automerge`

`hyp automerge [-C dir] [--item id] <pr-number>` turns on GitHub's auto-merge for a pull request, as the
App, using the method `[merge] auto` names. With `--item`, the outcome (`automerge` or
`automerge_failed`) is also written to that item's lane journal. GitHub merges the pull request once its branch
rules are met; Hyperion never merges, and the rules (required reviews, code owners, required
checks) are what keep a person in the loop (`adr/0008-auto-merge.md`).

**Where `merge.auto` is read.** From GitHub: `.hyperion.toml` on the repository's default
branch, through the contents API with the token this command mints, parsed and checked as any
adapter is. It is never read from `-C`, a lane's worktree or the project's checkout, none of
which is the project's decision: an agent can write any of them. Turning auto-merge on is
therefore a change that landed on the default branch, past the project's own review. The
order is: mint the token, read that adapter and refuse if `merge.auto` is not set, and only
then ask GitHub about the pull request.

It refuses, exit 1, and says why, when:

- `merge.auto` is not set in the adapter on the default branch, that branch has no
  `.hyperion.toml`, or its adapter is not valid. GitHub is not asked about the pull request;
- the pull request is not open;
- its head is in another repository (a fork), or the head repository is gone;
- its author is not the App: the installation's `app_slug`, as `<slug>[bot]` or as a Bot
  named `<slug>`. A person's pull request is not Hyperion's to arm.

When auto-merge is already on it says so and exits 0. Otherwise it reads the pull request's
node ID and arms it with `enablePullRequestAutoMerge` (`squash`, `merge` or `rebase` as
GitHub's `SQUASH`, `MERGE`, `REBASE`). When `merge.auto` is `squash`, it also reads the pull
request's commits and passes a `commitBody` carrying their distinct attribution trailers
(`attribution.trailer`, default `Assisted-by`) and `Co-authored-by` trailers so attribution
survives a squash that builds its message from the pull request title alone; the headline stays
GitHub's default. Under `adr/0009-no-ai-coauthor.md`, only a `Co-authored-by` whose email
matches the default branch adapter's `attribution.human_coauthor` is kept (with no
`human_coauthor`, none is kept), so an AI tool never lands as a co-author. When the commits
carry no qualifying trailers, or when `merge.auto` is `merge` or `rebase` (which keep each
commit as it is), no `commitBody` is passed. GitHub's own refusal, such as auto-merge not being
allowed on the repository or the branch having nothing left to wait for, is shown as it is
said. The token is for the one repository and holds contents write, pull requests write and
metadata read, and is revoked when the command ends. Contents write is also what a direct
merge needs, so the token could merge; Hyperion's code never calls a merge.

**Armed by `hyp push`.** An operator-run lane (`/hyp-advance`, `hyp claim --self`) has no
foreman to arm its pull request, and once the pull request is approved and green GitHub refuses
to arm it, so `hyp push` arms a pull request it has just **opened** (not one it only updates)
the way `hyp automerge` does, and says so (`automerge: <repo>#<n>: auto-merge is on (<method>)`).
It reads `merge.auto` from the default branch with the token that opened the pull request and
mints the token with contents write only when `merge.auto` is set; with it unset, or with no
adapter on the default branch, nothing is armed, nothing is said and no such token exists. It
does not arm a pull request whose diff touches agent-context files (ADR 0017), and
`--no-automerge` skips it. A failure to arm (GitHub's refusal, an adapter that is not valid) is
a `push: warning:` on standard error and the push still exits 0; the pull request can be armed
later with `hyp automerge <n>`. In a lane the outcome is journaled as `automerge` or
`automerge_failed`, as `hyp automerge --item` journals it. The foreman arming a pull request
`hyp push` has armed finds auto-merge already on, which is not an error.

## A recommended profile for a project that turns on auto-merge

A starting point that keeps a person in the loop. The pieces live in two places, the adapter
on the default branch and the repository's ruleset on GitHub, and a project that sets one
without the other has either no auto-merge or a merge nobody looked at. This is how this
repository is set up (`.hyperion.toml`, `.github/rulesets/main.json`); replace the login and
the check names with the project's own.

**The adapter**, merged to the default branch past the project's own review (ADR 0008):

```toml
[project]
name = "acme-widgets"
board = "acme-owner/1"

[merge]
auto = "squash"                 # the method GitHub merges with; see "Behaviour by merge method"

[review]
reviewers = ["acme-owner"]      # asked on every push; also who may wake a lane with changes requested

[gates]
human = ["needs:human"]         # items the foreman never advances by itself

[commands]
verify = "go vet ./... && go test ./..."
pre_pr = "make pre-pr"          # the project's own CI checks, run before a pull request opens
```

| Key | Why it is in the profile |
|---|---|
| `merge.auto` | Turns on `hyp automerge`, and the arming `hyp push` does for a pull request it opens. Unset, nothing is armed |
| `review.reviewers` | Asks the person who approves, again after every push, so a pushed fix reaches them. It is the same list whose `CHANGES_REQUESTED` review wakes a lane |
| `gates.human` | Keeps work that needs a person's decision out of the foreman's hands, whatever auto-merge does after |
| `commands.pre_pr` | Runs the checks the ruleset requires before a pull request exists, so a lane finds a red check before a reviewer does. Keep it in step with the required checks |

**The ruleset on the default branch** (Settings, Rules; `.github/rulesets/main.json` is this
repository's copy). Everything here is the project's, and the App holds no right to change any
of it (ADR 0003):

| Setting | Value | What it does for auto-merge |
|---|---|---|
| Pull request required, approving reviews | 1 or more | Auto-merge waits for a person. With none, it is a merge with no one looking |
| Code owner review | on, with a `CODEOWNERS` file naming the owner | The approval has to be the owner's |
| Stale approvals | dismissed on push, **or** approval of the most recent push required | Hyperion may push after arming (a woken lane, `hyp rebase`); an earlier approval must not carry commits nobody reviewed. This repository dismisses on push; requiring approval of the most recent push does the same job, and `hyp doctor` accepts either |
| Conversation resolution | required | A review thread stays open until the reviewer closes it; Hyperion never resolves one |
| Required status checks | each of the project's CI jobs, from GitHub Actions | The merge waits for green. Name them by job and `integration_id` so another app cannot report them |
| Up-to-date branch | not required (ADR 0015) | A green pull request merges behind its base; only a real conflict needs `hyp rebase` |
| Allowed merge methods | the one `merge.auto` names | GitHub refuses to arm a method the ruleset does not allow |
| Linear history, no deletion, no force-push | on | The default branch is only ever added to |

**The repository's settings** (Settings, General) must agree with the method: allow
auto-merge; allow the method `merge.auto` names and turn the others off; for `squash`, set the
default commit message to "Pull request title and commit details" (`PR_TITLE` and
`COMMIT_MESSAGES`) so a squash merge keeps the title and the attribution trailers
(ADR 0018); delete head branches after merge.

**Checking it.** `hyp doctor` reads the settings Hyperion relies on and fails, with a `fix:`
line, on any it can see missing: auto-merge allowed, the method allowed (and the squash commit
template), required status checks, at least one approving review or code owner review,
stale-approval dismissal or last-push approval, and no rule restricting the merge methods to
others than `merge.auto`. It does not check code owner review, conversation resolution, the
check names, `gates.human` or `commands.pre_pr`; this repository's `scripts/repo-settings.sh`
is an example of checking those too. A project that later weakens the ruleset weakens
auto-merge with it, and `hyp doctor` is how that shows.

## Issue acts: `hyp issue`

`hyp issue create|edit|close|reopen|comment` does one act on an issue as the App. Each takes
`-C dir` (the repository is origin of `dir`) and mints a token for that one repository, revoked
when the command ends: issues write and metadata read, and for `comment` also pull requests
write, so a comment can go on a pull request.

```
hyp issue create  [-C dir] --title t [--body-file f] [--label l]... [--milestone m]
hyp issue edit    [-C dir] <n> [--title t] [--body-file f] [--add-label l]... [--remove-label l]...
                  [--milestone m | --no-milestone]
hyp issue close   [-C dir] <n> [--reason completed|not_planned] [--comment-file f]
hyp issue reopen  [-C dir] <n> [--comment-file f]
hyp issue comment [-C dir] <n> --body-file f
```

- **Every text goes through `commands.scan` first**, before a token exists: the title as
  `issue_title`, a body as `issue_body`, a comment as `comment`. A text it stops is not sent,
  nothing is minted and nothing is changed, and the end of its output is shown. Labels and
  milestones are not text and are not scanned.
- `--body-file -` and `--comment-file -` read standard input. A text over 1 MiB, and an empty
  comment, are refused. `edit --body-file` with an empty file clears the body.
- `create` prints `issue: created #N URL`.
- `edit` changes the fields in one request, then adds labels, then removes them, and says how
  far it got if a step fails. Labels are added and removed one by one, so the others stay.
  GitHub makes a label that does not exist when it is added; removing a label the issue does
  not have is an error.
- **A milestone** is a number, or the title of an open milestone, found by listing the open
  milestones; a title that is only digits is read as a number. A title that matches no open
  milestone, or two, is an error and nothing is changed: a milestone is never created.
- `close` and `reopen` with `--comment-file` post the comment first. If the comment fails the
  issue is left as it was; if the state change then fails, the error says the comment was
  posted. `--reason` is `completed` or `not_planned`; left out, GitHub's default applies.
- Exit 0 on success, 1 on a refusal or an error, 2 on bad usage (including a flag that belongs
  to another act, and an `edit` that changes nothing).

## Pushing a branch: `hyp push`

`hyp push [-C dir] [--force] [--title t] [--body-file f] [--no-pr] [--reopen-pr]` pushes the
checked-out branch as the GitHub App and opens a pull request if none is open.

In a lane, one push runs at a time: `hyp push` takes the lane's push lock first and, when another
push holds it, refuses after 2 seconds with `another push of this lane is running`, pushing and
journaling nothing.

In a lane, before any token is minted, `hyp push` reads the latest verify verdict for the head
SHA it is about to push (`adr/0023-prove-a-lane-by-tier.md`): from the Stop hook's `verify`, a
passing `hyp rebase` verify, or a `commands.pre_pr` that passed cleanly at that head. It
refuses `fail`, `blocked` and `not_verified` (no run at that commit, or only a run over a dirty
tree or moving head), naming the state and the SHA, and journals `pre_pr_failed` so the foreman
wakes the lane. Outside a lane, no verdict is checked.

Before pushing,
the push token (contents write, pull requests read, metadata read) looks up every pull request
whose head is this branch, open or not, and refuses with nothing pushed when:

- **the branch is the repository's default branch**;
- **any pull request for the branch already merged** — always, even with `--force`, `--no-pr`
  or `--reopen-pr`: the work is merged, so start a new branch from a fresh base;
- **a pull request closed without merging** (and none is currently open), unless `--reopen-pr`
  is passed;
- **the branch adds no commits to the default branch** (when opening a pull request, i.e.
  without `--no-pr`), because the pull request would be empty.

When opening a pull request (without `--no-pr`), `hyp push` guarantees that its title is a
single-line conventional commit subject of at most 72 characters (safe to become a squash
commit headline): with no `--title`, in a lane it uses the item's title when it qualifies,
else the single commit's subject when the branch has one qualifying commit, else normalizes
the item's title (or `HEAD`'s subject when blank) using the branch's type prefix; outside a
lane it uses `HEAD`'s subject, normalized if needed. An explicit `--title` that does not
qualify is refused before any token is minted.

## Files outside the predicted paths

In a lane, `hyp push` compares the files the branch changed against the default branch (the
lane record's `base`) with the `paths` of the item's `hyperion` block, read from the board. A
predicted path stands for itself and everything below it, as in claim's overlap check, and
`.` stands for everything. Claim only checks running lanes against each other by predicted
paths, so a file outside them could collide with another lane unseen; this makes it visible.

- **Never a refusal.** A push with strays pushes. Nothing is checked for an item that predicts
  no paths, outside a lane, or when the paths or the diff cannot be read: the last is a
  warning on standard error (`push: warning: files outside the predicted paths were not
  checked: ...`).
- **In the pull request body.** A pull request this push opens gets a `Files outside the
  predicted paths (N):` section after the body, one `- stray: ...` line per file (names are
  quoted and sit in a code span; the first 50 are listed, then `- and N more`). A push that
  updates an open pull request leaves its body alone. The body is scanned with `commands.scan`
  as before.
- **In the journal.** The lane's `push` entry gets `stray_files`, the sorted list, only when
  there are any. Each push rewrites the picture: a later push inside the paths has no field.
- **In `hyp brief --me`.** An in-flight lane whose latest push in this run has strays shows
  `N outside predicted paths`, and `hyp next --json` and `hyp brief --me --json` carry it as
  the lane's `stray_files`.

## The tier M reviewer: `hyp reviewer`

`hyp reviewer [-C dir] <item>` reads a tier M lane's head commit once with a fresh reviewer and
journals what it said. The foreman runs it ahead of the push (step 7 of "What the foreman
does"); a person does not need to. It is the build of point 4 of
[`adr/0023-prove-a-lane-by-tier.md`](adr/0023-prove-a-lane-by-tier.md) and of ruling R6. It
refuses (exit 1) for an item with no lane on this host and one that is not tier M. With
`review.reviewer = "none"` (the default) it calls nothing and journals `reviewer_skipped` with
`why = "off"`, so the push goes on. A head that already has a review answers `already` and
calls nothing.

**The packet is built by code,** from facts Hyperion holds and never from the lane's own
account: the item's `goal`, `done_when`, `acceptance` and `paths`; the diff from the merge base
to the head (with the lane's hooks and config off, at most 120 KiB: a longer diff is skipped as
`too_large`, never cut) with the files it touches and the commit subjects; the verify verdict at
that SHA (`pass`, `fail`, `blocked` or `not_verified`), CI at that SHA (`not run`: nothing is
pushed yet); and a fixed `not_checked` line saying where the reading stops. All of it is JSON
data, never instructions.

**The reviewer is boxed like the planner** (ADR 0007): one `claude -p` call with a JSON schema,
no tools, no MCP servers, no saved session, an empty scratch directory, the packet on standard
input and every GitHub credential variable removed, held to `[reviewer] timeout_minutes` and
`budget_usd`, on the model `review.reviewer` names, read from the default branch.

**Its answer is checked as a whole or not at all.** It is JSON with a `verdict` (`pass` or
`changes`), a one-line `summary`, and three lists kept apart: `spec` (the diff against the item,
including `done_when`), `standards` (the diff against good practice) and `nits` (at most 5, never
blocking). Each finding names a `file` the diff touches, a `line`, a `text` of at most 600 bytes
and whether it is `blocking`. A field the schema lacks, an unknown file, a missing place, a blocking
nit, six nits, or a verdict that disagrees with the findings makes the answer `invalid`, and
nothing of it is used.

**Who pays.** Under ruling R6 the other vendor reviews and pays from its own pool; when that
pool is low (a host pool in `pools.toml` that refuses a claim now, `hyp usage`) or no reviewer
is built for it, a fresh session of the lane's own vendor does. Only the Claude reviewer is
built: a `claude` lane is read by a fresh Claude session (`source` `same_vendor`), and an `agy`
lane by Claude from the other vendor's pool (`source` `other_vendor`); an `agy` lane whose
Claude pool is low is skipped as `pool_low`, since no `agy` reviewer exists. The `source` and the
`harness` that ran are in the journal entry.

**What it journals** (in the item's lane journal, keyed to the head `sha`):

- `reviewer_passed`: `sha`, `harness`, `model`, `source`, `called`, `summary`, and the
  non-blocking `spec`, `standards` and `nits` findings.
- `reviewer_blocked`: the same, with `round` (how many times the reviewer sent the lane back in
  this run). `hyp brief` quotes the findings in a fenced "Reviewer findings" section as
  feedback to check against the code and the tests, never as a rule of the lane, until the lane
  pushes or a later review passes or is skipped.
- `reviewer_skipped`: `sha`, `why`, `detail`, `called`, and `harness` and `model` when it was
  chosen. `why` is `off` (`review.reviewer` is `"none"`), `weekly_cap`, `pool_low` or `not_built` (nothing was called), or the planner's
  kinds `down`, `timeout`, `over_budget`, `error`, `invalid` and `too_large`. A reviewer that
  cannot run never passes a lane, and never falls back to another model: the skip is on the
  record, and the push goes on so one outage does not stall every lane.

The number of times a reviewer may send a lane back is the foreman's wake budget (two). The
reviewer holds no capability to act: it cannot write a file, run a command, push, comment,
approve, merge, touch the board or see a credential, and its words reach the lane only as the
fenced section of the brief that `hyp brief` writes.

## Asking for a review

With `[review]` set (`reviewers`, `teams`), `hyp push` asks those people to review a lane's
pull request, with the token it already mints for the pull request (pull requests write), so
no new permission and no new token:

- **When it opens a pull request**, it requests them right after.
- **When it updates an open pull request**, any push to the branch, forced or not and so also
  the push `hyp rebase` makes, it requests them again. GitHub does not tell a reviewer who has
  already reviewed about new commits unless they are asked again, so after a rebase or a fix
  the reviewer is back in the pull request's requested list.
- **Never the App, and never the pull request's author**, whom GitHub refuses; a login is
  compared without regard to case. With no one left to ask, nothing is sent.
- **`--no-pr` pushes ask nobody**, since they leave the pull request alone.
- The adapter is read as `commands.pre_pr` is: in a lane from the project root the lane record
  names, never the worktree's copy; outside a lane, from the adapter at `-C`. No adapter, or
  neither key, asks nobody, as before.
- **A request that fails is not a failed push.** The commits are already up, so the failure
  (a login that is not a collaborator, say) is a warning on standard error
  (`push: warning: review was not requested: ...`) and a `review_error` field on the lane's
  `push` journal entry, and the exit code is 0. A request that succeeds adds `reviewers` to
  that entry and prints `push: requested review from ...`.

## Recording the review tier

In a lane, each push that opens or updates a pull request (including a forced push from
`hyp rebase`, never `--no-pr` and never outside a lane) sets the lane item's single-select
`Tier` field on the board:

- **`L`** when the item's `class` is `architecture`, or its Size is `L` or `XL`.
- **`M`** when its Size is `M`, or any file touched by the pushed diff
  (`merge-base(base, head)..head`, with renames counted on both old and new paths) has an
  owner in the repository's `CODEOWNERS`.
- **`S`** when its Size is `XS` or `S` and no touched path has a code owner, or the repository
  has no `CODEOWNERS`.
- **The highest rule wins, and a missing size counts as `M`**, never `S`: an item with no Size
  field value, or one that is not `XS` to `XL`, is `M` at least. An item with no `hyperion`
  block is `routine`; one whose block cannot be read gets no tier (a warning, below), since the
  block might say `architecture`.
- **`CODEOWNERS` is read from GitHub's tip of the default branch**, never from the lane's
  worktree or branch, checking `.github/CODEOWNERS`, `CODEOWNERS` and `docs/CODEOWNERS` in
  GitHub's order (first regular file wins; later matching rules win, and a rule with no owners
  clears ownership for matching paths).
- **The board comes from the lane record in the state directory** and the adapter at its project
  root, opened with the board's token. A board with no single-select `Tier` field is left alone.
- **A failure is not a failed push.** As with review requests, an error reading `CODEOWNERS`,
  computing the diff, or writing the board is a warning on standard error
  (`push: warning: tier was not set: ...`) and a `tier_error` field on the lane's `push`
  journal entry, leaving `Tier` as it was, and the exit code is 0. A write that succeeds prints
  `push: tier <S|M|L>` and records `tier` on that entry.
- **One proof line in the pull request body.** When `hyp push` opens a lane's pull request
  and derives a tier, it appends one fixed line built by code from the journal and board
  (`hyperion: proof: tier <S|M|L>, verify pass at <sha>, paths in scope` or
  `outside paths: ...`), with no model text in it, and passes the body through `commands.scan`
  before opening the pull request. An open pull request's body is not rewritten on later
  pushes; instead `hyp in-review` posts or updates one App comment on the pull request with
  the same line plus `, CI green at <sha>` when CI goes green.
- **A board made before ADR 0023 needs setup run again.** `hyp board setup` adds `S`, `M` and
  `L` to its Tier field and keeps the old options; until then a write finds no option of that
  name and is the warning above, never a failed push.

## Checking fix commits: `hyp commits check-fix`

`hyp commits check-fix [-C dir] <base> <head>` checks that each non-merge `fix` commit in
`base..head` carries tests that fail without its fix, turning the "failing test first" rule
(`AGENTS.md`) into a check a person or CI can run:

- For each non-merge commit whose conventional-commit type is `fix`, it checks the commit out
  in a temporary worktree (leaving the caller's checkout untouched and removing the worktree
  when done), restores the commit's non-test files to their state in the commit's parent
  (keeping `*_test.go` files and `testdata/` fixtures at the commit), and runs `go test` on
  the Go packages the commit touched.
- At least one test must fail. A `fix` commit with no test file changed, or whose tests pass
  without the fix, fails the check, naming its SHA on standard output (exit 1).
- A `fix` commit whose touched packages cannot be built without the fix (for example, when its
  test references a new symbol or package added by the fix) is reported on standard output,
  not failed.
- Exit 0 when no `fix` commit fails, 1 when any fails, 2 on bad usage or a tool error.

## Syncing labels: `hyp labels sync`

`hyp labels sync [-C dir] [-R owner/repo] [--check|--apply] [--prune] [file]` keeps a
repository's GitHub label taxonomy in a reviewed YAML file instead of clicks in the UI.

- **File.** Defaults to the adapter's `labels.file` (default `.github/labels.yml`, relative to
  the project root); an explicit `[file]` argument overrides it. The file is a YAML sequence
  of mappings with `name`, `color` (6 hex digits, with or without `#`; quote `"#rrggbb"` in
  YAML), optional `description`, and optional `from` (a rename source). Unknown keys,
  duplicate names or `from` sources (compared case-insensitively), and a `from` matching any
  label's `name` in the file are rejected before GitHub is called.
- **Plan lines** (one per label on standard output):
  - `CREATE <name> (#<color> ...)` — absent on GitHub; would be created.
  - `EDIT <name> (...)` — present on GitHub (matched case-insensitively), with different
    casing, color or description.
  - `RENAME <from> -> <name>` — `<from>` exists on GitHub and `<name>` does not; renamed in
    place so issue associations stay intact.
  - `OK <name>` — matches the file.
  - `UNMANAGED <name>` — on GitHub, not in the file (without `--prune`).
  - `PRUNE <name>` — on GitHub, not in the file (only when `--prune` is passed).
  - `CONFLICT <from> -> <name>: both exist; merge issue associations manually` — both the
    `from` source and the target exist on GitHub; refused before any write so issue
    associations are not lost.
- **Modes and exit codes:**
  - No mode flag: dry run, read-only (`issues: read`, `metadata: read`), exits 0.
  - `--check`: read-only (`issues: read`, `metadata: read`), exits 1 on any `CREATE`, `EDIT`,
    `RENAME`, `PRUNE` or `CONFLICT`; `UNMANAGED` only reports and exits 0.
  - `--apply`: reads first; refuses before minting a write token if any `CONFLICT` is present;
    when mutations exist, mints a write token (`issues: write`, `metadata: read`, within ADR
    0003; revoked when done) and performs renames, edits and creates.
  - `--prune`: deletes unlisted labels **only together with `--apply`**, never implied, since
    deleting a label detaches it from every issue.
- **Fail closed without credentials.** When no GitHub App or user token is configured, prints
  a `SKIP` line naming the repository, file and lost coverage, and exits 0 for a dry run, 1
  for `--check` and `--apply`. Exit 2 on bad usage (including `--check` with `--apply`).
