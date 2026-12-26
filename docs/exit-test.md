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
   needing an earlier lane to merge first. Runs 1 and 2 below are older, and ran their lanes
   in panes.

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
   `~/.hyperion/state/<project>/<item>.jsonl` (and any relevant lines of `foreman.log`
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

## Batch run: the Go foreman

**Status:** complete — **pass**. One foreman, `hyp foreman run`, took ten items from Ready to Done
with headless lanes. This is a batch on this repository, written afterwards from the journals,
`foreman.log` and the pull requests, so its issue and pull request numbers are this repository's
own. It was planned as a condition for removing Rex; the owner waived that condition, and Rex was
removed before this was written.

| Field | Value |
|---|---|
| Date (UTC) | `2026-12-23`, `16:06:50Z` (start) to `18:52:45Z` (last close) |
| Harness / model | `claude`, headless / `claude-sonnet-5-6`, effort `medium` (`model_class: pinned`) |
| Foreman | `interval=60`; one lane until `16:53Z`, then four |
| Items | 10: one `XS`, eight `S`, one `M`; all claimed with `attended: false` |
| Turns / wakes / CI attempts | per item: `1` headless turn, `0` wakes, `1` CI attempt |
| Cost reported by the harness | `$4.55` for the ten turns |

### What the run had to show

| Criterion | Result | Notes |
|---|---|---|
| Starts with one lane; more only after it closes cleanly | **pass** | #461 was claimed at one lane and closed at `16:41:03Z`. #463 followed, still at one lane. The foreman was restarted at four lanes at `16:53:11Z`. |
| At least three items from Ready to Done | **pass** | Ten. |
| One restart in the middle, no lane lost | **pass** | Stopped at `16:53:05Z` and started again at `16:53:11Z` with #463 open: its pull request was up and CI was running. The new process closed that lane at `17:01:33Z`. No agent turn was running at the time (see "Not shown"). |
| No act by hand but approvals | **pass** | Nine items needed only the owner's approval, and the App's armed auto-merge merged them. The tenth, #479, changed an agent-context file, so auto-merge was withheld by design and the owner merged it. |

### Timings

UTC, from the lane journals (claim, push, close) and GitHub (CI green, merge).

| Issue / PR | Size | Claim | Push | CI green | Merge | Close | Claim to close |
|---|---|---|---|---|---|---|---|
| #461 / #462 | S | `16:22:05` | `16:36:01` | `16:38:36` | `16:40:04` | `16:41:03` | `18m58s` |
| #463 / #464 | M | `16:41:42` | `16:52:55` | `16:55:25` | `17:01:16` | `17:01:33` | `19m51s` |
| #465 / #469 | S | `16:53:45` | `17:07:37` | `17:10:16` | `17:21:21` | `17:22:05` | `28m20s` |
| #466 / #470 | S | `16:54:20` | `17:07:46` | `17:09:47` | `17:21:28` | `17:22:35` | `28m15s` |
| #467 / #471 | S | `16:54:54` | `17:11:42` | `17:14:19` | `17:21:39` | `17:23:06` | `28m12s` |
| #468 / #472 | S | `17:02:21` | `17:12:43` | `17:14:52` | `17:21:49` | `17:24:55` | `22m34s` |
| #473 / #478 | S | `18:19:20` | `18:29:59` | `18:31:56` | `18:32:04` | `18:32:30` | `13m10s` |
| #474 / #476 | S | `18:19:53` | `18:26:13` | `18:28:23` | `18:29:22` | `18:30:09` | `10m16s` |
| #475 / #477 | XS | `18:20:25` | `18:26:14` | `18:28:38` | `18:29:32` | `18:30:40` | `10m15s` |
| #479 / #480 | S | `18:33:03` | `18:41:41` | `18:43:44` | `18:52:25` | `18:52:45` | `19m42s` |

### Manual touches

| Action | Required approval? | Finding |
|---|---|---|
| Owner approved each of the ten pull requests | yes | — |
| Owner merged #480 by hand | the merge is the owner's when auto-merge is withheld | — |
| Operator restarted the foreman twice (`16:53Z`, and `18:18Z` with no lane open) | no; the first is part of the run | — |

### Findings

- **The next item did not go as cleanly.** #481 (size `M`, effort `high`), after this batch, passed
  the 30-minute turn limit at `19:27:20Z` and was stopped. The foreman moved it to Needs you, did
  not wake it because its diff touched agent-context files, and a person reopened it.
- **A push that waits for a slot repeats its log lines.** With two pushes running, #467 waited from
  `17:03:28Z` to `17:07:56Z`, and the log planned the same push again on each tick.
- **Every push failed to set the tier:** the board's Tier field has no option `M`. #469 taught
  `hyp board setup` to add it, but setup has not been run on this board since.
- **Three lanes changed files they had not predicted** (#461, #465, #473). Nothing refused them.
- **Three lanes had one command refused** (#461, #466, #473): a `git restore` and two searches with
  a quoted pattern. Each went on without it.
- **`close` counts more turns than ran:** it says `2` or `3` where the journal has one
  `headless_turn`. The cause was not looked into.

### Not shown

- A restart while an agent turn is running: at the restart above, the only lane was waiting on CI.
- A wake: no lane in the batch had a red check, a conflict or a requested change.

## Hard kills

**Status:** complete — **pass**. The foreman, a lane's runner and its `claude` were ended with
`kill -9` in the middle of a turn. Each item still went from Ready to Done, with one claim, one
push and one pull request.

| Field | Value |
|---|---|
| Date (UTC) | `2026-12-26`, `05:33:34Z` (start) to `05:42:32Z` (end) |
| Project | `acme-widgets`, the test project; its CI is one short check |
| Hyperion | built from `77d1b5d` |
| Harness / model | `claude`, headless / `claude-sonnet-5-6`, effort `medium` (`model_class: pinned`) |
| Foreman | `interval=60`, one lane, `--plan=false` |
| Items | 4, all size `S`; one for each kill |
| Sandbox | off for kill 1, bubblewrap for kills 2 to 4 |

The operator ran a script that did the kills. It signalled a process only when its id and start
time were those in the lane's turn lock (for the foreman, those of the running `foreman run`), 6
seconds after it first saw the turn.

### What happened

| Kill | 3 s later | How the item went on |
|---|---|---|
| 1. The runner, no sandbox | `claude` alive | `claude` finished its turn alone, and its Stop hook ran `verify`. The foreman pushed on its next tick. No second turn was started. |
| 2. The foreman, sandboxed; then again with the pull request open | runner and `claude` alive | The turn went on. Each new foreman took the lane over: the first pushed it, the second closed it. |
| 3. The runner, sandboxed | nothing of the turn left | The sandbox ended `claude` with its runner. The foreman woke the lane (`choked`), which resumed its session and did the work. |
| 4. The foreman, the runner and `claude`, sandboxed | nothing of the turn left | A new foreman was started. It woke the lane, which resumed its session and did the work. |

### Counts and timings

UTC, from the lane journals (claim, push, close), the script (kill) and GitHub (CI green, merge).

| Kill | Claims / turns / wakes / pushes | Claim | Kill | Push | CI green | Merge | Close | Claim to close |
|---|---|---|---|---|---|---|---|---|
| 1 | 1 / 1 / 0 / 1 | `05:33:54` | `05:34:04` | `05:35:21` | `05:35:34` | `05:35:38` | `05:35:56` | `2m02s` |
| 2 | 1 / 1 / 0 / 1 | `05:36:22` | `05:36:32`, `05:37:20` | `05:37:19` | `05:37:39` | `05:37:43` | `05:37:58` | `1m36s` |
| 3 | 1 / 2 / 1 / 1 | `05:38:31` | `05:38:41` | `05:39:29` | `05:39:42` | `05:39:45` | `05:40:02` | `1m31s` |
| 4 | 1 / 2 / 1 / 1 | `05:40:39` | `05:40:49` | `05:41:55` | `05:42:09` | `05:42:13` | `05:42:27` | `1m48s` |

No item had more than one lane directory at a time. At the end no lane directory and no process
of a turn was left. The App opened all four pull requests, and its armed auto-merge merged them.

### Manual touches

The operator started the script. The script paused and resumed claims, turned the sandbox on after
kill 1, and started the foreman again after each time it killed it: nothing restarts a killed
foreman by itself.

### Findings

- **The cost of a killed turn is lost.** The runner records a turn's usage when the turn ends, so
  the turns of kills 1, 3 and 4 have none. `close` says so (`measured` is lower than `turns`), but
  the cost it gives is too low; for kill 1 it is `0`, although `claude` did the whole item.
- **A first attempt killed nothing.** The script took an item with a journal for one already used,
  and the planner had written a journal for each. Its four items went to Done as ordinary work.
  The fault was the script's.

### Not shown

- Hyperion ending a leftover `claude` (`leftover_ended`): in kill 1 it finished by itself before
  another turn was due, and in kills 3 and 4 the sandbox had ended it.
- Work half written at the kill: in kills 3 and 4 the lane had only read files.
- A kill during `verify`, a push or a rebase, and more than one lane at a time.
- A restart of the host.

## Several lanes editing the same files

**Status:** complete — **fail** for part 1, **pass** for part 2. Four lanes edited files that none
of their items predicted. Three of six items merged by themselves; the other three resolved their
conflict twice, were overtaken each time, and went to Needs you. Handed back one at a time, each
merged after one more wake. In part 2 a new turn ended the `claude` that a killed runner had left.

| Field | Value |
|---|---|
| Date (UTC) | `2026-12-26`; part 1 `07:20:23Z` to `07:48:38Z`, part 2 `08:46:05Z` to `08:50:20Z` |
| Project | `acme-widgets`, the test project; its CI is one short check |
| Hyperion | built from `77d1b5d` |
| Harness / model | `claude`, headless / `claude-sonnet-5-6`, effort `medium` (`model_class: pinned`) |
| Foreman | up to four lanes, `--plan=false`; `interval=60` in part 1, `10` in part 2 |
| Items | 8, all size `S`: six in part 1, two in part 2 |
| Sandbox | bubblewrap in part 1, off in part 2 |

Every item had to add a line at the top of `CHANGELOG.md`, and six of the eight a line to
`README.md`. No item named either file in its `paths`, so no claim could see the overlap. Two items
of part 1 also predicted the same source file.

### Part 1: what the conflicts cost

`Alone` is the state when the script stopped at `07:30:31Z`. `CI runs` are those on the pull
request: GitHub ran none for most pushes that conflicted.

| Item | Alone | Conflict wakes | Pushes | CI runs | Cost | Claim to close |
|---|---|---|---|---|---|---|
| A | merged | 0 | 1 | 1 | `$0.12` | `3m05s` |
| B | Needs you | 2, then 1 | 4 | 3 | `$0.42` | `21m31s` |
| C | Needs you | 2, then 1 | 4 | 3 | `$0.44` | `25m17s` |
| D | Needs you | 2, then 1 | 4 | 1 | `$0.44` | `26m52s` |
| E | merged | 0 | 1 | 1 | `$0.14` | `1m53s` |
| F | merged | 0 | 1 | 1 | `$0.12` | `1m36s` |

The six first turns cost `$0.77`, and the nine conflict wakes `$0.91`. Hyperion's own rebase was
tried before each wake and settled none of the conflicts: each was two lines added in one place.

A, B, C and D were claimed first. A merged and put B, C and D in conflict. E was claimed after that
and merged at `07:25:53Z`; F was claimed after the next conflicts and merged at `07:28:23Z`. Each
time B, C and D had resolved the conflict they were woken for, and each time the newer item changed
`CHANGELOG.md` again before they could merge. C's push came 10 seconds before E merged.

**Could a person act on the reason in Needs you?** Partly. It named the file and the commands to
run. It did not say that the lane had resolved the conflict twice, or what had merged in between.

### Part 2: a killed runner beside another lane

| Time (UTC) | What happened |
|---|---|
| `08:46:46Z` | Both lanes are in their first turn. `kill -9` ends one lane's runner; its `claude` goes on. |
| `08:47:10Z` | The foreman wakes the lane (`choked`). The new turn first ends the old `claude` (`leftover_ended`, one process), then resumes the session. |
| `08:48:25Z` | The other lane merges, with one turn and no wake. |
| `08:49:57Z` | The killed lane merges, after one more wake for a conflict with the other. |

This is what "Hard kills" could not show. At the end no lane directory and no process of a turn was
left.

### Manual touches

- The operator started the script for each part, and stopped the foreman between them.
- B, C and D were moved from Needs you back to In progress, each once the one before it had merged.
  C had to be moved twice (see the findings).

### Findings

- **Work that began later overtakes a lane in a conflict**, until its wakes are used. Filed:
  `PVTI_lAHOCVZn7s4Bky6nzhVN4js`.
- **GitHub's `unknown` is taken for CI that never started.** C was handed back just after `main`
  had moved, while GitHub was most likely still working out whether it conflicted. The foreman sent
  it to Needs you as `ci_no_start`. Filed: `PVTI_lAHOCVZn7s4Bky6nzhVOcr4`.
- **One cause sent six items to Needs you.** A first attempt claimed nothing: a change to
  `.hyperion.toml` had no approving review, so the agent-context check refused every claim, one item
  a minute. The refusal was right; trying the next item was not. Filed:
  `PVTI_lAHOCVZn7s4Bky6nzhVN4ko`.
- **`ci_attempts` counts pushes, not CI runs:** `close` gives 4 for B, C and D. Not filed.

### Not shown

- A conflict that Hyperion's own rebase settles without waking the lane.
- That the two items which predicted the same file were kept apart by the overlap check: the second
  was claimed after the first had closed, but the lanes were also full before that.
- Work half written at the kill: the killed lane had written nothing yet.
