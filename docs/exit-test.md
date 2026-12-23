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
4. At least one lane slot is free and the foreman (`hyp foreman run`) is started against the
   project with claiming on (the default); it claims from Ready on its first tick, without
   needing an earlier lane to merge first. The runs recorded below are older, and ran their
   lanes in panes.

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
   `$XDG_STATE_HOME/hyperion/<project>/<item>.jsonl` (and any relevant lines of `foreman.log`
   in the same directory, which the foreman appends to itself; no redirect is needed)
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

## Run 2

**Status:** complete — **pass** (5 of 5).

| Field | Value |
|---|---|
| Date (UTC) | `2026-12-18` |
| Project | redacted (real project; item size `M`, class `routine`) |
| Harness / model | `agy` / `gemini-4-neon-high` (`model_class: pinned`) |
| Foreman | started with no lanes running, `plan=false`, `max_claims=1`, `interval=60` |
| Turns / wakes / CI attempts | `1` turn, `0` wakes, `1` CI attempt |
| Claim to merge | `13m20s` (`23:06:34Z` to `23:19:54Z`) |
| Claim to close | `14m14s` (`23:06:34Z` to `23:20:48Z`) |
| Overall verdict | **pass** |

Fixed since Run 1: the foreman arms auto-merge right after a lane's pull request opens, and it
claims from Ready on start when a lane slot is free, so this run needed no earlier lane to merge.

### Pass bar verdict

