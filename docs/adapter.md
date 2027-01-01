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

### A starter file

`hyp init [-C dir]` writes a starter file at the repository root, the main checkout's from a
linked worktree. It never overwrites: with something already at that path, or outside a git
repository, it writes nothing and exits 1. On a terminal, bare `hyp` in a git repository with
no adapter offers the same; only `y` writes it, and nothing is started.

The file passes `hyp adapter check` as written, so fill these in before using it, in this order:

1. `project.board`: the starter names `fill-in-the-owner/1`. Hyperion does not create the
   board or the GitHub App here.
2. `commands.verify`: the starter's command always fails.
3. `project.base`: if lanes do not start from `origin/main`.

### The host overlay

A host may choose who runs a lane and where without a commit, in a file of its own:
`<project>.toml`, named by `project.name` (ADR 0019).

**Where hyp's files are** (ADR 0037). A setting or credential (this file, `pools.toml`,
`app-id`, `app.pem`, `board-token`, `claude-oauth-token`) is read from the home, `~/.hyperion`
or `HYPERION_HOME`, when it is there, else from `$XDG_CONFIG_HOME/hyperion` (default
`~/.config/hyperion`). State is one directory as a whole: the home's `state/` when there is
one; else `$XDG_STATE_HOME/hyperion` (default `~/.local/state/hyperion`) when that exists or
there is no home; else the home's `state/`. A setting in neither place is written to the home
once the home has its state. Where a path below names the home, the same order applies.
A new lane's private Claude Code config directory is in the home's `lanes/` once there is a
home. hyp moves nothing by itself; `hyp home move` does (`docs/host-identity.md`).

The overlay is read after `.hyperion.toml`, by `hyp` commands that load the
project's adapter, and from there only: never from the checkout or a lane's worktree, which an
agent can write. A missing file changes nothing.

It takes a closed list of host keys, and nothing else:

| Key | Type | Meaning |
|---|---|---|
| `[host] name` | string | A label for this host: letters, digits, `.`, `_`, `-`, at most 40 |
| `[host] lanes` | integer | This host's lane width, 1 to `project.max_lanes`. It sits below `--max-lanes` and `HYPERION_MAX_LANES` and above the ceiling, so `hyp claim`, `hyp status` and `hyp foreman can-claim` use it as the width |
| `[host] worktree` | string | This host's worktree path, in the form of `project.worktree` (`{slug}` is required; `{type}` is allowed). It replaces `project.worktree` here |
| `[host] verify_slots` | integer | How many full checks (verify, `pre_pr`) may run at once on this host, 1 to 16. Unset means no limit. See "Verify slots" below |
| `[host] sandbox` | string | `"bubblewrap"`, the only value: this host sandboxes its lanes. See "The sandbox" below |
| `[host] sandbox_read_only` | list of paths | Absolute paths a sandbox shows read only, over the system directories. One that holds a secret is refused |
| `[host] lane_processes` | integer | How many processes and threads one turn, verify or `pre_pr` of a lane may use, 64 to 1048576. Default 4096. See "Lane limits" below |
| `[host] lane_memory_mb` | integer | How much memory, in MiB, one of the same may use, 256 to 4194304. Default 8192, or half the host's memory if that is less |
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

#### The sandbox

`[host] sandbox = "bubblewrap"` opts a host in to ADR 0038. `hyp claim` then gives a launched
lane a clone in place of a worktree (`docs/lanes.md`, "A sandboxed lane's directory"). Each
turn, and each run of the lane's `commands.verify`, `commands.pre_pr` and `commands.cleanup`,
runs inside bubblewrap ("A sandboxed turn" there, which says what each sees). `hyp doctor` runs a trial, `ok` with bwrap's version or `FAIL` with the reason and a
fix. Without the key doctor prints an `info` line that lanes are not sandboxed.

A sandbox reads `/usr`, `/bin`, `/sbin`, `/lib*`, `/etc`, `/opt` and `/nix/store` (those the
host has), and the file `/etc/resolv.conf` links to under `/run`. A toolchain elsewhere, such
as one in the home directory, is named in the overlay's `[host]` table:
`sandbox_read_only = ["/home/dev/sdk"]`.

