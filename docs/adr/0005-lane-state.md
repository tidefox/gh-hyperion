# 5. A lane is a Lane value on the board; its files are the worktree's own, and its hooks hold no credential

- Status: proposed
- Date: 2026-12-12

## Context

Claiming gives an item a worktree, a harness session and a slot, and the foreman and the
hooks must find all three later, on a host that may have restarted. Something has to say
whether a lane is running, and the lane's own processes (the harness and its hooks) have to
find their project and item. Two facts shape this: the board is the one place every host and
the human can see (`docs/plan.md`, "Shape"), and a lane holds no GitHub credential
(ADRs 0003 and 0004).

## Decision

- **A lane is running while its item's Lane field on the board is set.** The value is the
  slot, "1" to `project.max_lanes`, and `hyp claim` takes the lowest free one. Status does not
  say whether a lane runs: an item In review or Needs you still holds its slot until
  `hyp lane done` clears the field. The limit, the pick and the path-overlap check all read
  this and nothing local.
- **A lane's own files live in the worktree, in `.hyperion/`,** which ignores itself with a
  `.gitignore` of `*`: the brief, the record (`lane.json`), the harness settings, the
  commit-msg hook. Hooks find their lane by walking up from the harness's directory to
  `lane.json`, so they need no environment that a resumed session might lose.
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
  `ci_seen`, `needs_you`, `review_requested`; and the planner's `plan`, `plan_fallback`, `shaped`,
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
- Removing environment variables does not remove a `gh` login on disk. Keeping a lane from
  reading it is the sandbox's job (ADR 0003), not the hooks'.