| Criterion | Result | Notes |
|---|---|---|
| Foreman claims from Ready, opens lane, lane works without operator input | **pass** | Claimed on its first tick (`23:06:34Z`, `23:06:30Z` in journal), 20 s after start with no lanes running; worked 1 turn with 0 wakes and no operator input. |
| `verify` and `pre_pr` pass; PR opens as App with valid attribution | **pass** | Lane ended its turn; foreman ran `hyp push` at `23:17:39Z` (`pre_pr` passed in 46 s); PR opened at `23:18:14Z` as the App with a conventional title and valid `Assisted-by` attribution. |
| Auto-merge armed; CI goes green (or lane self-heals red CI); PR merges | **pass** | Auto-merge (rebase) armed at `23:18:28Z`, 14 s after the PR opened; all 6 checks green on attempt 1 by `23:19:50Z`; GitHub merged at `23:19:54Z` (merged by the App's armed auto-merge, not by a person). |
| Foreman closes lane: worktree removed, board item Done, journal closed | **pass** | Foreman moved the item to Done (`23:20:42Z`), ran `hyp lane done` (`23:20:44Z`, worktree removed, branch deleted, journal `close` at `23:20:48Z`) and closed the pane (`23:20:51Z`). |
| Operator's only actions are required project approvals | **pass** | One touch: the owner's required approval at `23:19:15Z`. |

### Timings

Elapsed times are measured from `23:06:34Z` (foreman `claimed`; journal `claim` at
`23:06:30Z`).

| Milestone | Timestamp (UTC) | Elapsed from claim |
|---|---|---|
| Foreman started (0 lanes) | `23:06:14Z` | `-0m20s` |
| Claim (`claim` in journal / foreman `claimed`) | `23:06:30Z` / `23:06:34Z` | `0m00s` |
| Lane's last commit | `23:14:54Z` | `8m20s` |
| Foreman sees the turn ended; starts `hyp push` (`pre_pr`) | `23:17:39Z` | `11m05s` |
| PR opened as the App (`push` in journal) | `23:18:14Z` (`23:18:19Z`) | `11m40s` |
| Auto-merge armed (`automerge` in journal) | `23:18:28Z` | `11m54s` |
| Owner approved PR (required approval) | `23:19:15Z` | `12m41s` |
| CI green (6/6 checks, attempt 1) | `23:19:50Z` | `13m16s` |
| GitHub merged PR (auto-merge, rebase) | `23:19:54Z` | `13m20s` |
| Foreman closes lane (board Done, `hyp lane done`, journal `close`, pane closed) | `23:20:42Z`–`23:20:51Z` (`close` `23:20:48Z`) | `14m14s` (`14m17s` pane) |

### Journal excerpt (redacted)

```jsonl
{"time":"2026-12-18T23:06:30.800703207Z","kind":"claim","fields":{"attended":false,"base":"origin/main","branch":"feat/<redacted-slug>","harness":"agy","lane":"1","model":"gemini-4-neon-high","model_class":"pinned","ref":"acme/widgets#<issue>"}}
{"time":"2026-12-18T23:18:19.876649413Z","kind":"push","fields":{"branch":"feat/<redacted-slug>","pr":"<pr>","reviewers":["<owner>"],"sha":"<redacted-sha>","tier":"owner"}}
{"time":"2026-12-18T23:18:28.870225677Z","kind":"automerge","fields":{"method":"rebase","pr":"<pr>"}}
{"time":"2026-12-18T23:20:48.122462881Z","kind":"close","fields":{"branch":"feat/<redacted-slug>","branch_deleted":true,"ci_attempts":1,"forced":false,"harness":"agy","status":"Done","turns":1,"wakes":0}}
```

Foreman log (`23:06Z`–`23:21Z`):

```text
2026-12-18T23:06:14Z foreman: started: 0 lanes on the board, 0 claimed on this host; interval 60s, max 1 claims
2026-12-18T23:06:34Z foreman: claimed: { "branch": "feat/<redacted-slug>", "harness": "agy", "item": "<item-id>", "lane": "1", "ref": "acme/widgets#<issue>" } (1 of 1 claims used)
2026-12-18T23:06:34Z foreman: claim budget reached (1 of 1 claims used); claiming nothing more in this run (running lanes go on)
2026-12-18T23:17:39Z foreman: <item-id> acme/widgets#<issue> push  - the lane ended its turn with commits that are not pushed
2026-12-18T23:17:39Z foreman:   op 1: hyp push -C /path/to/acme-widgets-<redacted-slug>
2026-12-18T23:18:25Z foreman: <item-id> acme/widgets#<issue> automerge  - pull request #<pr> opened with merge.auto = rebase: arming auto-merge
2026-12-18T23:18:25Z foreman:   op 1: hyp automerge -C /path/to/acme-widgets --item <item-id> <pr>
2026-12-18T23:18:28Z foreman:   automerge: acme/widgets#<pr>: auto-merge is on (rebase); GitHub merges it once the branch rules are met
2026-12-18T23:20:42Z foreman: <item-id> acme/widgets#<issue> close  - #<pr> is merged
2026-12-18T23:20:42Z foreman:   op 1: hyp board move -C /path/to/acme-widgets <item-id> Done
2026-12-18T23:20:44Z foreman:   op 2: hyp lane done -C /path/to/acme-widgets <item-id>
2026-12-18T23:20:51Z foreman:   op 3: close_pane
```

### Manual touches and findings

| Timestamp (UTC) | Action | Required approval? | Finding / Inbox item |
|---|---|---|---|
| `23:19:15Z` | Owner approved pull request | yes | — |

Findings that cost no touch:

- **Turn-end detection takes up to about 1.5 minutes.** An `agy` lane has no turn-end hook, so
  the foreman waits for the pane to sit still at the idle prompt for 30 s and sees it on its next
  60 s tick: `2m45s` passed from the lane's last commit to `hyp push`, part of it the agent's own
  summary. A shorter `interval` (for example 20 s) cuts the wait at little cost.
- **`pre_pr` took 46 s** of the push, re-running the tests the lane had run; the GitHub calls
  were a few seconds.
- **The diff strayed outside the predicted paths:** the lane changed two files it had not
  predicted (a move of a function into a predicted file, and wiring a new check into an
  existing one), and said so in its summary. No path check refused it.
- **The foreman's log went to its standard output** (the `rex do` output); nothing was appended
  to `foreman.log` in the state directory during this run.
  The foreman now appends its log to that file itself (`docs/adapter.md`, "The foreman").