A path is refused when it, or what it links to, holds or is inside: Hyperion's home and old
config and state directories, the App key, cached tokens, SSH keys and agent socket, the `gh`
config, git credentials, the keyring, the Docker login and socket, the user's Claude login,
the deny list (`HYPERION_DENY`, "The deny list" below),
`/run`, `/proc` or `/dev`. So are `/`, the home directory and `/tmp` themselves, and anything
above them. A refused path stops the command, like any other overlay error. A secret kept
anywhere else is not known to `hyp`: do not name a directory that holds one.

Nor may a path show work that is not the lane's own. One that, itself or through a symlink, is,
holds or is inside the project's main checkout or another lane's directory (of any project on
this host) is refused, and so is one that is or holds the folder the worktree template puts
lanes in, such as the folder all projects are in. `hyp claim`, each turn and command, and
`hyp doctor` (a `FAIL`) check this and name the path and the reason. A command that names
`{root}` still sees the main checkout read only.

Every sandbox has `HYPERION_SANDBOX=bubblewrap` in its environment, so that a command which
needs something a sandbox never shows can leave it to the host.

#### Lane limits

Every turn, verify and `pre_pr` of a lane runs under `lane_processes` and `lane_memory_mb`,
sandboxed or not, so that one which runs away ends itself and not the host (ADR 0042). A host
that sets neither has the defaults; there is no way to turn the limits off, only to raise them.
The same holds for `commands.cleanup` and `hyp rebase`'s verify. `docs/lanes.md`, "Resource
limits", says what is counted and what happens at a limit.

#### The deny list

A host may keep words that must never be pushed, one per line (`#` for comments), matched as
plain text whatever the case. It is `HYPERION_DENY` (an absolute path), else `deny.txt` in
Hyperion's home, else in the old config directory. The list is the host's, and a project asks
for it with `[push] deny_list = true`. The list may name other projects, so one that does not
ask is pushed without it being read.

The key is read from the adapter on GitHub's default branch, never from the lane or a local
checkout, so a lane cannot turn it off; it takes effect once it is merged. No adapter there
means off. An adapter there that is not valid TOML, or gives the key something other than
`true` or `false`, refuses the push.

For a project that asks, `hyp push` (and the push of `hyp rebase`) checks it on the host, outside any sandbox, before
anything is pushed: the branch name; each commit the branch holds over GitHub's default branch,
read from GitHub and not from the lane's refs (its message, author, committer and other
headers, the names of the files it adds and the lines it adds, binary files too); and the pull
request's title, body and review reply. No file, hook or config of the lane is run or believed.
A hit refuses the push and says where it is, never which word. A list that is missing, cannot
be read or holds no word refuses the push too. `hyp doctor` says whether the list applies to
the project and, when it does, whether it can be read.

A project's own check of the same list cannot see it in a sandbox. It can read
`HYPERION_SANDBOX` and leave that step to `hyp push`, as this repository's `scripts/scrub.sh`
does.

#### Verify slots

With `[host] verify_slots = n`, each full check takes one of `n` slots before it runs, and
waits when all are taken: `commands.verify` in `hyp hook verify` and in `hyp rebase`, and
`commands.pre_pr` in `hyp push`. The slots are locks in the state directory,
so every project on the host shares them; a project takes one of the first `n`, so set the
same number in each project's overlay. A project that leaves the key out neither waits nor
takes a slot. The lock is the kernel's: a slot is free again when its holder ends or is killed.
It holds on Unix only.

- The command's own time limit (`deadlines.lane_turn_minutes`) starts once it has a slot.
- Each wait lasts at most `lane_turn_minutes`. Past that the command has not run, which is not
  a failed check.
- A `pre_pr` that `hyp push` skips takes no slot. `hyp rebase` takes its slot before it
  changes the branch, gives it back once verify ends, and its push's `pre_pr` takes its own.
- `hyp push` and `hyp rebase` journal the wait as `slot_wait_seconds` on `verify_passed`,
  `pre_pr_failed` or `rebase_failed`. A wait that runs out is a `push_failed` entry whose
  reason says the command did not run; the foreman counts it as a failed push, so the second
  one since the last push goes to the operator. One stopped while it waits journals nothing.

