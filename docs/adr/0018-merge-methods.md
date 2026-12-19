# 18. Hyperion works with every merge method; this repository moves to squash

- Status: accepted
- Date: 2026-12-19

## Context

Hyperion's own governance and tooling assumed rebase-only merges: `AGENTS.md`, ADR 0002
("Merging"), ADR 0015 and the `commits` CI job all treat every commit in a pull request as
landing verbatim on `main` so `Assisted-by` trailers survive and each commit stands on its own.
ADR 0008 also still states that this repository does not opt in to auto-merge, which is stale:
`.hyperion.toml` sets `[merge] auto` while the `main` ruleset keeps the owner's approval in the
loop.

Two limits follow from assuming rebase only. First, GitHub rebase merges land unsigned on
`main`, whereas GitHub signs squash merges (`web-flow`, verified; ADR 0017). Second, projects
Hyperion runs already choose different merge methods (including squash); a generic harness
should fit the project's merge policy rather than force rebase everywhere. On 2026-12-19 the
owner decided that Hyperion must support rebase, squash and merge commits, and that this
repository moves to squash. This ADR settles the contract before any code, workflow or settings
change lands.

## Decision

- **Method selection.** A project's merge method is `[merge] auto` (`rebase`, `squash` or
  `merge`) in `.hyperion.toml` on the default branch. When `merge.auto` is unset, Hyperion uses
  the repository's allowed merge method on GitHub (intersected with any base-branch ruleset
  `allowed_merge_methods`) when a single method is enabled; if more than one is allowed, both
  per-commit and pull-request checks apply until the project narrows to one.

- **Contract per merge method.** What Hyperion checks and what GitHub settings must hold:

  | Method | What Hyperion checks (push, hooks, CI) | Required repository and ruleset settings (`hyp doctor`) |
  |---|---|---|
  | `rebase` | Every non-merge commit in `base..head` passes `hyp commits check` (conventional subject <= 72 chars, blank line, no emoji, no fixups) and `hyp attribution check` (`Assisted-by`, no bot `Signed-off-by`, only `attribution.human_coauthor`, ADR 0001 / ADR 0009). | `allow_rebase_merge = true`; base ruleset `allowed_merge_methods` includes `rebase` (if set). Linear history is compatible. |
  | `squash` | Pull request title passes the conventional-commit subject check (<= 72 chars, no emoji), guaranteed by `hyp push` and checked by `hyp attribution check --pr-title`. Attribution trailers (`Assisted-by`, plus `Co-authored-by` for `attribution.human_coauthor` only; never an AI co-author or bot `Signed-off-by`) live on the branch's commits (checked by `hyp attribution check`), not the pull request description, and reach the default branch from those commits. | `allow_squash_merge = true`; `squash_merge_commit_title = "PR_TITLE"` and `squash_merge_commit_message = "COMMIT_MESSAGES"` (Settings -> General -> Pull Requests -> Default commit message: "Pull request title and commit details"); base ruleset `allowed_merge_methods` includes `squash` (if set). Linear history is compatible. |
  | `merge` | Every non-merge commit in `base..head` passes `hyp commits check` and `hyp attribution check` (merge commits themselves are skipped, ADR 0001). | `allow_merge_commit = true`; base ruleset `allowed_merge_methods` includes `merge` (if set); `required_linear_history` must be off on the base branch. |

- **Auto-merge and trailers.** For every method, when `merge.auto` is set, `allow_auto_merge`
  must be on and the base branch must enforce required status checks, at least one approving or
  code-owner review, and either stale-approval dismissal or last-push approval (ADR 0008;
  checked by `hyp doctor`). For `squash`, attribution trailers reach the default branch from
  the branch's commits: manual squash merges inherit them through the repository's default
  squash commit template (`PR_TITLE` + `COMMIT_MESSAGES`, "Pull request title and commit
  details"), and `hyp automerge` collects the distinct attribution trailers (`Assisted-by` and
  allowed `Co-authored-by`) from the pull request's commits as the squash commit body
  (`squashBody`), leaving the headline as the pull request title.

