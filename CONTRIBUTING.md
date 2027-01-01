# Contributing

The rules for working here are in [`AGENTS.md`](AGENTS.md). They apply to people and agents
alike; this page covers only setup and the pull request flow.

## Setup

You need Go (the version in `go.mod`), git, and [gitleaks](https://github.com/gitleaks/gitleaks)
for the pre-push check.

```sh
ln -s ../../scripts/commit-msg .git/hooks/commit-msg   # stamps Assisted-by for agents; with HYPERION_HYP=<path to hyp> it also refuses a bad message
ln -s ../../scripts/scrub.sh   .git/hooks/pre-push     # secrets, deny list, commit checks
go vet ./... && go test ./...
```

`scripts/scrub.sh` also checks a private deny list at `~/.hyperion/deny.txt` that only
maintainers hold. Without one it fails, so an outside contributor can skip the pre-push hook:
CI runs every other check. A list still at the old `~/.config/hyperion/deny.txt` is read while
there is none in `~/.hyperion`; `hyp home move` leaves it there, so move it by hand.
`HYPERION_HOME` moves `~/.hyperion`, here and below.

## Branches

`main` is the only long-lived branch, and nothing is pushed to it directly.

```sh
git switch main && git pull --ff-only
git switch -c feat/widget-export          # <type>/<slug>: feat, fix, docs, ci, chore...
# ...commit...
git fetch origin && git rebase origin/main  # before review, and when main moves
git push --force-with-lease -u origin HEAD
```

GitHub deletes the branch when its pull request merges; then `git fetch --prune` and
`git branch -d` it locally.

## Pull requests

- One change per pull request, on its own branch, into `main`.
- A pull request lands on `main` as one squashed commit
  ([ADR 0018](docs/adr/0018-merge-methods.md)): its title becomes the subject and its commits'
  messages the body. So the title and each commit need a conventional subject
  (`feat(scope): summary`, at most 256 characters, no emoji), and each commit a blank line and a
  body that says why. Squash fixups before asking for review.
- CI must be green: `test`, `gitleaks`, `attribution`, `commits`, `govulncheck`, `zizmor`.
- A decision that is hard to reverse needs an ADR in the same pull request
  ([`docs/adr/0002-repo-governance.md`](docs/adr/0002-repo-governance.md)).
- A pull request from a fork waits for a maintainer to approve its CI run.
- Review threads must be resolved before merge. A green branch may merge behind `main` without
  a rerun; CI runs again on `main` after the merge (ADR 0015).

## Bot credentials (maintainers)

Agents act through a bot, never through the owner's account, which is admin and could bypass
the ruleset ([ADR 0003](docs/adr/0003-agent-credentials.md)). Make the App from its
template, so nothing is added by hand.

- **The GitHub App:** private, no webhook, never workflows or administration. Signed in as the
  owner; then install it on the chosen repositories only, and keep its private key outside
  every repository:
  <https://github.com/settings/apps/new?name=tidefox-hyperion&description=Hyperion%20lanes%3A%20push%20a%20lane%27s%20branch%20and%20open%20its%20pull%20request&url=https://github.com/tidefox/gh-hyperion&public=false&webhook_active=false&contents=write&pull_requests=write&issues=write&actions=read&checks=read&statuses=read&metadata=read>

`hyp push` acts as the App: it pushes the checked-out branch and opens its pull request,
with a token minted for that one repository and act, then revoked. It needs the App ID in
`~/.hyperion/app-id` (or `HYPERION_APP_ID`) and the key at `~/.hyperion/app.pem`
(or `HYPERION_APP_KEY`). The board's token, which an App cannot be, goes in
`~/.hyperion/board-token` (mode 600; or `HYPERION_BOARD_TOKEN`), so a session with no
variables set can run `hyp board` and `hyp claim`. Files still in the old
`~/.config/hyperion/` are read until `hyp home move` moves them (`docs/host-identity.md`).

```sh
install -d -m 700 ~/.hyperion
mv ~/Downloads/<app>.*.private-key.pem ~/.hyperion/app.pem && chmod 600 ~/.hyperion/app.pem
echo <id> > ~/.hyperion/app-id   # once; the ID is not a secret
hyp push                                # --force after a rebase, --no-pr to push only
```

To make plain `git push` and `gh` act as the App too, on any harness or in a bare shell, set up
the credential helper and the `gh` wrapper once (`docs/host-identity.md`); `hyp doctor` says
what is missing.

A host that holds no GitHub credential reads the repository the same way. `hyp fetch`
fetches the default branch into `origin/main` with a read-only token, and nothing else:
`origin/<your branch>` stays the record of what `hyp push` last pushed, which `--force`
relies on. Into a new empty repository it makes a clone:

```sh
git init gh-hyperion && cd gh-hyperion
git remote add origin https://github.com/tidefox/gh-hyperion.git
hyp fetch && git switch main
hyp fetch && git rebase origin/main   # when main moves
```

An agent session commits as the App, unsigned (an App holds no signing key), so its
commits carry the App's bot email that `.github/hyperion-bots.txt` lists. Set this in the
session's environment, for example the `env` of `.claude/settings.local.json`, not in your
global git config, which your own commits use:

```sh
GIT_AUTHOR_NAME='tidefox-hyperion[bot]'
GIT_AUTHOR_EMAIL='367915257+tidefox-hyperion[bot]@users.noreply.github.com'
GIT_COMMITTER_NAME and GIT_COMMITTER_EMAIL: the same
GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=commit.gpgsign GIT_CONFIG_VALUE_0=false
```

The bot's ID comes from `gh api 'users/<app-slug>[bot]' --jq .id`.

## AI-assisted work

Welcome, on two conditions. Add an `Assisted-by: <tool>:<model>` trailer to each commit an AI
tool helped write ([`docs/adr/0001-ai-attribution.md`](docs/adr/0001-ai-attribution.md)), and
read and understand every line before you open the pull request: you answer for it, not the
tool. No AI tool signs off a commit.

By contributing you agree that your contribution is licensed under the MIT license of this
repository.