For the Stop hook's verify:

- **Waiting does count toward `deadlines.lane_turn_minutes` for the turn as a whole**
  (`docs/lanes.md`, "The time limit"): a headless turn that spends long waiting has that much
  less left, and is stopped at the limit even while it waits.
- A verify waits at most `lane_turn_minutes`. Past that it does not run, and the turn ends as
  failed, without using a verify try.
- The wait, in seconds, is `slot_wait_seconds` on the verify's journal entry
  (`verify_passed`, `verify_failed`, or that `failure`). A hook killed while it waits
  journals nothing.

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

[push]
deny_list = false                        # check the host's deny list on every push, read from the default branch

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
lane_runner = "headless"                 # how a lane runs; "headless" is the only value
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
| `name` | string | the directory holding the file | Names the project in the journal (`~/.hyperion/state/<name>/`) and in output. Letters, digits, `.`, `_`, `-`; at most 100. Set it if the file is read in a linked worktree, whose directory name differs |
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
| `lane_allow` | `[]` | Command prefixes a headless lane may run beyond its own (below). An operator-run lane is not changed by it |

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

Nor does an entry bound the arguments of a runner that takes several targets in one call (`make`,
`just`): `make test` also allows `make test deploy`, which runs `deploy` as well as `test`. A
deny on `make deploy` does not stop it, since that command does not start with `make deploy`.
Allow such a runner only when a lane may run any of its targets.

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

On a host that sandboxes its lanes ("The sandbox", above), `verify`, `pre_pr` and `cleanup` get
an allow list in place of all this: `CI` and the project's own variables are not passed on, and
`HOME` is empty. `commands.scan` runs outside the sandbox and is as described above.

**What `commands.scan` covers.** Each place Hyperion sends text it did not generate itself
runs the filter first, before the text leaves:

| Text | Kind | Where |
|---|---|---|
| a pull request's title and body, and any `.hyperion/review-reply.md` | `pr_title`, `pr_body`, `comment` | `hyp push`, when it may open or update a pull request |
| a comment, including the line `needs-you` and `in-review` post | `comment` | `hyp needs-you`, `hyp in-review`, `hyp issue comment`, `close` and `reopen` with `--comment-file` |
| an issue's title and body | `issue_title`, `issue_body` | `hyp issue create` and `edit` |
| a draft's title and body | `issue_title`, `issue_body` | `hyp board add` (on the board), `hyp board convert` and the `hyp claim` that turns a draft into an issue (the draft's text as it stands on the board) |
| the title and whole body of each item a change set adds or rewrites | `issue_title`, `issue_body` | `hyp board edit`, `split`, `block`, `unblock` and `apply`, all before the first write, and in a dry run too |
| a follow-up that becomes a draft | `issue_title`, `issue_body` | `hyp follow-ups add`, before the first write |
| a ruling question or answer and the updated item body | `issue_body` | `hyp needs-you --kind ruling` and `hyp ruling`, before any write |

