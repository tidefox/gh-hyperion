# 28. A failure wake starts a fresh session

- Status: accepted
- Date: 2026-12-22

## Context

A woken lane had its wake typed into the live session, or its session resumed. Both keep the
whole failed transcript in context, usually after the prompt cache has expired, so it is paid
for again, and they anchor the model on its mistake. Escalation already starts a fresh session.

## Decision

- **Fresh on failure.** A Claude lane woken for a failure (red CI, a conflict, a failed verify
  or pre_pr, a reviewer's requested changes or blocking findings) has its pane closed and its
  harness reopened with a new session ID. The first prompt names the brief and carries a short
  failure note that code builds from the journal, CI and git, capped at 8000 bytes.
- **Command output is data.** The note holds the end of what a command or job printed, fenced
  and marked as data, with control characters removed. It goes into the harness's arguments,
  never typed into a pane.
- **Resume when a turn was cut off, not failed.** A pane that died mid-turn, and a lane parked
  on a usage limit whose reset has passed, resume their session. A choke nudge (`status?`) is
  not a wake and is typed into the live session.
- **agy stays in place.** It cannot be reopened, so it is woken as before, and the plan says so.

## Consequences

- What the earlier session learned and did not commit to the branch or the brief is lost.
  Uncommitted changes stay in the worktree.
- A wake costs a fresh read of the brief and code instead of the failed transcript.
- The foreman rotates the lane's session ID before the reopen (`hyp lane fresh-session`), so a
  later resume reaches the new session.
- Wake budgets and the escalation path are unchanged.
