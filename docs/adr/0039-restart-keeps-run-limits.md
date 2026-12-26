# 39. A restart by the UI keeps the run's limits

- Status: accepted
- Date: 2026-12-26

## Context

ADR 0037 lets the UI that bare `hyp` opened restart a foreman that ended without a stop, with no
`--until`, `--for` or `--max-claims`. A capped run that crashed came back uncapped.

## Decision

- **The run lock keeps the run's limits:** its end time, its claim limit, the claims made against
  that limit, and whether it claims at all.
- **The UI's restart keeps them.** It passes the end time, and as the limit the claims that are
  left. With none left, or after `--claim=false`, the new run claims nothing and watches its
  lanes. Past the end time it starts none, as before.
- **A bare `hyp` still takes no limit from the last run** (ADR 0036).

This supersedes the consequence of ADR 0037 that a restarted foreman takes no limit. The rest of
ADR 0037 stands.

## Consequences

- A run restarted with no claim left no longer names its old limit: it says that it claims
  nothing.
- A foreman that dies between a claim and its record is allowed that one claim again.
