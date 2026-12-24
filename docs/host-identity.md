# One identity for the host

A host set up for Hyperion acts on GitHub as one account, `<app>[bot]`, whatever harness runs
on it and also in a plain shell: `git push` and `gh` work with no `gh auth login`, no token in
the environment and no credential on disk but a short-lived cache. The decision and its limits
are `docs/adr/0012-host-app-identity.md`; this page is the setup.

## Set up once per user

1. Create the App, install it on the repositories, put its ID and key where `hyp` looks (the
   README and CONTRIBUTING say how): the key at `~/.hyperion/app.pem`, mode 600.
2. Let git ask `hyp` for github.com credentials, and only `hyp`:

   ```sh
   git config --global --replace-all credential.https://github.com.helper ''
   git config --global --add credential.https://github.com.helper '!hyp credential'
   git config --global credential.https://github.com.useHttpPath true
   ```

   The empty entry drops every other helper: git hands each helper the token to store, and a
   storing one would write it to disk. `useHttpPath` makes git say which repository it is for,
   so the token is narrowed to it; without it `hyp credential` refuses.
3. Put the `gh` wrapper ahead of the real `gh` on PATH:

   ```sh
   ln -s "$PWD/scripts/gh-wrapper" ~/.local/bin/gh     # ~/.local/bin before /usr/bin on PATH
   ```

4. Put the binary on `PATH` as `hyp` (the helper and the wrapper call it by that name).
5. On a new repository that runs Claude Code (`claude` in `harness.order`), open `claude` once
   in the repository by hand and accept its folder-trust prompt. Hyperion never marks folders
   trusted on its own; `agy` uses per-session `trustedWorkspaces` and needs no pre-trust.
6. Run `hyp doctor` in a clone. It prints one `ok` or `FAIL` line per rule (including whether
   Claude Code trusts the repository), with the fix under each failure, and exits 1 when any
   fails.

## Move an existing machine to `~/.hyperion`

Hyperion's one directory is `~/.hyperion`, or `HYPERION_HOME` (ADR 0037). The old XDG
directories, `~/.config/hyperion` and `~/.local/state/hyperion`, are still read. To move a
machine across:

```sh
hyp foreman stop          # in each project; finish its lanes with hyp lane done
hyp home move --dry-run   # lists each step, changes nothing
hyp home move
hyp doctor                # says nothing about an old location once it is done
```

Close any open `hyp ui` first. The command refuses, naming them, while any project on the
machine has a foreman running, a lane in flight, or a claim, plan or conversation turn under
way. It keeps file modes and overwrites nothing: where both places hold a different file of one
name, both stay and it says so. If it stops part way, the setup still works and you can run it
again. Only files `hyp` reads are moved. Others stay, such as a deny list that a project's own
script reads from `~/.config/hyperion/`, and so does a key that `HYPERION_APP_KEY` names. This
repository's `scripts/scrub.sh` reads `deny.txt` from either place, so move that one by hand. If
you use `HYPERION_HOME`, set it for every shell and service that runs `hyp`, not only for the
move.

## A second host on the same board

A second machine joins a project by being set up the way this page says (the App key, the
credential helper, the `gh` wrapper, `hyp` on `PATH`), cloned from the same repository, with
the board token (ADR 0004). It needs a `hyp` built from a `main` that has the claim lock and the
host overlay (ADR 0019, `docs/adapter.md`): a host on an older build takes no lock and can still
race one that has. Every host on a board must be upgraded together.

What is shared and what is not:

- **One board, one ceiling.** The board is the one place a lane is recorded (ADR 0005), and
  `project.max_lanes` in the committed `.hyperion.toml` is the ceiling on lanes anywhere. The
  foreman leaves a lane another host holds alone; `hyp status` and `hyp next` show it as
  `other-host`.
- **A claim lock on GitHub.** `hyp claim` creates the reference `refs/hyperion/claims/<item>` in
  the repository, as the App, before it changes anything else. GitHub creates a name once, so of
  two hosts claiming one Ready item one wins and the other is told
  (`claimed on another host`). The reference carries a random host ID kept in the state
  directory (`host.id`), never the machine's name. `hyp lane done` deletes it. A lock older
  than 15 minutes on an item the board shows with no lane is stale and the next claim breaks
  it. This needs the App's `contents: write`, which pushes already use. Not built yet: the slot
  locks that hold `max_lanes` across hosts, so two hosts can still pick one free slot for two
  different items, and the list of locks in `hyp doctor`.
