# 10. Optional second-opinion review runs from the foreman, read-only, before the push

- Status: proposed
- Date: 2026-12-13

## Context

`docs/plan.md` ("Verification before CI") reserves an optional second-opinion step in which a
second model reviews a lane's diff before a human sees the pull request. Running it inside the
lane fails two invariants: a lane controls its own worktree and session (ADR 0005), and `agy`
lanes have no hooks to enforce a stop-time step (`docs/lane-contract.md`). Putting it inside
`hyp push` would place an LLM call in the same command that loads the GitHub App key (ADR 0003)
and would block manual pushes. A second model is also untrusted: it sees a diff and an issue
body that may carry prompt injection, so it must hold no capability to act, and an outage must
never stall every lane silently or swap in an unpinned model.

## Decision

- **Opt-in, pinned in the adapter, read from the main checkout.** A project opts in through a
  `[second_opinion]` table in `.hyperion.toml` naming both `harness` and `model` (plus optional
  `timeout_minutes`, `budget_usd`, and `on_down`). Absent means off. Both `harness` and `model`
  are required when enabled (never inherited from `HYPERION_MODEL` or the lane), so a project
  can pin a different model or vendor from `harness.order`. Like `commands.verify` and `pre_pr`
  (ADR 0005), the config is read from `root`, never from the lane's worktree, so a branch
  cannot weaken or disable its own review.
- **The foreman runs it before the push.** When a lane's turn ends with unpushed commits and
  no review journaled for `HEAD`, `hyp tick` schedules a single read-only review pass
  (`hyp second-opinion <item>`) ahead of `ActPush` (ADR 0006). Every decision stays in Go;
  `foreman.lua` only runs the op. Results are keyed to the `HEAD` commit SHA, so a commit is
  reviewed once, and a new commit after a wake is reviewed again before it is pushed. Manual
  `hyp push` outside a lane is unchanged.
- **Boxed, toolless, and credential-free.** The reviewer runs the way the planner does
  (ADR 0007): headless JSON-schema mode in a fresh empty temporary directory, with no tools, no
  MCP servers, no saved session, a timeout and a spending cap. Hyperion reads the diff
  (`<base>...<head>`, size-capped) and commit subjects from git with the lane's hooks and
  config disabled, and pipes them with the item's task on standard input as untrusted data. The
  process strips every GitHub credential variable, runs before any App token is minted, and
  imports neither the App nor the board client (kept out by a dependency test, as for `hyp hook`
  in ADR 0005). A harness that cannot run without write tools is refused for this stage.
- **What the reviewer may never do.** It may never write a file, run a shell command, push a
  branch, open, edit, comment on, approve or merge a pull request, touch the board, advance a
  human gate, or see any GitHub credential. Its only output is a JSON verdict validated by Go
  (unknown fields forbidden, bounded finding count and byte lengths, diff-relative paths only).
- **Findings reach the lane through the journal and the brief.** Non-blocking notes do not
  block the push (`second_opinion_passed`). Blocking findings stop the push, append
  `second_opinion_failed` (SHA, `<harness>:<model>`, validated findings) to the journal, and
  trigger a normal foreman wake: `hyp brief` renders the findings in a fenced block in
  `.hyperion/brief.md` as feedback to check against code and tests (never as lane rules), and
  the pane receives only the fixed wake text (`WakeText`). `second_opinion_failed` shares the
  foreman's retry budget (`MaxWakes = 2`); persistent disagreement goes to `Needs you` for a
  human, never an infinite loop.
- **Recorded in the pull request text.** When `hyp push` opens a lane's pull request, it reads
  the journal entry for `HEAD` from the state directory and adds one deterministic line to the
  PR body naming the pinned `<harness>:<model>` and the outcome (`passed`, or
  `skipped (<reason>)`). The reviewer's prose is never copied into the PR body, and
  `commands.scan` still checks the composed body before any token exists. Consistent with
  `docs/lane-contract.md`, later pushes do not rewrite an already-open PR's body; their review
  outcomes live in the journal.
- **When the reviewer is down.** Unavailability (`down`, `timeout`, `over_budget`, `error`,
  `invalid`, `too_large`) never silently passes and never falls back to another model. By
  default (`on_down = "skip"`), Hyperion journals `second_opinion_skipped` with the reason,
  caches the outage briefly (like the planner's 10-minute cooldown) to avoid hammering a dead
  service, proceeds to `hyp push`, and stamps `skipped (<reason>)` in the PR text so the human
  knows. A project that requires the stage before any push sets `on_down = "needs_you"`.

## Consequences

- A second model can catch defects before human review without expanding the trust boundary:
  even a prompt-injected reviewer can at most cost bounded wakes or a `Needs you` handoff.
- Adding `second_opinion_passed`, `second_opinion_failed`, and `second_opinion_skipped` extends
  the journal vocabulary (ADR 0005), and `second_opinion_failed` becomes a wakeable kind in
  `internal/foreman`.
- Because `commands.pre_pr` currently runs inside `hyp push`, a hookless lane (`agy`) with a
  failing `pre_pr` check can spend a review call before `pre_pr` runs unless `pre_pr` is moved
  ahead of this stage when implemented.
- Because the reviewer receives the diff on standard input with no tools, it cannot inspect
  unchanged files beyond the diff's context lines; large diffs beyond the cap skip with
  `too_large`, reinforcing the small-PR rule (`docs/plan.md`).
- Stripping environment variables does not hide files readable by the host OS user; toolless
  execution prevents disk reads in-band, and OS-level sandboxing remains the host boundary
  (ADR 0003).
