# gh-hyperion

A generic harness for running coding agents on a project. It captures work onto a board, runs
one agent lane per item in its own git worktree, watches CI from outside the agent, and asks a
human only at the gates the project names. A project opts in with one adapter file,
`.hyperion.toml`.

**Status:** early. The commit checks, `push`, `app check`, `adapter check`, `board` (list, add,
move, convert), `claim`, `brief`, `lane done`, the three lane `hook`s, `rex/lane.lua`, and now
the foreman (`watch`, `status`, `tick`, `wake-decision`, `needs-you`, `in-review`, `choke` and
`rex/foreman.lua`) and the planner (`plan`) work so far; nothing here is stable yet. The
board, claim, lane, foreman and planner code has run only against fake responses and a
throwaway git repository, not a live project (the planner's `claude -p` call was also run once
for real, on a made-up queue). `hyp watch`'s GraphQL query, and the planner's board writes, are checked
against GitHub's published schema, not a live repository.

```sh
go install github.com/tidefox/gh-hyperion/cmd/gh-hyperion@latest

gh-hyperion attribution check --bots-file .github/hyperion-bots.txt origin/main HEAD
gh-hyperion commits check origin/main HEAD
gh-hyperion adapter check -C path/to/project   # checks .hyperion.toml
gh-hyperion board list --status ready          # the project's board (HYPERION_BOARD_TOKEN or gh login)
gh-hyperion board add --title "Write the docs" --body-file notes.md
gh-hyperion board move <item> "In progress"
gh-hyperion board convert <item> --repo acme/widgets
HYPERION_MODEL=claude-sonnet-5-5 gh-hyperion claim   # pick from Ready, make a worktree, print the lane as JSON
gh-hyperion brief <item>                       # write the lane's brief again
gh-hyperion lane done <item>                   # cleanup, remove the worktree, free the lane (the item stays where it is)
rex do rex/lane.lua model=claude-sonnet-5-5    # claim, then open the lane in a Rex tab
gh-hyperion watch 12                           # one look at a pull request's checks: a JSON verdict
gh-hyperion status                             # the lanes, their pull request and verdict
gh-hyperion tick --pane alive <item>           # what the foreman does next for one lane (JSON ops)
gh-hyperion in-review <item>                   # CI green: move to In review, post one line
gh-hyperion wake-decision <item> ci_failed     # wake or needs-you (2 wakes per kind per item)
gh-hyperion needs-you --kind k --reason r <item>  # move to Needs you, post one line on the issue
gh-hyperion choke --screen-hash h <item>       # working, turn-ended, choked or permission-prompt
gh-hyperion plan --dry-run                     # shape Inbox and order Ready: what the planner would write
gh-hyperion plan                               # one planner call per queue change; code checks, then writes
rex do rex/foreman.lua project=. lane=rex/lane.lua model=claude-sonnet-5-5 --for 12h
```

A lane's harness runs three hooks, `gh-hyperion hook heartbeat|no-wait|verify` (see
`docs/adapter.md`).

- The adapter file a project holds: [`docs/adapter.md`](docs/adapter.md), [`schema/adapter.json`](schema/adapter.json)
- Design and build order: [`docs/plan.md`](docs/plan.md)
- Decisions: [`docs/adr/`](docs/adr/)
- Contributing: [`CONTRIBUTING.md`](CONTRIBUTING.md); security: [`SECURITY.md`](SECURITY.md)

MIT licensed.