- **Not shared: the state directory and the worktrees.** Each host has its own journal, lane
  records, `host.id` and worktrees.

## Choose the harness per host with the overlay

The committed adapter names the project's default harness (`[harness] order`). A host that
should run another one says so in a file of its own, with no commit:

```toml
# ~/.hyperion/<project>.toml   (<project> is project.name)
[host]
name = "second"            # a label shown in hyp status; optional

[harness]
order = ["claude"]         # this host runs Claude Code
```

Only host keys are allowed there (`[host] name`, `lanes`, `worktree`, `[harness] order` and
`[models]`; the list is in `docs/adapter.md`, "The host overlay"). Any other key, such as a
`[merge]` table, stops `hyp claim` and `hyp adapter check` and names the key: policy stays in
the adapter on the default branch, which a lane cannot write. The file is read from the
operator's own directory and never from a checkout or a worktree.

To bring a host up on Claude Code:

1. Write the overlay as above.
2. Open `claude` once in the repository's main checkout and accept the folder-trust prompt
   (step 5 above). `hyp doctor` looks for the trust of the repository's main checkout, which
   is what it resolves a linked worktree to.
3. Run `hyp adapter check`. After its summary line it prints `overlay: <file> sets <keys>` and
   each host key with the file it came from, so `harness.order = claude (<overlay file>)`
   shows the overlay won over `.hyperion.toml`.
4. Run `hyp doctor` in the clone. It reads the adapter with the overlay, so the harness
   it checks for folder trust is the one the overlay names: with `claude` it prints
   `ok  claude trusts <repo>` and, when the folder is not trusted yet, a `FAIL` line with the
   fix. It also prints `info  host overlay: <file> sets <keys>`, and fails "the adapter loads",
   naming the key, when the overlay is not valid.
5. Claim a lane. `hyp claim` uses the overlay's harness order; the committed adapter is not
   touched, and another host still runs its own.

The overlay also sets this host's width (`[host] lanes`, 1 up to `project.max_lanes`). It
narrows what this host claims, and the ceiling still counts every host's lanes.

## What each door does

| Door | For | Token holds | Cannot |
|---|---|---|---|
| `hyp credential` | `git push`, `git fetch` | contents write, metadata read | approve a pull request; open one; push `.github/workflows/` (the App has no workflows permission). It could merge one that already meets the ruleset, as contents write allows |
| `hyp token` (the wrapper) | `gh pr view`, `gh issue`, `gh run`, `gh api` | issues write; pull requests, contents, checks, statuses, actions, metadata read | approve, merge, push, open a pull request. The wrapper refuses `gh pr create` and `gh pr edit` (naming `hyp push`) and `gh pr merge` (the owner merges) before minting |
| `hyp gh -- ...` | scripts that must not write | the same reads, no write | write |
| `hyp push` | a lane's branch and its pull request | minted per act, revoked after | push the default branch |

Pushing the default branch is refused by the repository's ruleset (pull requests required,
bypass for the admin role only), which the App is not in: `scripts/repo-settings.sh` checks it.

## The cache and a refused token

Tokens last an hour. `hyp credential` and `hyp token` keep one per repository and permission
set in `$XDG_RUNTIME_DIR/hyperion-tokens` (else `~/.cache/hyperion/tokens`), a 0700 directory
of 0600 files, and serve it until ten minutes before it expires. When GitHub refuses a
credential, git calls `hyp credential erase`, which drops that entry, and git asks again, so a
new token is minted rather than the refused one served again. A token is never checked by its
prefix or length: GitHub changes its format.

## Limits

- The wrapper gives `gh` a token for one repository: origin of the current directory, or
  `-R`/`--repo`/`GH_REPO`. Commands that name no repository outside a clone fail with
  `hyp token`'s message; `GH_TOKEN=$(hyp token -R owner/name) gh ...` names one.
- `hyp token` will not print to a terminal.
- The board is a user-owned Project, which an App cannot reach: it keeps its own token (ADR 0004),
  read from `HYPERION_BOARD_TOKEN`, else `~/.hyperion/board-token` (mode 600), so a bare
  session needs no variable.
- Keep no `gh` login on the host. The wrapper passes `gh auth` through, and a login's token
  can approve and merge, so an agent that hits a refusal could reach for it. With the board
  token in its file, `gh auth logout` leaves nothing to fall back to, and the board needs
  no login.
