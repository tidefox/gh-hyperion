<div align="center">

# Hyperion

**Give coding agents a board, a lane each, and a foreman. Keep the decisions for yourself.**

[![CI](https://github.com/tidefox/gh-hyperion/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/tidefox/gh-hyperion/actions/workflows/ci.yml)
[![Latest tag](https://img.shields.io/github/v/tag/tidefox/gh-hyperion?label=version&color=739df2)](https://github.com/tidefox/gh-hyperion/tags)
[![Go version](https://img.shields.io/github/go-mod/go-version/tidefox/gh-hyperion?logo=go&logoColor=white)](go.mod)
[![License: MIT](https://img.shields.io/github/license/tidefox/gh-hyperion?color=8bc34a)](LICENSE)
[![Status: early](https://img.shields.io/badge/status-early-f4a261)](#status)

[Quick start](#quick-start) ·
[Supported agents](#supported-agents) ·
[How it works](#how-it-works) ·
[Everyday use](#everyday-use) ·
[Commands](#commands) ·
[Documentation](#documentation)

<a href="docs/ui.png"><img src="docs/ui.png" width="100%" alt="The map in hyp ui: cards move from the queue through building and checks to main; one lane is blocked on a question, two wait for review, and the panel on the right shows the chosen lane's steps, cost, activity and files"></a>

<sub>The map in <code>hyp ui</code>, in a terminal of 240 by 60 cells, with made-up data. Click it for full size.</sub>

</div>

Hyperion runs coding agents on your project. You put work on a GitHub Project board. Hyperion
gives each item to one agent in its own git worktree, opens the pull request, watches CI, and
wakes the agent when something fails. It asks you only at the gates your project names.

It is not a new agent, and it does not know how your project builds. A project opts in with one
file, `.hyperion.toml`, that names the project's own commands.

## Status

> [!WARNING]
> **Early software.** Nothing here is stable yet, and one operator has run it
> so far. It builds this repository every day, but expect commands and settings to change.

## Why use it

| You get | What that means |
|---|---|
| **Parallel work without collisions** | Each item has its own lane: one agent, one branch, one worktree. |
| **No agent sitting idle on CI** | The foreman waits, not the agent. It wakes a lane only when there is something to fix. |
| **You stay in charge** | The rules on your default branch decide what merges. Items with a gate label wait for you. |
| **No GitHub login for agents** | Every act on GitHub is a GitHub App's, with a token made for that act and then revoked. |
| **Lanes you can box in** | On Linux, a host can run each lane in a [bubblewrap sandbox](docs/adapter.md#the-sandbox). Processes and memory are [limited](docs/lanes.md#resource-limits). |
| **Nothing hidden** | State is the board, issues, pull requests and git, plus a local journal you can read. |

## Supported agents

An agent runs through a driver for its command-line tool, its harness. A driver counts as working
only once real runs of it are on record.

| Harness | Status | Checked with |
|---|---|---|
| **Claude Code** (`claude`) | ✅ **Working.** The foreman runs its lanes with nobody watching. | Lanes on 2.1.355 to 2.1.358. Cost tracking needs 2.1.277 or later. |
| **Antigravity CLI** (`agy`) | 🟡 **Partly.** You work an item in your own session (`hyp claim --self`). The foreman starts no lanes with it. | No version on record |
| **Codex CLI** (`codex`) | 🧪 **Planned.** The driver is written from documentation and has never run. A claim with it is refused. | Not yet |
| **OpenCode** (`opencode`) | 🧪 **Planned.** The same as Codex. | Not yet |

What each one has today:

| | Claude Code | Antigravity | Codex | OpenCode |
|---|:---:|:---:|:---:|:---:|
| Lanes the foreman runs | ✅ | – | planned | planned |
| An item in your own session | ✅ | ✅ | – | – |
| Your own settings kept out of a lane | ✅ | – | – | – |
| Effort level per lane | ✅ | – | – | – |
| Quota read for pacing | ✅ | ✅ | – | – |
| Second opinion before a push | ✅ | – | – | – |
| Hyperion's skills (`hyp harness setup`) | ✅ | ✅ | ✅ | ✅ |

`hyp doctor` says which drivers this machine may not claim with.

## How it works

```mermaid
flowchart LR
    I[Inbox] -->|you promote| R[Ready]
    R -->|foreman claims| L[Lane<br/>agent in a worktree]
    L -->|verify, push| P[Pull request]
    P --> C{CI}
    C -->|red: wake| L
    C -->|green| V[Your review]
    V -->|changes| L
    V -->|approved| D[Merged, Done]
    L -.->|stuck or gated| N[Needs you]
```

| Word | Meaning |
|---|---|
| **Board** | A GitHub Project with the columns Inbox, Ready, In progress, In review, Needs you and Done. |
| **Lane** | One agent working on one item, in its own worktree and branch. |
| **Foreman** | The watch loop. It claims Ready items into free lanes, follows CI, wakes lanes and closes them after the merge. |
| **Gate** | A label, such as `needs:human`, that stops the foreman from going on without you. |
| **Adapter** | Your project's `.hyperion.toml`: the board, the commands to run and the gates. |

> [!NOTE]
> The foreman is plain code, not a model. A model may only propose, in a form the code checks;
> it can never move an item past a gate.

## Quick start

You need git, [Go](https://go.dev/dl/), a GitHub Project to use as the board, and
[Claude Code](https://code.claude.com/docs) for lanes that run unattended.

### 1. Install

```sh
go install github.com/tidefox/gh-hyperion/cmd/gh-hyperion@main
ln -s "$(go env GOPATH)/bin/gh-hyperion" ~/.local/bin/hyp
```

`hyp` is the short name used everywhere below; `~/.local/bin` must be on your `PATH`.

> [!TIP]
> Use `@main` for now. The latest tag is older than several commands on this page, such as
> `hyp foreman start`.

Hyperion acts on GitHub as a GitHub App that you own, so set that up once per machine:

1. Create the App and install it on your repositories.
   [`CONTRIBUTING.md`](CONTRIBUTING.md#bot-credentials-maintainers) has a link with the permissions
   filled in; give the App a name of your own.
2. Store its ID and key, a token for the board, and one for Claude Code:

   | File in `~/.hyperion/` | Holds | Or set |
   |---|---|---|
   | `app-id` | The App's ID | `HYPERION_APP_ID` |
   | `app.pem` | The App's private key, mode 600 | `HYPERION_APP_KEY` |
   | `board-token` | A token with the `project` scope, mode 600 | `HYPERION_BOARD_TOKEN` |
   | `claude-oauth-token` | What `claude setup-token` prints, mode 600 | |

3. Set up git and `gh` on the machine: [`docs/host-identity.md`](docs/host-identity.md).

`HYPERION_HOME` moves `~/.hyperion` elsewhere. Files still in the older `~/.config/hyperion` are
read too; `hyp home move` brings them across.

> [!CAUTION]
> Keep these files outside every repository. Anyone who has the private key can act as your App.

### 2. Run `hyp` in your repository

```sh
cd acme-widgets
hyp
```

With no `.hyperion.toml` there, `hyp` offers to write a starter one. Only `y` writes it, and
nothing is started. `hyp init` writes the same file without asking.

### 3. Fill in the starter file

Set the board and the command that must pass. The starter's `verify` fails until you do.

```toml
[project]
name = "acme-widgets"
board = "acme/3"            # the GitHub Project: owner/number
base = "origin/main"        # the branch a lane starts from

[commands]
verify = "make verify"      # must pass before an agent's turn ends

[gates]
human = ["needs:human"]     # items with this label wait for you
```

Then check the file, prepare the board and check the machine:

```sh
hyp adapter check           # is .hyperion.toml valid?
hyp board setup             # give the board its columns and fields
hyp doctor                  # what is this machine missing?
```

`hyp doctor` reports a `FAIL` for the folder's trust until you answer `hyp`'s question in step 4.

> [!WARNING]
> `hyp board setup` removes Status options that Hyperion does not use, unless an item still
> holds one. `--dry-run` shows what it would change without writing, and `--keep-unused` keeps
> those options. Point it at a new board, not one your team already works from.

Commit `.hyperion.toml` and get it onto your default branch. Every other key, such as `pre_pr` or
`[merge] auto`, is in [`docs/adapter.md`](docs/adapter.md).

> [!IMPORTANT]
> Protect the default branch before you set `[merge] auto`: require your CI checks and at least
> one approving review. Those rules are what hold a merge back.

### 4. Trust the repository

Name the model your lanes run; the foreman claims nothing without one:

```sh
hyp settings set foreman.model claude-sonnet-5-6
```

Then run `hyp` there again, in a terminal:

```sh
hyp
```

It shows the folder, the board and the commands in `.hyperion.toml`, and asks whether to trust
the repository. Read them: Hyperion and its lanes run those commands. On `y` it starts the
foreman and opens the terminal UI. No foreman or lane starts in a repository you have not
trusted.

### 5. Give it work and resume

A project's first foreman started this way is **paused**, so trusting a folder spends no quota
by itself.

An item says what done looks like. Write that in a `hyperion` block in its body, for example in
`notes.md`:

````markdown
The cart page crashes when the cart is empty.

```hyperion
type       = "fix"
class      = "routine"
acceptance = ["An empty cart shows a message", "A test covers the empty cart"]
paths      = ["internal/cart/"]
done_when  = "make verify passes"
```
````

In a second terminal, add it, promote it and resume the foreman:

```sh
hyp board add --title "Fix the empty cart crash" --size S --body-file notes.md
hyp board move <item> Ready
hyp foreman resume          # or press r in the UI's foreman panel
```

From then on, `hyp` on its own in the project starts the foreman if none runs, with the model,
effort and lane width of `hyp settings`, else of the last run (not its end time), and opens the
UI.

> [!TIP]
> Nothing claimed? The foreman passes over an item with no size, one larger than `M`, or one
> missing `class`, `acceptance`, `paths` or `done_when`. `hyp ui` and the foreman's log say why.
> The `/hyp-goal` skill writes these blocks for you.

## Everyday use

| You want to | Run |
|---|---|
| See what needs you | `hyp brief --me` |
| See and answer what finished lanes suggest | `hyp follow-ups`, then `add <id>` or `drop <id>` |
| See every lane and its pull request | `hyp status` |
| Start the foreman if none runs, and open the UI | `hyp` |
| Watch and steer on one screen | `hyp ui` |
| Follow one lane as it works | `hyp lane tail --follow <item>` |
| Stop new claims for a while | `hyp foreman pause`, then `hyp foreman resume` |
| Stop acting on every lane | `hyp foreman halt`, then `hyp foreman resume` |
| Stop the foreman | `hyp foreman stop` |

Stopping the foreman, or closing the UI, leaves running lanes running. There is one foreman per
project on a machine, and it does not come back by itself after a reboot: run `hyp` or
`hyp foreman start` again. Hyperion ships no service manager unit and needs none.

> [!NOTE]
> Lanes that Hyperion starts run Claude Code with no terminal (`claude -p`). To work an item in
> your own session, or with another agent, claim it with `hyp claim --self`.

### From inside your agent

`scripts/install-skills.sh` links these skills for Claude Code, Codex and Antigravity:

| Skill | Does |
|---|---|
| `/hyp` | The front door: sends a plain request to the right skill or command |
| `/hyp-brief` | Tells you where the project stands |
| `/hyp-goal` | Turns a goal into a set of small Ready items |
| `/hyp-plan` | Splits, orders and reprioritises the board with you |
| `/hyp-advance` | Takes one item to a pull request in your own session |
| `/hyp-retro` | Looks back over the week and proposes fixes |

Agents also get [`hyperion`](.agents/skills/hyperion/SKILL.md), which teaches them to use `hyp`
for pull requests and CI.

Claude Code can show a live sidebar of the foreman, lanes and board too
([`plugins/hyperion`](plugins/hyperion/README.md)):

```text
/plugin marketplace add tidefox/gh-hyperion
/plugin install hyperion@gh-hyperion
```

## Commands

`hyp --help` explains each one in full.

<details>
<summary><b>Board and planning</b></summary>

| Command | Does |
|---|---|
| `hyp board list --status ready` | List items |
| `hyp board add --title "Write the docs" --body-file notes.md` | Add a draft to Inbox |
| `hyp board move <item> "In progress"` | Change an item's status |
| `hyp board edit <item>` | Change title, body, priority or size |
| `hyp board split <item> --into parts.json` | Split an item into parts |
| `hyp board block <item> --by <item>` | Make an item wait on another; `unblock` undoes it |
| `hyp board convert <item> --repo acme/widgets` | Turn a draft into an issue |
| `hyp board archive --dry-run` | List Done items that would be archived; without the flag it archives |
| `hyp board apply changes.json` | Show a set of changes as a diff; `--yes` writes it |
| `hyp board apply --resume FILE --yes` | Finish an apply that stopped |
| `hyp plan --dry-run` | Show what the planner would write; without the flag it writes |
| `hyp ruling <item> --answer "Yes"` | Answer an item that waits for your ruling |

</details>

<details>
<summary><b>Lanes and the foreman</b></summary>

| Command | Does |
|---|---|
| `hyp foreman start --model claude-sonnet-5-6 --for 12h` | Start the foreman in the background |
| `hyp foreman run --model claude-sonnet-5-6 --for 12h` | Run it in this terminal |
| `hyp foreman show` | Is it running, since when and with what |
| `hyp next` | What should happen next, and why |
| `hyp claim` | Claim an item and make its worktree, without starting an agent |
| `hyp lane start` | Claim an item and start its lane |
| `hyp lane tail --follow <item>` | Show what a lane is doing |
| `hyp lane done <item>` | Remove a finished lane's worktree and free its slot |
| `hyp lane sweep --dry-run` | List merged branches and worktrees that can go |
| `hyp brief <item>` | Write a lane's brief again |
| `hyp lane say <item> "Keep the old flag"` | Leave a note for the lane's next turn |
| `hyp lane hold <item>` | Stop the foreman's acts on one lane; `release` undoes it |
| `hyp lane stop <item>` | End a lane's turn and free its slot; its branch and worktree stay |
| `hyp usage show` | What is left of your subscription's quota |
| `hyp pace <pool> off --for 2h` | Change how fast lanes may spend a quota, for a while |
| `hyp stats` | What was merged, at what cost, and how often the first push was green |

`hyp claim` and `hyp lane start` take the model from `--model` or `HYPERION_MODEL`.

</details>

<details>
<summary><b>Pull requests and GitHub</b></summary>

| Command | Does |
|---|---|
| `hyp fetch` | Fetch the default branch with a read-only token |
| `hyp push --title t --body-file f` | Push this branch and open its pull request |
| `hyp rebase` | Bring a lane's branch up to date and push it |
| `hyp watch 12` | Look once at a pull request's checks |
| `hyp automerge 12` | Arm GitHub's auto-merge, if the adapter allows it |
| `hyp issue comment 12 --body-file -` | Comment; also `create`, `edit`, `close` and `reopen` |
| `hyp gh -- pr checks 12` | Run `gh` once, read-only |

</details>

<details>
<summary><b>Setup and checks</b></summary>

| Command | Does |
|---|---|
| `hyp init` | Write a starter `.hyperion.toml` |
| `hyp doctor` | Say what the machine lacks, and how to fix it |
| `hyp settings` | List this machine's foreman settings; `hyp settings set` changes one |
| `hyp home move --dry-run` | List what would move to `~/.hyperion`; without the flag it moves |
| `hyp adapter check` | Check `.hyperion.toml` |
| `hyp app check` | Check where the App is installed and what it may do |
| `hyp board setup` | Give the board its columns and fields |
| `hyp board migrate --to acme/4 --dry-run` | List what would be copied to another board |
| `hyp labels sync --check` | Compare the repository's labels with a reviewed file |
| `hyp ci-ledger` | Where GitHub Actions minutes go |
| `hyp commits check origin/main HEAD` | Check commit messages |
| `hyp commits check-fix origin/main HEAD` | Check that a fix's tests fail without the fix |
| `hyp attribution check origin/main HEAD` | Check that agents' commits say which model helped |

</details>

<details>
<summary><b>Plumbing the foreman, hooks and git use</b></summary>

| Command | Does |
|---|---|
| `hyp tick <item>` | What the foreman would do next for one lane, as JSON |
| `hyp wake-decision <item> ci_failed` | Wake the lane again, or ask a person |
| `hyp in-review <item>` | Move an item to In review |
| `hyp needs-you --kind k --reason r <item>` | Move an item to Needs you |
| `hyp choke --screen-hash h <item>` | Is the lane working, finished or stuck |
| `hyp hook heartbeat`, `no-wait`, `verify` | The hooks in a lane's agent |
| `hyp credential get` | The git credential helper for github.com |
| `hyp token` | A short-lived token, for `scripts/gh-wrapper` |

</details>

## Documentation

| Read | To learn |
|---|---|
| [`docs/adapter.md`](docs/adapter.md) | Every setting in `.hyperion.toml` ([JSON schema](schema/adapter.json)) |
| [`docs/host-identity.md`](docs/host-identity.md) | How to set up a machine |
| [`docs/board.md`](docs/board.md) | The board's fields, the `hyperion` block and the claim order |
| [`docs/lanes.md`](docs/lanes.md) | How a lane is claimed, run, limited and finished |
| [`docs/foreman.md`](docs/foreman.md) | What the foreman does on each tick, and when it stops |
| [`docs/github.md`](docs/github.md) | Pushes, reviews, auto-merge and branch rules |
| [`docs/lane-contract.md`](docs/lane-contract.md) | What an agent in a lane can rely on |
| [`docs/plan.md`](docs/plan.md) | The design and the build order |
| [`docs/exit-test.md`](docs/exit-test.md) | Recorded runs, with timings and failures |
| [`docs/adr/`](docs/adr/) | Why things are the way they are |

## Contributing and security

Start with [`CONTRIBUTING.md`](CONTRIBUTING.md); the rules for people and agents are in
[`AGENTS.md`](AGENTS.md). Report a security problem privately, as [`SECURITY.md`](SECURITY.md)
says, never in a public issue.

## License

[MIT](LICENSE). Licences of bundled libraries are in
[`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md).
