# 12. A host set up for Hyperion acts as the App through plain git and gh

- Status: proposed
- Date: 2026-12-14

## Context

ADR 0003 has Hyperion mint a token for each act, so no harness holds a credential. That fits a
lane `hyp` drives. It does not fit the same host outside the factory: an operator's session in
any harness (Claude Code, Codex, Agy, OpenCode) or a hand-typed shell runs plain `gh` and
`git push`, finds no login, and stops. Making each harness learn `hyp push` and `hyp gh --`
does not scale, and `hyp gh --` is read-only on purpose. The common pattern for agent identity
is the one ADR 0003 already took: a GitHub App, and an installation token minted per act with
an expiry under an hour.

## Decision

- **The host acts as one account, `<app>[bot]`**, for plain `git push` and `gh`, through two
  doors that mint with the key `hyp` already holds (`app.pem`; the App ID from the config
  file of the app-id change): `hyp credential`, a git credential helper, and `hyp token`
  behind a `gh` wrapper (`scripts/gh-wrapper`). `hyp push` and `hyp gh --` stay as they are.
- **Each door gets the least it needs, so GitHub refuses a merge.** The helper's token holds
  contents write and metadata read; the wrapper's holds pull requests and issues write and
  contents, checks, statuses, actions read. Merging a pull request needs contents write and
  pull requests write together, and no token has both. Neither holds workflows or
  administration; the board keeps its own token (ADR 0004).
- **A token is narrowed to one repository.** The helper needs git to send the repository
  path (`credential.useHttpPath`) and refuses to mint without it; the wrapper reads
  `-R`, `GH_REPO` or origin.
- **The only token on disk is a cache**, in `$XDG_RUNTIME_DIR` (else the user's cache
  directory): a 0700 directory, files 0600, written whole, refused when anyone else can read
  them, dropped ten minutes before the token expires (about fifty minutes of the hour). Git's
  `erase` removes the entry, so a token GitHub refused is replaced, not served again. Tokens
  are never inspected, by prefix or by length, and never revoked on exit: others may use them.
- **The default branch stays closed by the ruleset, not by these doors.** A credential helper
  never sees which ref is pushed. `scripts/repo-settings.sh` already requires pull requests
  and an admin-only bypass list on the default branch; the App is no admin.
- **`hyp doctor` says what is missing** and writes nothing.

## Consequences

- ADR 0003 stands for lanes: it never asked more than that the key be unreadable to the
  agent, and lanes run sandboxed or under another user before the key is on a lane host. The
  doors need the key, so a lane that cannot read it cannot use them. A lane that can read it
  could mint with `hyp` before this change too.
- `app.pem` is now what stands between every process of the user and a write token for
  contents or for pull requests. Past it, the credential helper must be the only helper git
  asks for github.com, or a storing helper would write the token to disk; `hyp doctor`
  checks it.
- The `gh` wrapper's token holds pull requests write, so GitHub would let the App post a
  review. The owner's approval is the one the ruleset requires (ADR 0002); whether an App's
  review ever counts is GitHub's rule, and no code here relies on it.
- A wrapper ahead of `gh` on PATH sees every `gh` call of the user; it passes `auth`, help and
  version through and any call that already has a token, which is how `hyp gh` and the board's
  `gh auth token` keep reaching the real `gh`.
