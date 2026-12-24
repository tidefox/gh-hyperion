# Hyperion on GitHub

Pushing, reviews, auto-merge and the other acts and reads on GitHub.

This is part of the reference that starts at [`adapter.md`](adapter.md). A section named here
and not found in this file is in the index there.

## Access and branches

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
any fails. With a valid adapter it also runs the check a claim runs on the agent-context files
([ADR 0017](adr/0017-agent-context-trust.md)): a `FAIL` names the file and commit a claim would
refuse and lists the steps that make it trusted, and a check that cannot finish says unknown. It
reads the claim's verdict cache and does not write it. With a valid adapter it goes on to the settings Hyperion relies on and that otherwise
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

### Bringing a branch up to date: `hyp rebase`

Pull requests merge by rebase only, so once one lands, every other open branch is "out of
date with the base branch" without a conflict, and someone has to rebase it. `hyp rebase
[-C dir] [--json]` is that act, run by Hyperion in a lane's worktree and never by the lane.
When the project opts in (`[rebase] auto = true`), `hyp tick` schedules it for an open, green
pull request (including one waiting for review) that is behind the default branch, and
the foreman carries out the op (ADR 0006). For a pull request that conflicts it is scheduled
with or without that setting, as `hyp rebase --for-conflict`, which also journals
`rebase_started` ([`foreman.md`](foreman.md)). It runs only while the lane's turn has ended.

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
  predicted paths (N):` section after the body, one line per file (names sit in a code span,
  quoted when they hold odd characters; the first 50 are listed, then `- and N more`). A push
  that updates an open pull request rewrites it only with the lane's summary
  (`docs/lane-contract.md`, "Pushing"). The body is scanned with `commands.scan`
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
  before opening the pull request. A later push that brings the body up to date from the lane's
  summary renews the line. `hyp in-review` posts or updates one App comment on the pull request with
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
