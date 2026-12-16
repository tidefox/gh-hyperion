# One identity for the host

A host set up for Hyperion acts on GitHub as one account, `<app>[bot]`, whatever harness runs
on it and also in a plain shell: `git push` and `gh` work with no `gh auth login`, no token in
the environment and no credential on disk but a short-lived cache. The decision and its limits
are `docs/adr/0012-host-app-identity.md`; this page is the setup.

## Set up once per user

1. Create the App, install it on the repositories, put its ID and key where `hyp` looks (the
   README and CONTRIBUTING say how): the key at `~/.config/hyperion/app.pem`, mode 600.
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

## What each door does

| Door | For | Token holds | Cannot |
|---|---|---|---|
| `hyp credential` | `git push`, `git fetch` | contents write, metadata read | approve a pull request; open one; push `.github/workflows/` (the App has no workflows permission). It could merge one that already meets the ruleset, as contents write allows |
| `hyp token` (the wrapper) | `gh pr view`, `gh issue`, `gh run`, `gh api` | issues write; pull requests, contents, checks, statuses, actions, metadata read | approve, merge, push, open a pull request (use `hyp push`) |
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
  read from `HYPERION_BOARD_TOKEN`, else `~/.config/hyperion/board-token` (mode 600), so a bare
  session needs no variable.
