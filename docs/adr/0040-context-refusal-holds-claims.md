# 40. A refused agent-context check holds claims and leaves the item Ready

- Status: accepted
- Date: 2026-12-26

## Context

ADR 0017 ruling 5 moves the item to Needs you when provenance does not hold. The check reads
the project, not the item, so one untrusted file refuses every claim. The foreman tried the next
Ready item on each tick and moved them to Needs you one after another, and each had to be moved
back by hand once the file was trusted.

## Decision

- **A refusal changes no item.** It stays Ready, with no Needs you comment, whether provenance
  does not hold or the base's files differ from the default branch's.
- **The refusal is the project's.** It is kept in the state directory until a check passes, and
  `hyp status`, `hyp brief --me` and the foreman's log show it.
- **The foreman claims nothing while it holds.** It checks again once the default branch has
  moved, and every ten minutes besides. Running lanes go on.
- **A check that could not be made still refuses** the claim, and clears no refusal.

This supersedes the sentence of ADR 0017 ruling 5 that moves the item to Needs you. The rest of
ADR 0017 stands.

## Consequences

- Nothing on the board says that claims wait; the operator sees it in `hyp status`, the brief
  or the log.
- The refusal is per host, as the state directory is. Another host finds it by its own check.
- `hyp status` shows the last check's answer with its age. With no foreman running and no
  claim tried, it can still show a file that has since been trusted.
