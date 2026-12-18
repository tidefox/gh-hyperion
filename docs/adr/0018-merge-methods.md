# 18. Hyperion works with every merge method; this repository moves to squash

- Status: proposed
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
  | `squash` | Pull request title passes the conventional-commit subject check (<= 72 chars, no emoji). Pull request body ends with the distinct attribution trailers (`Assisted-by`, plus `Co-authored-by` for `attribution.human_coauthor` only; never an AI co-author or bot `Signed-off-by`), collected from the branch's commits by `hyp push` and verified by CI. Individual branch commits need not be squashed ahead of merge, though `hyp push` still checks branch commits for disallowed co-authors and bot sign-offs. | `allow_squash_merge = true`; `squash_merge_commit_title = "PR_TITLE"` and `squash_merge_commit_message = "PR_BODY"` (Settings -> General -> Pull Requests -> Default commit message: "Pull request title and description"); base ruleset `allowed_merge_methods` includes `squash` (if set). Linear history is compatible. |
  | `merge` | Every non-merge commit in `base..head` passes `hyp commits check` and `hyp attribution check` (merge commits themselves are skipped, ADR 0001). | `allow_merge_commit = true`; base ruleset `allowed_merge_methods` includes `merge` (if set); `required_linear_history` must be off on the base branch. |

- **Auto-merge and trailers.** For every method, when `merge.auto` is set, `allow_auto_merge`
  must be on and the base branch must enforce required status checks, at least one approving or
  code-owner review, and either stale-approval dismissal or last-push approval (ADR 0008;
  checked by `hyp doctor`). For `squash`, because `hyp push` puts the attribution trailers at
  the end of the pull request body and the repository's squash template uses `PR_TITLE` +
  `PR_BODY`, both manual squash merges and `hyp automerge` preserve the pull request
  description and trailers on the default branch (`hyp automerge` must not replace the pull
  request description with trailers alone).

- **Superseding earlier wording.** This decision supersedes the rebase-only merging rule in
  ADR 0002 ("Merging"), the "by rebase" wording in ADR 0015, and the stale "This repository
  does not opt in" sentence in ADR 0008. Everything else in those ADRs stands.

- **Changes for `tidefox/gh-hyperion` and who does each.** Once this ADR is accepted:

  | Change | Owner or Agent |
  |---|---|
  | **Repository settings** (GitHub Settings -> General -> Pull Requests): enable squash merging with `PR_TITLE` + `PR_BODY` ("Pull request title and description"); disable rebase merging (keep merge commits off, auto-merge on, delete head branches on). | **Owner** (the App holds no administration permission, ADR 0003). |
  | **Live `main` ruleset** (GitHub Settings -> Rules -> Rulesets): change `allowed_merge_methods` from `["rebase"]` to `["squash"]` (keep linear history, required checks, review, stale-dismissal, thread resolution, and merge-behind-main per ADR 0015). | **Owner** (GitHub setting). |
  | **CI workflow** (`.github/workflows/ci.yml`): add `types: [opened, synchronize, reopened, edited]` on `pull_request` so title and body edits re-run checks; switch `commits` and `attribution` jobs to check the pull request title and body for squash merges. | **Owner** (GitHub refuses App pushes to `.github/workflows/`, ADR 0002). |
  | **Ruleset file and settings check** (`.github/rulesets/main.json`, `scripts/repo-settings.sh`): update `allowed_merge_methods` to `["squash"]` and verify `allow_squash_merge`, `squash_merge_commit_title == "PR_TITLE"`, `squash_merge_commit_message == "PR_BODY"`, and rebase/merge off. | **Agent** (lane PR); owner runs `scripts/repo-settings.sh` after applying settings. |
  | **Adapter** (`.hyperion.toml`): set `[merge] auto = "squash"`. | **Agent** (lane PR, human-gated under ADR 0017). |
  | **Rulebook** (`AGENTS.md`): replace rebase-only commit wording with squash rules (conventional PR title, attribution trailers at the end of the PR body). | **Agent** (lane PR, human-gated under ADR 0017). |
  | **Hyperion CLI and docs** (`hyp push`, `hyp automerge`, `hyp doctor`, `hyp commits` / `hyp attribution` PR-mode checks, `docs/adapter.md`, `scripts/scrub.sh`): implement the per-method contract above. | **Agent** (lane PRs, landed before switching `main`). |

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
  squash commit with a conventional subject and the pull request's description and attribution
  trailers.
- GitHub's `web-flow` signature on squash commits does not weaken ADR 0017: agent-context
  provenance still requires a code-owner approval on the final head (or an owner's own
  signature), never `web-flow` alone.
- For `squash` projects, editing a pull request's title or body changes the commit that lands
  on the default branch, so CI must trigger on `pull_request` `edited` events, and reviewers
  must check the title and trailer block as part of review.
- This pull request adds only the proposed ADR; code, adapter, ruleset, workflow and `AGENTS.md`
  changes follow once the owner accepts it.