- **Where the trailers must land.** `git interpret-trailers --parse` reads only the last
  paragraph of a message, so for `squash` the contract is that `Assisted-by` is in the
  final trailer block of the commit on the default branch, not merely somewhere in it. The
  template stays `COMMIT_MESSAGES` (not `PR_BODY`): the trailers then come from the commits,
  which `hyp attribution check` and the `commit-msg` hook hold, and not from a description
  anyone with write access can edit after the checks ran. `squashBody` writes the trailers as
  one block with no blank line in it, so a headline and that body end in one trailer block.
  On 2026-12-19 a hand-made squash merge (#204) ended with GitHub's own `Co-authored-by` block,
  naming the App, after the block holding `Assisted-by`: the message had the trailer, but
  `--parse` listed only the co-author. Whether the armed path (`commitBody`) ends the same
  way is not known until one is merged and read; `hyp` cannot make that merge. So the contract
  is checked after the fact: `hyp attribution check --merged <rev>` reads one commit on the
  default branch and reports a bot's squash commit whose last paragraph lacks `Assisted-by`
  (saying when it sits in an earlier paragraph) or names a co-author other than the
  supervising human, the App included. If it reports GitHub's appended block, the fix is a
  further decision (for example, who the squash commit's author is), recorded as a new ADR
  rather than guessed here.

- **Superseding earlier wording.** This decision supersedes the rebase-only merging rule in
  ADR 0002 ("Merging"), the "by rebase" wording in ADR 0015, and the stale "This repository
  does not opt in" sentence in ADR 0008. Everything else in those ADRs stands.

- **Changes for `tidefox/gh-hyperion` and who does each.** Once this ADR is accepted:

  | Change | Owner or Agent |
  |---|---|
  | **Repository settings** (GitHub Settings -> General -> Pull Requests): enable squash merging with `PR_TITLE` + `COMMIT_MESSAGES` ("Pull request title and commit details"); disable rebase merging (keep merge commits off, auto-merge on, delete head branches on). | **Owner** (the App holds no administration permission, ADR 0003). |
  | **Live `main` ruleset** (GitHub Settings -> Rules -> Rulesets): change `allowed_merge_methods` from `["rebase"]` to `["squash"]` (keep linear history, required checks, review, stale-dismissal, thread resolution, and merge-behind-main per ADR 0015). | **Owner** (GitHub setting). |
  | **CI workflow** (`.github/workflows/ci.yml`): add `types: [opened, synchronize, reopened, edited]` on `pull_request` so title edits re-run checks; pass `--pr-title` to `hyp attribution check` so the pull request title is checked alongside the branch's commits. | **Owner** (GitHub refuses App pushes to `.github/workflows/`, ADR 0002). |
  | **Ruleset file and settings check** (`.github/rulesets/main.json`, `scripts/repo-settings.sh`): update `allowed_merge_methods` to `["squash"]` and verify `allow_squash_merge`, `squash_merge_commit_title == "PR_TITLE"`, `squash_merge_commit_message == "COMMIT_MESSAGES"`, and rebase/merge off. | **Agent** (lane PR); owner runs `scripts/repo-settings.sh` after applying settings. |
  | **Adapter** (`.hyperion.toml`): set `[merge] auto = "squash"`. | **Agent** (lane PR, human-gated under ADR 0017). |
  | **Rulebook** (`AGENTS.md`): replace rebase-only commit wording with squash rules (conventional PR title of at most 72 characters; attribution trailers from the branch's commits). | **Agent** (lane PR, human-gated under ADR 0017). |
  | **Hyperion CLI and docs** (`hyp push`, `hyp automerge`, `hyp doctor`, `hyp attribution` `--pr-title`, `docs/adapter.md`): implement the per-method contract above. | **Agent** (lane PRs, landed before switching `main`). |

  Sequencing: land the `hyp` CLI changes while `main` still merges by rebase; then switch the
  repository settings, live ruleset, `.github/workflows/ci.yml`, `.github/rulesets/main.json`,
  `scripts/repo-settings.sh`, `.hyperion.toml` and `AGENTS.md` together (allowing both methods
  briefly if split across two merges) and verify with `scripts/repo-settings.sh` and
  `hyp doctor`.

## Consequences

- Projects using `rebase`, `squash` or `merge` can run Hyperion without changing their git
  history policy, and `hyp doctor` catches missing squash-template or linear-history settings
  before a merge drops attribution or fails.
- Every commit landing on `tidefox/gh-hyperion`'s `main` is a single GitHub-signed (`web-flow`)
  squash commit with a conventional subject (from the pull request title) and the branch's
  attribution trailers (from the commits).
- GitHub's `web-flow` signature on squash commits does not weaken ADR 0017: agent-context
  provenance still requires a code-owner approval on the final head (or an owner's own
  signature), never `web-flow` alone.
- For `squash` projects, editing a pull request's title changes the commit subject that lands
  on the default branch, so CI must trigger on `pull_request` `edited` events, and reviewers
  must check the title as part of review.
