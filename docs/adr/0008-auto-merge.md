# 8. Hyperion may arm auto-merge on its own pull requests; the merge is GitHub's

- Status: proposed
- Date: 2026-12-13

## Context

Until now a person merged every pull request a lane opened (ADR 0002, ADR 0003): the App
holds no right to merge, and `docs/plan.md` has the owner approve and merge. For a project
whose own checks and review rules are strong, waiting for that click is the slowest step, and
the foreman can do nothing with a pull request that is green and approved. GitHub has a
feature for it: auto-merge, which merges a pull request by itself once every branch rule is
met. Turning it on needs only that the App may write pull requests; the merge is then
GitHub's act, made under the project's rules, not Hyperion's.

## Decision

- **Opt-in, per project, in the adapter.** `[merge] auto = "squash" | "merge" | "rebase"`
  names the method; absent or empty is off, and `hyp automerge` refuses and names the key. A
  lane, a worktree or an agent cannot turn it on: the key is read from GitHub, from
  `.hyperion.toml` on the repository's default branch through the contents API, and never
  from a directory the caller names with `-C`, a worktree or the project's checkout, all of
  which an agent can write. To turn it on, a change must land on the default branch, past
  the project's own review. A default branch with no adapter means off.
- **Hyperion arms, GitHub merges.** `hyp automerge <pr>` calls `enablePullRequestAutoMerge`
  as the App with a token for that repository (contents and pull requests write, metadata
  read), revoked at once. Hyperion never calls a merge itself, never approves, and never
  changes a branch rule. GitHub merges only when the project's required checks and reviews
  are met.
- **Only the App's own pull requests.** The pull request must be open, its head in the same
  repository (not a fork) and its author the App (`<app_slug>[bot]`, or a Bot of that slug).
  A person's pull request, or a fork's, is never armed.
- **The owner's rules keep a person in the loop.** A project that sets `merge.auto` must
  have required reviews or code owners, and required checks, on its default branch; with
  none, auto-merge is a merge with no person at all. `hyp` cannot check that, and the
  adapter reference says so. This repository does not opt in: its owner merges.

## Consequences

- A pull request can merge with no further act by Hyperion or the owner once the project's
  rules are met. What the owner gives up is the habit of the click, not the rule: the same
  review and checks gate it, and a new push or a dismissed review disarms it as for any
  auto-merge.
- Auto-merge is refused by GitHub on a repository that does not allow it, or for a branch
  that is already mergeable; the command shows GitHub's message and changes nothing.
- The App's installation needs pull requests write, which ADR 0003 already grants. It needs
  no new permission and no merge right.
- A project that opts in and later weakens its branch rules makes auto-merge weaker with it;
  that is a change to the project's settings, outside Hyperion's reach.
