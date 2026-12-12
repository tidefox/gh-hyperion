# gh-hyperion

A generic harness for running coding agents on a project. It captures work onto a board, runs
one agent lane per item in its own git worktree, watches CI from outside the agent, and asks a
human only at the gates the project names. A project opts in with one adapter file,
`.hyperion.toml`.

**Status:** early. The commit checks, `push`, `app check`, `adapter check`, `board` (list, add,
move, convert) and the lane journal's library work so far; nothing here is stable yet. `board`
has run only against fake responses, not a live project.

```sh
go install github.com/tidefox/gh-hyperion/cmd/gh-hyperion@latest

gh-hyperion attribution check --bots-file .github/hyperion-bots.txt origin/main HEAD
gh-hyperion commits check origin/main HEAD
gh-hyperion adapter check -C path/to/project   # checks .hyperion.toml
gh-hyperion board list --status ready          # the project's board (HYPERION_BOARD_TOKEN or gh login)
gh-hyperion board add --title "Write the docs" --body-file notes.md
gh-hyperion board move <item> "In progress"
gh-hyperion board convert <item> --repo acme/widgets
```

- The adapter file a project holds: [`docs/adapter.md`](docs/adapter.md), [`schema/adapter.json`](schema/adapter.json)
- Design and build order: [`docs/plan.md`](docs/plan.md)
- Decisions: [`docs/adr/`](docs/adr/)
- Contributing: [`CONTRIBUTING.md`](CONTRIBUTING.md); security: [`SECURITY.md`](SECURITY.md)

MIT licensed.
