# gh-hyperion

A generic harness for running coding agents on a project. It captures work onto a board, runs
one agent lane per item in its own git worktree, watches CI from outside the agent, and asks a
human only at the gates the project names. A project opts in with one adapter file,
`.hyperion.toml`.

**Status:** early; nothing here is stable yet. What has run live, against GitHub:

- As the GitHub App, with no `gh` login on the host: `push` (branch and pull request, with a
  review request), `fetch`, `app check`, `issue comment`, and `gh` (the read door).
- The board, claim, lanes and the foreman built this repository through lanes: items claimed
  from the board, worked in worktrees, pushed and opened by the App, and merged by the owner.

Not yet run live: `automerge` (whether an installation token may arm auto-merge is
unverified) and the `issue` acts other than `comment`; they are tested against fake responses.
Open work is on the project board and in the issues.

```sh
go install github.com/tidefox/gh-hyperion/cmd/gh-hyperion@latest

gh-hyperion attribution check --bots-file .github/hyperion-bots.txt origin/main HEAD
gh-hyperion commits check origin/main HEAD
gh-hyperion commits check-fix origin/main HEAD  # check that fix commits' tests fail without the fix
gh-hyperion adapter check -C path/to/project   # checks .hyperion.toml
gh-hyperion board list --status ready          # the project's board (HYPERION_BOARD_TOKEN, ~/.config/hyperion/board-token or gh login)
gh-hyperion board add --title "Write the docs" --body-file notes.md
gh-hyperion board move <item> "In progress"
gh-hyperion board apply changes.json            # a change set from a planner conversation: the diff; add --yes to write it
gh-hyperion board apply --resume FILE --yes    # finish an apply that stopped; it prints the FILE it left
gh-hyperion board block <item> --by <item>      # item waits on another (also edit, split, unblock)
gh-hyperion board convert <item> --repo acme/widgets
gh-hyperion board setup                        # the board's Status options and fields
gh-hyperion app check -C path/to/project       # the App's installation: selected repos, no workflows
gh-hyperion fetch                              # the default branch, as the App (read-only token)
gh-hyperion push --title t --body-file f       # push this branch and open its PR, as the App
gh-hyperion rebase                             # bring a lane's branch up to date and push it
gh-hyperion gh -- pr checks 12                 # run gh once with a read-only token (reads only)
gh-hyperion issue comment 12 --body-file -     # issue create|edit|close|reopen|comment, as the App
gh-hyperion doctor                             # what a host lacks to run plain git and gh as the App
gh-hyperion credential get                     # git credential helper for github.com (set up once)
GH_TOKEN=$(gh-hyperion token) gh pr list      # what scripts/gh-wrapper does for every gh call
gh-hyperion automerge 12                       # arm auto-merge, if the adapter opts in ([merge] auto)
HYPERION_MODEL=claude-sonnet-5-5 gh-hyperion claim   # pick from Ready, make a worktree, print the lane as JSON
gh-hyperion brief <item>                       # write the lane's brief again
gh-hyperion brief --me                         # brief the operator: what needs you, lanes, what changed since last time
gh-hyperion lane done <item>                   # cleanup, remove the worktree, free the lane (a merged pull request also moves the item to Done)
HYPERION_MODEL=claude-sonnet-5-5 gh-hyperion lane start   # claim, then start the lane with no terminal
gh-hyperion lane tail --follow <item>          # what a lane is doing
gh-hyperion watch 12                           # one look at a pull request's checks: a JSON verdict
gh-hyperion status                             # the lanes, their pull request and verdict
gh-hyperion tick <item>                        # what the foreman does next for one lane (JSON ops)
gh-hyperion in-review <item>                   # CI green: move to In review, post one line
gh-hyperion wake-decision <item> ci_failed     # wake or needs-you (2 wakes per kind per item)
gh-hyperion needs-you --kind k --reason r <item>  # move to Needs you, post one line on the issue
gh-hyperion choke --screen-hash h <item>       # working, turn-ended, choked or permission-prompt
gh-hyperion plan --dry-run                     # shape Inbox and order Ready: what the planner would write
gh-hyperion plan                               # one planner call per queue change; code checks, then writes
gh-hyperion foreman run --model claude-sonnet-5-5 --for 12h     # the watch loop: claim, watch, wake, close
gh-hyperion foreman start --model claude-sonnet-5-5 --for 12h   # the same loop, with no terminal
gh-hyperion foreman show                       # whether it runs, since when, and with what
gh-hyperion foreman stop                       # stop it; running lanes go on
gh-hyperion ui                                 # lanes, board and foreman on one screen
```

