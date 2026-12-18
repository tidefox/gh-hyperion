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
4. At least one lane slot is free and the foreman (`rex/foreman.lua`) is started against the
   project with `claim=true` (the default); it claims from Ready on its first tick, without
   needing an earlier lane to merge first.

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

## Run 1

**Status:** complete — **fail** (one root cause: auto-merge was not armed).

| Field | Value |
|---|---|
| Date (UTC) | `2026-12-18` |
| Project | redacted (real project; small low-risk item, size `S`) |
| Harness / model | `agy` / `gemini-4-neon-high` (`model_class: pinned`) |
| Turns / wakes / CI attempts | `1` turn, `0` wakes, `1` CI attempt |
| Claim to merge | `13m54s` (`17:04:55Z` to `17:18:49Z`) |
| Claim to close | `14m38s` (`17:04:55Z` to `17:19:33Z`) |
| Overall verdict | **fail** (3 of 5 pass; 2 fail from one cause) |

### Pass bar verdict

| Criterion | Result | Notes |
|---|---|---|
| Foreman claims from Ready, opens lane, lane works without operator input | **pass** | Claimed automatically into lane 2 at `17:04:55Z` (`17:04:50Z` in journal) after the previous lane merged; worked 1 turn with 0 wakes and no operator input. |
| `verify` and `pre_pr` pass; PR opens as App with valid attribution | **pass** | Lane ended its turn at `17:13:24Z`; foreman ran `hyp push` (`pre_pr` passed); PR opened at `17:13:58Z` as the App (`17:14:05Z` in journal) with valid `Assisted-by` attribution. |
| Auto-merge armed; CI goes green (or lane self-heals red CI); PR merges | **fail** | All 6 CI checks went green on the first attempt by `17:15:11Z` (attribution check included), but auto-merge was never armed because nothing in `hyp push` or the foreman arms it; the owner merged by hand. |
| Foreman closes lane: worktree removed, board item Done, journal closed | **pass** | After merge, foreman moved the board item to Done (`17:19:27Z`), ran `hyp lane done` (`17:19:30Z`, worktree removed, branch deleted, journal `close` at `17:19:33Z`), closed the pane (`17:19:35Z`), and confirmed nothing else was Ready (`17:19:42Z`). |
| Operator's only actions are required project approvals | **fail** | One manual touch beyond the required approval: the manual rebase merge at `17:18:49Z`, caused by auto-merge not being armed. |

### Timings

Elapsed times are measured from `17:04:55Z` (foreman claim logged and lane opened; journal
`claim` timestamp `17:04:50Z`).

| Milestone | Timestamp (UTC) | Elapsed from claim |
|---|---|---|
| Claim (`claim` in journal / foreman `claimed`) | `17:04:50Z` / `17:04:55Z` | `0m00s` |
| Lane turn ended; foreman starts `hyp push` (`pre_pr`) | `17:13:24Z` | `8m29s` |
| PR opened as the App (`push` in journal) | `17:13:58Z` (`17:14:05Z`) | `9m03s` (`9m10s`) |
| Auto-merge armed | _not armed_ | — |
| CI green (6/6 checks, attempt 1) | `17:15:11Z` | `10m16s` |
| Owner approved PR (required approval) | `17:18:43Z` | `13m48s` |
| Owner merged PR by hand (rebase) | `17:18:49Z` | `13m54s` |
| Foreman closes lane (board Done, `hyp lane done`, journal `close`, pane closed) | `17:19:27Z`–`17:19:35Z` (`close` `17:19:33Z`) | `14m38s` (`14m40s` pane) |

### Journal excerpt (redacted)

Lane journal (`$XDG_STATE_HOME/hyperion/<project>/<item>.jsonl`):

```jsonl
{"time":"2026-12-18T17:04:50.189531559Z","kind":"claim","fields":{"attended":false,"base":"origin/main","branch":"test/<redacted-slug>","harness":"agy","lane":"2","model":"gemini-4-neon-high","model_class":"pinned","ref":"acme/widgets#<issue>","session":"<redacted-session>","size":"S","worktree":"/path/to/acme-widgets-<redacted-slug>"}}
{"time":"2026-12-18T17:14:05.066726689Z","kind":"push","fields":{"branch":"test/<redacted-slug>","pr":0,"reviewers":["<owner>"],"sha":"<redacted-sha>","tier":"owner","url":"https://github.com/acme/widgets/pull/<pr>"}}
{"time":"2026-12-18T17:19:33.721988564Z","kind":"close","fields":{"branch":"test/<redacted-slug>","branch_deleted":true,"ci_attempts":1,"forced":false,"harness":"agy","model":"gemini-4-neon-high","model_class":"pinned","status":"Done","turns":1,"wakes":0,"worktree":"/path/to/acme-widgets-<redacted-slug>"}}
```

Foreman log (`$XDG_STATE_HOME/hyperion/<project>/foreman.log`, `17:04Z`–`17:20Z`):

```text
2026-12-18T17:04:55Z foreman: claimed: { "block_id": "<block-id>", "branch": "test/<redacted-slug>", "harness": "agy", "item": "<item-id>", "lane": "2", "ref": "acme/widgets#<issue>", "window_id": "<window-id>", "worktree": "/path/to/acme-widgets-<redacted-slug>" }
2026-12-18T17:13:24Z foreman: <item-id> acme/widgets#<issue> push  - the lane ended its turn with commits that are not pushed
2026-12-18T17:13:24Z foreman:   op 1: hyp push -C /path/to/acme-widgets-<redacted-slug>
2026-12-18T17:19:27Z foreman: <item-id> acme/widgets#<issue> close  - #<pr> is merged
2026-12-18T17:19:27Z foreman:   op 1: hyp board move -C /path/to/acme-widgets <item-id> Done
2026-12-18T17:19:30Z foreman:   op 2: hyp lane done -C /path/to/acme-widgets <item-id>
2026-12-18T17:19:35Z foreman:   op 3: close_pane
2026-12-18T17:19:42Z foreman: nothing claimed: Error: claim: nothing to claim: no item is Ready
```

### Manual touches and findings

| Timestamp (UTC) | Action | Required approval? | Finding / Inbox item |
|---|---|---|---|
| `17:18:43Z` | Owner approved pull request | yes | — |
| `17:18:49Z` | Owner merged pull request by hand (rebase) because auto-merge was not armed | no | `PVTI_lAHOCVZn7s4Bky6nzhS0qb8` — `feat(foreman): arm auto-merge after a lane's pull request opens` |