It does not cover what Hyperion writes from fixed words and values it has checked, or what is
not text a person reads: the block `hyp plan` writes into an item's body (its type, paths that
exist at the base, and item IDs; the rest of the body is the item's own text, sent back
unchanged), the board's status, lane, size, tier and order, the fields and options `hyp board setup`
creates, labels and milestones in `hyp issue`, the name of a pushed branch, and the commit
messages and files a push carries (git objects; `commands.pre_pr`, the project's CI and the
host's deny list, "The deny list" above, are the check there).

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
`model=auto` (`hyp claim --model auto`, `HYPERION_MODEL=auto`, or `hyp foreman run --model auto`)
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
| `squash` | `hyp push` gives the pull request a conventional subject of at most 256 characters (the item's title when it qualifies, else the single commit's subject, else normalized); `hyp automerge` passes the distinct attribution trailers as the squash commit body (`squashBody`), leaving the headline as GitHub's default (the pull request title) | Checks non-merge commits in `base..head`; with `--pr-title`, also checks the pull request title as a conventional commit subject of at most 256 characters | Checks `allow_auto_merge`, `allow_squash_merge`, base rules, and that the repository's default squash commit uses `PR_TITLE` and `COMMIT_MESSAGES` ("Pull request title and commit details") so a manual squash merge keeps the title and trailers |
| `rebase` | `hyp push` gives the pull request a conventional subject of at most 256 characters; `hyp automerge` arms rebase with no custom commit body (each commit lands verbatim) | Checks non-merge commits in `base..head` as before (`--pr-title` is ignored unless `--merge-method squash` is passed) | Checks `allow_auto_merge`, `allow_rebase_merge` and base rules; squash commit template settings are not checked |
| `merge` | `hyp push` gives the pull request a conventional subject of at most 256 characters; `hyp automerge` arms merge commits with no custom commit body (each non-merge commit lands verbatim) | Checks non-merge commits in `base..head` as before (`--pr-title` is ignored unless `--merge-method squash` is passed) | Checks `allow_auto_merge`, `allow_merge_commit` and base rules; squash commit template settings are not checked |

When `merge.auto` is unset and no `--merge-method` flag is given, passing `--pr-title` to
`hyp attribution check` still checks the pull request title as a conventional commit subject.

### `[rebase]`

Whether the foreman (`hyp tick`) may call `hyp rebase` on an open, green pull request that is
behind the default branch. It does not govern a pull request that conflicts: the foreman runs
`hyp rebase` for that one with or without this setting, since it is what fetches the base for
the lane ([`foreman.md`](foreman.md)).

| Key | Type | Default | Meaning |
|---|---|---|---|
| `auto` | boolean | `false` | Let the foreman call `hyp rebase` when a pull request is out of date with the default branch. Off by default |

`hyp rebase` runs `commands.verify` (the lane's code) as the user that holds the App key, with
credentials removed from its environment but the key file readable (the same holds for
`commands.cleanup`). A host that sandboxes its lanes runs both in a sandbox ("The sandbox",
above). Because other hosts do not ([`adr/0003-agent-credentials.md`](adr/0003-agent-credentials.md)),
the owner opts in here from the project's main checkout; the worktree's copy is never read.
A conflicting branch is the exception: if git rebases it cleanly although GitHub reported a
conflict, `commands.verify` runs with `auto` off too.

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

Switches for what is still changing.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `lane_runner` | `"headless"` | `"headless"` | How a lane runs: each turn as `claude -p` (below). `"pane"`, a terminal UI in a multiplexer pane, was removed (`docs/adr/0035-remove-rex-now.md`) and is refused: take the key out or set `"headless"`. A harness with no headless mode is worked with `hyp claim --self` |
| `conversation` | boolean | `false` | Whether the `/hyp` skill offers the operator intercepts (`docs/adr/0024-operator-intercepts.md`), and whether the operator's conversation may run ("The conversation", below). Off, `/hyp` only routes and no conversation starts |

Like the other policy-free keys the table is read from the adapter at the project's main
checkout, never a lane's worktree, and it is not a host overlay key. A `hyp` older than a key
rejects the adapter that sets it, so rebuild `hyp` before merging one.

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
  reading hyp's home, its old config and state directories and the App key; it allows the commands below.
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

## Where the rest is

These sections moved out of this file. A reference to one of them "in `docs/adapter.md`" means the
section in the file named here.

| Section | File |
|---|---|
| What the board and the item's text must hold | [`board.md`](board.md#what-the-board-and-the-items-text-must-hold) |
| The board's fields | [`board.md`](board.md#the-boards-fields) |
| Archiving Done items | [`board.md`](board.md#archiving-done-items) |
| Setting a board up | [`board.md`](board.md#setting-a-board-up) |
| Shaping the board: `hyp board edit`, `split`, `block`, `unblock`, `apply` | [`board.md`](board.md#shaping-the-board-hyp-board-edit-split-block-unblock-apply) |
| The item's `hyperion` block | [`board.md`](board.md#the-items-hyperion-block) |
| Claim order | [`board.md`](board.md#claim-order) |
| Planning: `hyp plan` | [`board.md`](board.md#planning-hyp-plan) |
| Claiming a lane | [`lanes.md`](lanes.md#claiming-a-lane) |
| Operator-run lanes: `hyp claim --self` | [`lanes.md`](lanes.md#operator-run-lanes-hyp-claim---self) |
| The lane's files | [`lanes.md`](lanes.md#the-lanes-files) |
| Lane hooks | [`lanes.md`](lanes.md#lane-hooks) |
| What a lane inherits | [`lanes.md`](lanes.md#what-a-lane-inherits) |
| Finishing a lane | [`lanes.md`](lanes.md#finishing-a-lane) |
| Headless lanes | [`lanes.md`](lanes.md#headless-lanes) |
| The foreman | [`foreman.md`](foreman.md#the-foreman) |
| Operator intercepts | [`foreman.md`](foreman.md#operator-intercepts) |
| Quota split: `hyp stats` | [`foreman.md`](foreman.md#quota-split-hyp-stats) |
| Cost by model: `hyp stats` | [`foreman.md`](foreman.md#cost-by-model-hyp-stats) |
| Comparing runners: `hyp stats` | [`foreman.md`](foreman.md#comparing-runners-hyp-stats) |
| Looking at CI: `hyp watch <pr>` | [`foreman.md`](foreman.md#looking-at-ci-hyp-watch-pr) |
| Retries: `hyp wake-decision <item> <kind>` | [`foreman.md`](foreman.md#retries-hyp-wake-decision-item-kind) |
| Needs you: `hyp needs-you --kind k --reason r <item>` | [`foreman.md`](foreman.md#needs-you-hyp-needs-you---kind-k---reason-r-item) |
| Recording a ruling: `hyp ruling <item> --answer <text>` | [`foreman.md`](foreman.md#recording-a-ruling-hyp-ruling-item---answer-text) |
| Telling a stalled lane from a working one: `hyp choke <item>` | [`foreman.md`](foreman.md#telling-a-stalled-lane-from-a-working-one-hyp-choke-item) |
| The lanes: `hyp status` | [`foreman.md`](foreman.md#the-lanes-hyp-status) |
| The operator's brief: `hyp brief --me` | [`foreman.md`](foreman.md#the-operators-brief-hyp-brief---me) |
| What the foreman does: `hyp tick` | [`foreman.md`](foreman.md#what-the-foreman-does-hyp-tick) |
| Journal entries the foreman adds | [`foreman.md`](foreman.md#journal-entries-the-foreman-adds) |
| Host identity: `hyp credential`, `hyp token`, `hyp doctor` | [`github.md`](github.md#host-identity-hyp-credential-hyp-token-hyp-doctor) |
| Bringing a branch up to date: `hyp rebase` | [`github.md`](github.md#bringing-a-branch-up-to-date-hyp-rebase) |
| Reading GitHub without a login: `hyp gh` | [`github.md`](github.md#reading-github-without-a-login-hyp-gh) |
| Arming auto-merge: `hyp automerge` | [`github.md`](github.md#arming-auto-merge-hyp-automerge) |
| A recommended profile for a project that turns on auto-merge | [`github.md`](github.md#a-recommended-profile-for-a-project-that-turns-on-auto-merge) |
| Issue acts: `hyp issue` | [`github.md`](github.md#issue-acts-hyp-issue) |
| Pushing a branch: `hyp push` | [`github.md`](github.md#pushing-a-branch-hyp-push) |
| Files outside the predicted paths | [`github.md`](github.md#files-outside-the-predicted-paths) |
| The tier M reviewer: `hyp reviewer` | [`github.md`](github.md#the-tier-m-reviewer-hyp-reviewer) |
| Asking for a review | [`github.md`](github.md#asking-for-a-review) |
| Recording the review tier | [`github.md`](github.md#recording-the-review-tier) |
| Checking fix commits: `hyp commits check-fix` | [`github.md`](github.md#checking-fix-commits-hyp-commits-check-fix) |
| Syncing labels: `hyp labels sync` | [`github.md`](github.md#syncing-labels-hyp-labels-sync) |
