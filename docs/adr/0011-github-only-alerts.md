# 11. GitHub-only alerts run from the foreman as board moves and bare-pointer comments

- Status: accepted
- Date: 2026-12-14

## Context

`docs/plan.md` ("Pings") keeps notifications inside GitHub, with no new push vendor and bare
pointers only. Today `hyp push` requests reviewers and `hyp in-review` / `hyp needs-you` move a
lane and post one line, without `@`-mentioning anyone (`needs-you` also includes check or choke
prose). Three conditions still go unnoticed: red CI on the default branch (which breaks every
new lane), a pull request waiting on its owner past `N` days, and a lane sitting in `Needs you`
without a mention that reaches GitHub Mobile. Two runners need no new vendor: the **foreman** on
the supervising host, or a **scheduled GitHub Actions workflow**. Comparing them against
Hyperion's credential and governance rules (`AGENTS.md`, ADRs 0002–0004, 0006) decides who owns
alerts.

## Decision

- **Foreman vs. scheduled workflow.**

  | Dimension | Foreman (`hyp alerts`) | Scheduled workflow (`schedule` / `workflow_run`) |
  |---|---|---|
  | Host asleep or stopped | Blind while the host is down (known dead-man gap) | Runs 24/7; `workflow_run` fires as soon as default-branch CI fails |
  | Credentials and secrets | Reuses host App key (ADR 0003) and `HYPERION_BOARD_TOKEN` (ADR 0004); zero repo secrets | `GITHUB_TOKEN` cannot write a personal Project v2; board moves need a stored repo secret |
  | Scan and adapter trust | Reads `.hyperion.toml` from `root`; runs local `commands.scan` (off-repo deny list) before minting a token | No off-repo deny list; `.github/workflows/` is outside the App's write scope (ADR 0002) |
  | Cadence and upkeep | Predictable tick, throttled in Go; one binary, offline tests, configured only in `.hyperion.toml` | Cron lag, auto-disabled after 60 days of repo inactivity, per-repo workflow YAML |

  **The foreman is the default runner.** `foreman.lua` calls one deterministic Go command
  (`hyp alerts -C <project>`) each tick, and Go owns the throttle, checks, dedupe, and acts
  (ADR 0006), keeping zero repository secrets (`AGENTS.md`). Because every check and dedupe
  decision can be derived from GitHub state, the same command may also run from host cron or —
  in a project willing to store a board credential in Actions — a scheduled workflow. This
  repository uses the foreman and stores no workflow secrets.
- **Opt-in in `.hyperion.toml`, read from `root`.** A project opts in through an `[alerts]`
  table (`notify`, `stale_pr_days` defaulting to `3`, `interval_minutes` defaulting to `15`).
  Absent means off. `notify` lists validated GitHub user logins to `@`-mention (falling back to
  `review.reviewers`; at least one login is required when enabled, never the App, never read
  from an issue, PR, or lane worktree).
- **Three alerts, one uniform act: move to `Needs you` and post a bare-pointer comment.**
  - **Red CI on the default branch:** Evaluates required checks on the default branch's `HEAD`
    SHA with `internal/watch` rules. On a terminal failure, finds, reopens, or creates one
    dedicated tracking issue via the App (`issues: write`), attaches it to the board
    (`addProjectV2ItemById` so `HYPERION_BOARD_TOKEN` stays `project`-scoped, ADR 0004), moves it
    to `Needs you`, and comments with the failing run or commit URL. Deduplicated per failing
    `HEAD` SHA; recovery does not auto-close the issue so a transient break stays visible until
    the owner closes it.
  - **Pull request waiting on its owner past `N` days:** Finds open, non-draft, same-repo pull
    requests linked to items in `In review` (never unreviewed fork PRs) whose checks are green
    and whose latest push, review request, or owner review/comment is at least `stale_pr_days`
    old. Moves the item to `Needs you` and comments with the pull request URL. Deduplicated
    until a new push or owner activity resets the clock.
  - **Lane in `Needs you`:** Any item with a set `Lane` field in `Needs you` (moved by
    `hyp needs-you`, another host, or a human) that lacks an alert comment for its current stay
    gets one bare-pointer comment linking to the item's issue or pull request. With `[alerts]`
    enabled, `hyp needs-you` uses this bare-pointer line instead of posting reason prose; detail
    and screen tails stay in the local journal and brief.
- **Bare pointers, App identity, and dedupe.** Every alert comment is one deterministic line
  (`@<login> hyperion: <kind>: <url>`) carrying only configured logins, a fixed alert kind, and
  a canonical GitHub URL — never logs, diffs, check names, PR titles, or untrusted prose.
  Comments pass `commands.scan` before a token is minted and are posted **only as the GitHub
  App** (using permissions ADR 0003 already grants): commenting with the owner's own user token
  suppresses GitHub self-notifications. Delivery sits behind `internal/notify` (`docs/plan.md`)
  so later push sinks plug in without changing alert logic. Sent alerts are journaled locally
  (`alert_sent`) and cross-checked against the App's prior comments on the target issue so
  restarts, second hosts, and stateless workflow runs never spam.

## Consequences

- Alerts need no new vendor, no new App permissions, and no repository secrets; GitHub Mobile
  delivers pings from the App's `@`-mentions and the owner triages all three from `Needs you`.
- The dead-man blind spot remains when the foreman is stopped or the host sleeps; closing it
  without repository secrets requires an always-on host or a future `internal/notify` sink (or
  an org-owned board with a scheduled workflow in projects that accept CI secrets).
- Bare-pointer comments keep lock-screen notifications free of private detail and immune to
  check-text injection, at the cost of clicking through to GitHub or reading the local journal
  for the cause.
- Moving a stale `In review` item to `Needs you` keeps its lane slot held (ADR 0005) and halts
  foreman wakes until the owner merges (which still closes the lane) or moves it back.
- Red default-branch CI alerts without auto-pausing claims (`hyp foreman pause` stays explicit).
  Implementation adds `addProjectV2ItemById` to `internal/board` and `alert_sent` to the journal
  vocabulary (ADR 0005).
