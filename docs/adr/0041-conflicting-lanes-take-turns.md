# 41. Lanes that conflict in the same files take turns, and claims wait

- Status: accepted
- Date: 2026-12-26

## Context

With several lanes editing the same files, a lane resolved its conflict and, before its pull
request merged, work that began later merged first and changed the same file again. In one run
three lanes each used their two conflict wakes this way and went to Needs you. The claim check
cannot see it: the file was in no item's `paths`, and an item that has not begun has changed
nothing.

## Decision

- **One lane at a time.** Of the lanes whose pull requests conflict in a file they share, one is
  woken. A lane already woken goes first, then the one claimed first. The next is woken when that
  one has merged, closed or gone to Needs you. Lanes in other files do not wait. Files that are
  not yet known count as shared.
- **The base is fetched again.** The first `hyp rebase --for-conflict` is not held, since it
  finds the files. A lane that waited rebases again when its turn comes, so that it resolves
  against the base as it is then.
- **No new claim** while a lane has a conflict to resolve, is resolving one, or its resolved pull
  request waits for CI or the merge.
- **Both waits end after one hour**: counted from the lane's latest conflict wake, or, for a lane
  not woken, from when another began to wait for it. An hour covers a turn and CI; a pull request
  that waits longer is waiting for a person.
- A held, parked or operator-run lane, and one in Needs you, holds nobody.
- All of it is read from the journals and the last reading of each pull request, so `hyp tick`,
  `hyp status` and the foreman agree, and a restart forgets nothing.

Turned down:

- **More conflict wakes.** It spends quota on the same race.
- **Predicting the files at the claim.** The file was in no item's `paths`.
- **Waiting with no end.** One unapproved pull request would stop the project.
- **A setting for the wait.** Nothing yet shows that projects need different ones.
- **Stopping claims only for items whose paths overlap.** The same blind spot as the claim check.

## Consequences

- Claims stop for up to an hour per conflicting lane, also for items that would not have collided.
- A lane is ordered only once its conflict is seen. One claimed earlier whose pull request GitHub
  has not yet judged may be passed, and an item can be claimed between a merge and the rebase
  that finds the conflict it caused.
- Only this host's lanes are ordered (ADR 0019).
- `hyp claim` by hand does not wait, as with a red default branch.
