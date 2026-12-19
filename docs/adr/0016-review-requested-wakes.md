# 16. A reviewer's "Request changes" wakes a lane, bounded by default-branch reviewers and three rounds

- Status: accepted
- Date: 2026-12-17

## Context

When a reviewer submits a "Request changes" review on a lane's pull request, the foreman used
only `changes_requested` to skip an automatic rebase, leaving the feedback to wait until a
person went to the lane by hand. "Request changes" is already GitHub's native signal for "not
yet, fix this" on both web and mobile, so using it avoids inventing comment commands.

However, feeding a pull request review into a lane's brief creates a new way in for
instructions: previously only the issue body (checked against trusted authors at claim) and an
operator's `/hyp-advance` steer directed a lane. On a public repository, anyone can submit a
review on an open pull request. Without a strict author check, trigger and round cap, untrusted
text could steer an agent or loop it indefinitely.

## Decision

Every rule below is enforced in deterministic Go code (`internal/watch`, `internal/foreman`,
`internal/lane`, `cmd/gh-hyperion`):

- **Author check from the default branch.** Only a review authored by a non-bot GitHub user
  login listed in `[review] reviewers`, read from `.hyperion.toml` on the repository's default
  branch via the GitHub contents API (never from the lane's worktree or a local checkout), may
  wake a lane or count toward its review rounds. A missing or invalid default-branch adapter
  allows nobody. Reviews from anyone else, including bot accounts whose login matches a
  reviewer's, are ignored.
- **Trigger and timing.** Only a submitted review whose state is `CHANGES_REQUESTED`, and only
  one of the lane's current head commit or submitted after its last push, triggers a wake.
  Plain `COMMENTED` reviews never wake a lane. A later `APPROVED` review from the same
  reviewer supersedes their earlier `CHANGES_REQUESTED`. A review arriving during an active
  turn waits for the turn to end (`Stop`), as CI wakes do.
- **Standing and bounded brief.** The review body and that review's inline comments (path,
  line, diff hunk and text), bounded in size and fenced, are written into a "Review to address"
  section in `.hyperion/brief.md` above "Last failure". It carries the standing of an
  operator's `/hyp-advance` steer (subordinate to the project's and lane's rules); quoted text
  from anyone else stays data. The wake message sent to the pane is fixed text; review text
  is never typed into a pane.
- **Once per review, separate from CI wakes.** On a wake, the foreman moves the item from
  In review to In progress (when In review) and journals `review_wake` with the review ID. A
  review wakes the lane at most once across foreman restarts and spends no CI wake.
- **Reply and pushback.** The lane writes `.hyperion/review-reply.md` (one line per point: what
  changed, or why it did not, with the reason); a reply with no code change is allowed.
  `hyp push` refuses symlinks, passes the reply through `commands.scan` (`comment`) before any
  token is minted, posts it as an App comment on the pull request, removes the file once
  posted, and requests the review again. The lane never resolves review threads: that is the
  reviewer's judgment.
- **Cap of three rounds.** A third `CHANGES_REQUESTED` review by allowed reviewers on the same
  pull request (counting both current `CHANGES_REQUESTED` reviews and prior `review_wake`
  entries for that pull request) does not wake the lane: the item goes to Needs you with
  `three review rounds: the spec may be unclear`, for a conversation rather than another fix.
- **Operator-run lanes.** The foreman never wakes a live operator session. `hyp next` shows
  changes requested for operator lanes even while a foreman is running, and `/hyp-advance`
  reads the review, fixes or replies, and pushes under the same rules and three-round cap
  (with a third round moving the item to Needs you).

## Consequences

- Adding a login to `[review] reviewers` on the default branch now grants steer authority over
  lanes on that repository, not just a review-request notification; changing it requires a
  merged change on the default branch.
- `[review] teams` is not expanded into allowed reviewers here: team membership requires extra
  org-level reads and changes outside git review, so only explicit logins in `review.reviewers`
  may wake a lane.
- A lane woken for a review that ends its turn with neither a new commit nor a
  `.hyperion/review-reply.md` goes to Needs you (`review_no_reply`) instead of silently moving
  back to In review.
