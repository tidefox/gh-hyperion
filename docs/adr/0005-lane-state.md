# 5. A lane is a Lane value on the board; its files are the worktree's own, and its hooks hold no credential

- Status: accepted
- Date: 2026-12-12

## Context

Claiming gives an item a worktree, a harness session and a slot, and the foreman and the
hooks must find all three later, on a host that may have restarted. Something has to say
whether a lane is running, and the lane's own processes (the harness and its hooks) have to
find their project and item, without trusting anything the agent can write. Two facts shape this: the board is the one place every host and
the human can see (`docs/plan.md`, "Shape"), and a lane holds no GitHub credential
(ADRs 0003 and 0004).

## Decision

- **A lane is running while its item's Lane field on the board is set.** The value is the
  slot, "1" to `project.max_lanes`, and `hyp claim` takes the lowest free one. Status does not
  say whether a lane runs: an item In review or Needs you still holds its slot until
  `hyp lane done` clears the field. The limit, the pick and the path-overlap check all read
  this and nothing local.
- **Nothing that constrains a lane is read from its worktree.** The agent controls every
  file there, so a lane's record (`<item>.lane.json`: project, item, the project's main
  checkout as `root`, worktree, session, the launch command and the variables to remove) and
  the harness settings that install its hooks (`<item>.settings.json`) live in the state
  directory beside the journal, mode 0600, outside every worktree. The Stop hook reads the
  adapter from `root`, not the worktree, and runs `commands.verify` in the worktree. A hook
  gets its project and item on its command line, from the settings file; without them it
  finds its lane by worktree among the records. A verify that cannot read its record fails
  the lane. `lane.lua` reopens a lane from `hyp lane record`, which reads the same record.
  `hyp lane done` removes both files.
- **The worktree's `.hyperion/` holds what the agent reads:** the brief, a copy of the
  record (`lane.json`, informational) and the commit-msg hook. The hook stays there because
  it is not a guard: CI's `attribution` check fails a pull request whose commits lack the
  trailer, however the hook was bypassed. `hyp brief` does not write through a symlink there.
  The state directory belongs to the same user as the agent, so keeping the agent out of it
  is the sandbox's job (ADR 0003); this decision removes the edit from inside the worktree.
- **Hooks that the harness runs hold no credential and cannot get one.** `hyp hook` reads the
  lane record and the journal and writes the journal and the heartbeat. It imports nothing
  that opens the board or mints an App token, and a test keeps those packages out of its
  dependencies. The harness is started with the credential variables removed from its
  environment.
- **The worktree's commit-msg hook is installed per worktree** (`extensions.worktreeConfig`
  and a worktree-level `core.hooksPath`), never in the shared hooks directory, and it chains to the
  project's own hooks.
- **Journal entry kinds are a vocabulary** (`claim`, `claim_aborted`, `verify_failed`,
  `verify_passed`, `failure`, `wake`, `close`, and the foreman's `push`, `push_failed`,
  `pre_pr_failed`, `rebase`, `rebase_failed`, `ci_seen`, `needs_you`, `review_requested`; and the planner's `plan`, `plan_fallback`, `shaped`,
  `plan_held`, which lanes do not read): the brief, the Stop hook's try count and the
  foreman's retry budget and deadlines read them, so renaming one changes behaviour.

## Consequences

- Two hosts share one view of occupancy, but a host only has records for the lanes it
  claimed. `lane done` for a lane another host holds needs `--force`, which frees the slot and
  touches no worktree.
- A board with no Lane field cannot run lanes; the claim says so before it changes anything.
- A claim that dies between "Lane set" and "worktree removed" leaves a slot held. The
  remedy is `hyp lane done` (re-runnable), or clearing the field by hand.
- `extensions.worktreeConfig` is a repository-wide setting that every worktree then reads;
  a repository that already depends on `core.bare` or `core.worktree` in its shared config
  needs to move them to `config.worktree` first.
- A lane claimed before records moved to the state directory has no record there: its hooks
  fail a verify, and `lane.lua` cannot reopen it. Claim it again (`hyp lane done --force`
  first).
- A branch that changes `.hyperion.toml` is verified by the adapter on the main checkout, not
  its own, until the change is merged there.
- Removing environment variables does not remove a `gh` login on disk. Keeping a lane from
  reading it is the sandbox's job (ADR 0003), not the hooks'.
