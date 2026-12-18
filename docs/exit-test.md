# The exit test

Hyperion is proven step by step in unit tests and attended runs, but the system's real bar is
one end-to-end, hands-off run on a real project: one small, low-risk item moving from Ready to
Done under the foreman without a person steering it.

Reports recorded here stay generic. Never name a real project, host, repository, file path,
issue number or pull request number from another repository; redact them to placeholders (or
`acme-widgets`) and run `scripts/scrub.sh` before committing or pushing.

## Preconditions

Before starting a run:

1. The host passes `hyp doctor` for the target project.
2. `.hyperion.toml` configures `commands.verify`, `commands.pre_pr` and `merge.auto`.
3. The project's board has one small, low-risk item in Ready that satisfies the Ready contract
   and carries no human gate (`gates.human`).
4. At least one lane slot is free and the foreman (`rex/foreman.lua`) is running against the
   project.

## Pass bar

All five lines must pass on the same run:

- [ ] **Claim and work:** the foreman claims the item from Ready by itself, opens the lane, and
  the lane works without operator input.
- [ ] **Verify, pre-PR and push:** `commands.verify` and `commands.pre_pr` pass; the pull
  request opens as the GitHub App with the required attribution trailer (`Assisted-by`) and no
  `Signed-off-by`.
- [ ] **Auto-merge, CI and merge:** auto-merge is armed; CI goes green (or the lane fixes a red
  run by itself); the pull request merges.
- [ ] **Lane close:** the foreman closes the lane: worktree removed, board item moved to Done,
  and the journal closed.
- [ ] **Operator touches:** the operator's only actions are approvals the project requires.

## Recording a run

After the run finishes (or stops on a failure):

1. **Journal excerpt:** copy the relevant lines from
   `$XDG_STATE_HOME/hyperion/<project>/<item>.jsonl` (and any relevant `foreman.log` lines)
   and redact project, repository, branch, worktree, item ID, issue/PR numbers and host names.
2. **Timings:** record UTC timestamps and elapsed time from `claim` through `push`, CI green,
   merge and `close`.
3. **Manual touches:** list every human action during the run, including required approvals.
   Any touch that is not a required project approval is a finding: file it as an Inbox item on
   the `gh-hyperion` board and list the item in the report.
4. **Verdict:** mark each line of the pass bar `pass` or `fail`, then run `scripts/scrub.sh`.

---

## Run 1 (pending)

**Status:** pending — real hands-off run not yet executed.

| Field | Value |
|---|---|
| Date (UTC) | _TBD_ |
| Project | _redacted (real project; small low-risk item)_ |
| Harness / model | _TBD_ |
| Overall verdict | _pending_ |

### Pass bar verdict

| Criterion | Result | Notes |
|---|---|---|
| Foreman claims from Ready, opens lane, lane works without operator input | pending | |
| `verify` and `pre_pr` pass; PR opens as App with valid attribution | pending | |
| Auto-merge armed; CI goes green (or lane self-heals red CI); PR merges | pending | |
| Foreman closes lane: worktree removed, board item Done, journal closed | pending | |
| Operator's only actions are required project approvals | pending | |

### Timings

| Milestone | Timestamp (UTC) | Elapsed from claim |
|---|---|---|
| Claim (`claim`) | _TBD_ | `0m00s` |
| First push / PR open (`push`) | _TBD_ | _TBD_ |
| Auto-merge armed | _TBD_ | _TBD_ |
| CI green | _TBD_ | _TBD_ |
| PR merged | _TBD_ | _TBD_ |
| Lane closed (`close`) | _TBD_ | _TBD_ |

### Journal excerpt (redacted)

```jsonl
# Paste redacted entries from $XDG_STATE_HOME/hyperion/<project>/<item>.jsonl after the run.
```

### Manual touches and findings

| Timestamp (UTC) | Action | Required approval? | Finding / Inbox item |
|---|---|---|---|
| _TBD_ | _none recorded yet_ | — | — |
