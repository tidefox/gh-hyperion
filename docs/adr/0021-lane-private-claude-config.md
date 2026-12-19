# 21. Each Claude lane gets a private config directory

- Status: accepted
- Date: 2026-12-19

## Context

ADR 0017 point 4 left context outside the repository, such as user-level skills, plugins,
settings and MCP configuration, as a known limit, and `hyp doctor` lists it. For a Claude Code
lane that limit is wide: the lane runs with the user's `$CLAUDE_CONFIG_DIR` (else `~/.claude/`)
and `~/.claude.json`, so it loads their `CLAUDE.md`, `settings.json` with its hooks and allow
rules, skills, plugins and MCP servers. `--settings` only adds to these (`docs/adapter.md`,
"What a lane inherits"), and the deny rules shipped with #239 only catch mistakes. Anything
the user's account can write is instruction the lane follows, and it is outside every check
this repository has.

Claude Code can be pointed at another directory with `CLAUDE_CONFIG_DIR`, which removes that
context. Two things then have to be settled: how the lane signs in, and how it gets past the
folder-trust and onboarding prompts, because nobody is there to answer them. The owner settled
both on 2026-12-19 (operator-approved split, #237).

Auth cannot be a symlink to, or a copy of, the user's `.credentials.json`. Claude Code rotates
the refresh token when it renews a login, so a second session holding a copy invalidates the
first, and the user's own session and every lane would sign each other out.

## Decision

1. **A private config directory per lane.** `hyp claim` creates
   `$XDG_STATE_HOME/hyperion/<project>/<item>.claude/` (default `~/.local/state`), mode 0700,
   beside the lane's record and settings file, and the launch sets `CLAUDE_CONFIG_DIR` to it.
   It holds no user skills, plugins, MCP configuration, `settings.json` or `CLAUDE.md`: the
   only file Hyperion writes there is `.claude.json` (point 3). What Claude Code itself adds
   while the lane runs (the session transcript, caches) stays in it, so a wake that resumes
   the session finds it again. A relaunch reuses the directory; it is removed by
   `hyp lane done` and `hyp lane sweep`, and by the undo of a claim that fails. Hyperion's
   `--settings` file (hooks, attribution, status line, `permissions.deny`) is unchanged.
2. **Auth: a long-lived token in an owner-written file.** The token comes from
   `claude setup-token`. The owner saves it to `claude-oauth-token` in the config directory
   (`~/.config/hyperion/`, beside `board-token`), mode 0600 and owned by the user running
   `hyp`, as ADR 0004 sets for the board token. At launch `hyp` reads it and sets
   `CLAUDE_CODE_OAUTH_TOKEN` in the lane's environment, in the launch only: never in the
   lane's record, `--settings` file, `.claude.json`, journal, brief, a log or an error. The
   user's `.credentials.json` is never read, linked or copied. The lane holds a credential for
   its own model access; it still holds no GitHub credential (ADR 0003), and the existing
   `Read(~/.config/hyperion/**)` deny rule keeps it off the file. The token is in the lane's
   environment, so a lane can read it: this is a limit like the other files the lane's user can
   read, and the owner revokes it with `claude setup-token` again.
3. **Trust and onboarding are seeded for the lane's worktree only.** `.claude.json` in the
   private directory marks onboarding complete and sets
   `projects.<worktree>.hasTrustDialogAccepted = true` for this lane's worktree, with
   symlinks resolved as Claude Code compares its working directory. It trusts no other path,
   and nothing is written to the user's `~/.claude.json` or config directory, which `hyp`
   never touches. This is the same method as agy's per-session `trustedWorkspaces`
   (`internal/lane.AgySettings`). The implementing slice checks the onboarding key against
   the installed `claude` with a test, since Claude Code does not document it.
4. **A missing or unusable token refuses the claim.** If `claude-oauth-token` is absent,
   empty, readable by anyone else or owned by someone else, `hyp claim` exits non-zero before
   it makes a worktree. The item stays Ready, and the reason names the file and says to run
   `claude setup-token`. It never falls back to the user's login or config directory, as
   ADR 0004 never falls through from an unusable file to a wider credential. This applies when
   `harness.order` puts `claude` first or is the only usable harness; a lane that falls to
   `agy` does not need the token.
5. **`CheckClaudeTrust` goes.** `hyp claim` never called it. `hyp doctor` did, through
   `CheckHarnessTrust`, and asked the owner to accept the trust prompt in the user's own
   config. A lane no longer reads that config, so the check is wrong for Claude lanes. The
   implementing slice removes `CheckClaudeTrust`, `ClaudeConfigPath` and their tests, and
   `hyp doctor` instead checks the token file (present, 0600, owned by the user, not empty:
   it never prints the value or calls Claude). Doctor's list of outside context (ADR 0017
   point 4) shows the lane's private directory for Claude and says it holds nothing from the
   user.
6. **Supersession is limited to Claude lanes.** This decision supersedes ADR 0017 point 4 for
   Claude Code lanes only. For `agy` the known limit stands: it has no documented way to start
   without the user's `~/.gemini/` and `~/.agents/skills`, so an `agy` lane inherits them, and
   doctor keeps listing them. ADR 0017 is otherwise unchanged (points 1 to 3 and 5 still
   govern the files in the worktree), and its text is not edited.
7. **Operator-run lanes are not touched.** A `hyp claim --self` lane is the operator's own
   session, with the operator's own config and login. None of this applies to it.

## Consequences

- A Claude lane starts from a clean slate: the user's hooks, allow rules, plugins, skills and
  MCP servers no longer reach it. A project that relied on one must put it in the repository,
  where ADR 0017 reviews it.
- The owner does one setup step per host, `claude setup-token` into a 0600 file, and a
  rotation or revocation is the same step again. Until then claims by Claude lanes refuse.
- Lane output counts against the account the token belongs to, as the user's own session
  does (ADR 0013).
- `docs/adapter.md` still says a private config directory is "not built yet", and stays true
  until the slice that builds it changes the contract and the code in one PR.
- `.claude.json` seeding depends on Claude Code's file format. If a release changes it, a
  lane stops at a prompt and the stall is seen by the foreman as for any other prompt; the
  fix is in the seed, not a change to the user's config.
- `agy` lanes remain the known limit of ADR 0017 point 4.
