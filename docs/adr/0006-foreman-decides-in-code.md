# 6. The foreman's decisions are Go; its script carries them out, and its reads are the App's

- Status: proposed
- Date: 2026-12-12

## Context

The foreman is the one long-running piece (`docs/plan.md`, "Agents never wait"). It must wake
lanes, ask a human, and close lanes, without ever hanging, spamming an issue, or advancing a
human gate. It is a Rex Lua script, and Lua here can only be syntax-checked: a branch in it
ships untested. It also reads pull requests and writes issue lines, so it needs a GitHub
identity, and ADR 0003 gives that to the App and keeps it away from lanes.

## Decision

- **Every decision is Go.** `hyp tick` returns, for one lane, an action and an ordered list of
  ops (a `hyp` command from a short list, keys or text for the pane, a session reopen, a pane
  close). `rex/foreman.lua` captures panes and runs the ops in order, stopping at the first
  failure. It holds no state, refuses any op not in its list or naming a merge, and has no
  branch that decides.
- **Waits are one pass.** `hyp watch` looks once and returns pending, green, red, no-start,
  deadline, merged or closed; the tick is the loop. Deadlines run from the push of the head
  commit, which `hyp push` journals, so a push after a red wake gets a fresh budget.
- **Retries are counted in the journal** (2 wakes per failure kind per item, since the latest
  claim) and only kinds the agent can fix are woken; any other kind, and any kind nobody
  listed, goes to a human.
- **A human gate is absolute in code:** an item under a `gates.human` label is never moved to
  In review by the foreman; green CI hands it to a person. Nothing in the foreman merges.
- **Reads and issue lines are the App's** (checks, statuses, pull requests read; issues
  write), minted per act for one repository. Without an App, the board's user token does the
  same; a configured App that fails is an error, never a fallback.
- **The state of a lane is read from outside:** hooks' heartbeat, a hash of the pane, GitHub.
  The agent's own claim is never an input.

## Consequences

- A new foreman behaviour is a change to `internal/foreman` with a table test, not to Lua.
- The ops list is a contract between `hyp tick` and the script; adding an op kind changes both.
- Checks are read with GraphQL, whose `isRequired` shows branch protection without an
  administration right; the queries were checked against GitHub's published schema, not a live
  repository.
- Requesting a named reviewer needs a login the adapter does not hold; In review plus one line
  on the issue is the v1 request.