`hyp` is the short alias for `gh-hyperion`. The foreman watches the lanes and claims from Ready
into each free slot until the `--for` window ends. `hyp foreman start` runs it as a process of
its own, one per project on a host. In `hyp ui`, `f` opens its panel and `s` there starts or
stops it; a start from the UI passes no flags, so it takes the model from `HYPERION_MODEL` and
has no claiming window. Stopping the foreman leaves running lanes running, as does quitting the
UI.

Every lane that `hyp lane start` or the foreman starts is headless: a detached process that runs
each turn as `claude -p`, with no terminal and no multiplexer; `hyp lane tail` shows what it
does (`docs/adr/0035-remove-rex-now.md`). Claude Code is the one harness with such a mode. Work
an item with another yourself, with `hyp claim --self`.

Every act on GitHub is the App's, with a token minted for that one act and repository and
revoked after it (`docs/adr/0003-agent-credentials.md`); the App ID comes from
`HYPERION_APP_ID`, else `$XDG_CONFIG_HOME/hyperion/app-id`, and its key from
`HYPERION_APP_KEY`, else `$XDG_CONFIG_HOME/hyperion/app.pem`. Text that leaves for GitHub first passes the project's
own filter, `commands.scan`. A host can also act as the App through plain `git push` and `gh`,
with no login: a credential helper and a `gh` wrapper, set up once (`docs/host-identity.md`,
`docs/adr/0012-host-app-identity.md`). Auto-merge is GitHub's, armed only for a project that opts in
(`docs/adr/0008-auto-merge.md`).

A lane's harness runs three hooks, `gh-hyperion hook heartbeat|no-wait|verify` (see
`docs/adapter.md`).

- The adapter file a project holds: [`docs/adapter.md`](docs/adapter.md), [`schema/adapter.json`](schema/adapter.json)
- Design and build order: [`docs/plan.md`](docs/plan.md)
- What a lane may rely on: [`docs/lane-contract.md`](docs/lane-contract.md)
- Decisions: [`docs/adr/`](docs/adr/)
- Operating a project with `hyp` from an agent session: the skill
  [`.agents/skills/hyperion/SKILL.md`](.agents/skills/hyperion/SKILL.md), in the Agent Skills
  format. Codex, Antigravity and Claude Code (through `.claude/skills`, a link) load it in this
  repository; `scripts/install-skills.sh` links it for every project on the machine
  (`~/.agents/skills`, `~/.claude/skills`, `~/.gemini/config/skills.json`). A second skill,
  `hyp-advance` (`/hyp-advance`), takes one board item through your own session to a pull request;
  a third, `hyp-brief` (`/hyp-brief`), briefs you on the project first; a fourth, `hyp-plan`
  (`/hyp-plan`), shapes the board with you: split, reprioritise, add and block, on one yes;
  a fifth, `hyp` (`/hyp`), is the one front door: it routes a plain request to the skill or
  command that fits, and with `[lab] conversation` on it also offers lane intercepts.
- A live Claude Code sidebar of the foreman, lanes, pull requests, board and journal:
  [`plugins/hyperion`](plugins/hyperion/README.md). This repository is its marketplace:
  `/plugin marketplace add tidefox/gh-hyperion`, then `/plugin install hyperion@gh-hyperion`.
- Contributing: [`CONTRIBUTING.md`](CONTRIBUTING.md); security: [`SECURITY.md`](SECURITY.md)

MIT licensed.
