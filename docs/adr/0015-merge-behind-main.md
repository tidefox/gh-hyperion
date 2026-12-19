# 15. A green pull request merges behind main without a rerun; main's own CI is the net

- Status: accepted
- Date: 2026-12-17

## Context

The `main` ruleset required a branch to be up to date with `main` before it merged
(`strict_required_status_checks_policy`). With several lanes open, each merge put every other
pull request out of date: each was rebased, pushed and run through CI again, and with stale
approvals dismissed on push (ADR 0002), the owner could be asked to approve it again. With
four lanes the last pull request ran CI up to four times for one change, and the waiting was
chained. Squash merging would not help: the rule is about the base, not the merge method. A
merge queue would test pull requests together, but GitHub offers it only to organization
repositories, and this one belongs to a user.

## Decision

- **The ruleset no longer requires a branch to be up to date.** A pull request whose required
  checks passed on its own head merges, by rebase, onto the current `main`. GitHub still
  refuses a rebase that conflicts; only a real conflict needs `hyp rebase`.
- **The net is after the merge, not before.** CI runs on every push to `main`. Two pull
  requests that each pass but break together show up there, and the fix is a new pull
  request. Three things keep that rare and cheap: lanes whose predicted paths overlap do not
  run together; the owner reviews every merge; and once weekly releases exist, the host runs
  a tagged release, not `main`, so a red `main` never reaches the foreman.
- `scripts/repo-settings.sh` checks that the setting is off, and the ruleset file says so.

## Consequences

- One CI run per pull request head, and one on `main` per merge, instead of one per rebase.
- `main` can go red for a while after a merge that never ran against it. The owner looks at
  `main`'s CI after merging a batch, and a red `main` is fixed before the next tag.
- If the repository moves to an organization, a merge queue replaces this decision: it keeps
  one run per pull request and tests the combination before the merge.
