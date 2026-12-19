# 8. Hyperion may arm auto-merge on its own pull requests; the merge is GitHub's

- Status: accepted
- Date: 2026-12-13

## Context

Until now a person merged every pull request a lane opened (ADR 0002, ADR 0003): the App
holds no right to merge, and `docs/plan.md` has the owner approve and merge. For a project
whose own checks and review rules are strong, waiting for that click is the slowest step, and
the foreman can do nothing with a pull request that is green and approved. GitHub has a
feature for it: auto-merge, which merges a pull request by itself once every branch rule is
met. Turning it on is a request to GitHub about one pull request; the merge is then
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
  none, auto-merge is a merge with no person at all. It must also dismiss stale approvals
  when new commits are pushed, or require approval of the most recent push, because
  Hyperion may push to the branch after arming it (a woken lane pushes again, `hyp rebase`
  pushes a rebased branch): without that rule, an earlier approval and green checks could
  merge commits nobody reviewed. Hyperion does not rely on a push disarming auto-merge; the
  rule is the project's. `hyp doctor` reads these rules on the base branch and fails when
  one is missing, but it cannot make a project keep them.
  This repository opts in (`[merge] auto = "squash"`), and its `main` ruleset keeps the
  owner's approval in the loop: auto-merge waits for it, so the owner still decides every
  merge. The adapter reference lists the profile (`docs/adapter.md`, "A recommended profile").

## Consequences

- A pull request can merge with no further act by Hyperion or the owner once the project's
  rules are met. What the owner gives up is the habit of the click, not the rule: the same
  review and checks gate it. A push after arming is not looked at again by anyone unless
  the project's stale-approval rule asks for it.
- Auto-merge is refused by GitHub on a repository that does not allow it, or for a branch
  that is already mergeable; the command shows GitHub's message and changes nothing.
- The token this command mints holds contents write and pull requests write, which the
  installation already has (ADR 0003). Contents write is also what a direct merge needs, so
  the token could merge; Hyperion's code never calls a merge, and nothing but that code
  and the branch rules stand between the token and a merge.
- A project that opts in and later weakens its branch rules makes auto-merge weaker with it;
  that is a change to the project's settings, outside Hyperion's reach.
