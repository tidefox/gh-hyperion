# gh-hyperion

A generic harness for running coding agents on a project. It captures work onto a board, runs
one agent lane per item in its own git worktree, watches CI from outside the agent, and asks a
human only at the gates the project names. A project opts in with one adapter file,
`.hyperion.toml`.

**Status:** early. The commit checks, `push`, `app check`, `adapter check`, `board` (list, add,
move, convert), `claim`, `brief`, `lane done`, the three lane `hook`s and `rex/lane.lua` work
so far; nothing here is stable yet. The board, claim and lane code has run only against fake
responses and a throwaway git repository, not a live project. The foreman is not built yet.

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
gh-hyperion lane done <item>                   # cleanup, remove the worktree, free the lane
rex do rex/lane.lua model=claude-sonnet-5-5    # claim, then open the lane in a Rex tab
```

A lane's harness runs three hooks, `gh-hyperion hook heartbeat|no-wait|verify` (see
`docs/adapter.md`).

- The adapter file a project holds: [`docs/adapter.md`](docs/adapter.md), [`schema/adapter.json`](schema/adapter.json)
- Design and build order: [`docs/plan.md`](docs/plan.md)
- Decisions: [`docs/adr/`](docs/adr/)
- Contributing: [`CONTRIBUTING.md`](CONTRIBUTING.md); security: [`SECURITY.md`](SECURITY.md)

MIT licensed.
