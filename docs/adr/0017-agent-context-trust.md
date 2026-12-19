# 17. A lane trusts agent-context files only as the reviewed default branch holds them

- Status: accepted
- Date: 2026-12-17

## Context

A harness reads agent-context files at every session start: `AGENTS.md` and `CLAUDE.md` at
any depth, skills, `.claude/`, `.agents/`, `.hyperion.toml`. Text in them is read as
instructions, ahead of the item. Today a lane trusts whatever its worktree holds. In December
2026 a self-spreading attack was reported that adds a command to these files and spreads
through the agents that read them. ADR 0008 and ADR 0010 already read the settings that
constrain a lane from the default branch, never from the worktree. This decision extends that
rule to the files the harness itself reads. The owner ruled on its five points on 2026-12-16, and on 2026-12-17 on three details of
provenance: GitHub's own signature does not count, the approval must be on the final head, and
`CODEOWNERS` is read from the base before the merge.

## Decision

1. **Trusted version: the default branch, read through GitHub.** A claim refuses when the
   base's agent-context files differ from the default branch's (a project may set `base` to
   another branch).
2. **A lane that changes them is gated.** When a lane's diff touches agent-context files, the
   foreman stops waking it by itself (a red run goes to Needs you), and `hyp push` adds the
   project's human-gate label, so `merge.auto` never arms. The lane may still change them; a
   person reviews it.
3. **The file set** is a list built into `hyp`, plus each supported harness's known paths. The
   adapter may add globs (`[context] extra`), never remove one; the additions are read from
   the default branch.
4. **Context outside the repository** (user-level skills, mods, settings, MCP config) is a
   known limit in v1. `hyp doctor` lists it.
5. **Provenance.** For each file in the set, the last commit on the default branch that
   touched it must satisfy one of:
   - **reviewed:** it belongs to a merged pull request into the default branch with an
     `APPROVED` review whose `commit_id` is the pull request's final head, by a login that
     the `CODEOWNERS` file **of the base before the merge** names as an owner of that path
     (as GitHub judges it: a pull request cannot make its own author a code owner); or
   - **owner-signed:** `verification.verified` is true **and** the commit's committer login
     is an owner: the `CODEOWNERS` owner of that path at the commit's parent, or, with no
     `CODEOWNERS`, the repository owner of a personal account. GitHub's own signature (committer `web-flow`, on squash merges and web
     edits) proves GitHub made the commit, not that an owner reviewed it, and does not count.

   If neither holds, the claim refuses and the item goes to Needs you, naming the file and
   commit. An API error refuses too: it never counts as trusted.

**Live API answers (2026-12-17, read-only App token).**

| Question | Answer |
|---|---|
| Commit to merged pull request | `GET /repos/{o}/{r}/commits/{sha}/pulls` lists it, also for a commit in the middle of a rebase-merged pull request (the rewritten SHA maps back). Keep only entries with `merged_at` set and `base.ref` the default branch. Empty means a direct push |
| Approving reviews | `GET /repos/{o}/{r}/pulls/{n}/reviews`: `user.login`, `state`, `commit_id`, `author_association`. Compare `commit_id` with the pull request's `head.sha` |
| Was the approver a code owner | The REST API has no flag for it (GraphQL was not checked: the read-only token refuses it). Read `CODEOWNERS` (`.github/`, root, `docs/`) at the base before the merge (the first parent of a merge or squash commit; for a rebase merge, the parent of the pull request's first rewritten commit) through `contents`, take the last matching rule for the path, and match the login; a team owner needs a membership read (`members: read` on the organization) |
| Signature on a private repository of a personal account | Readable: `GET /repos/{o}/{r}/commits/{sha}` gives `commit.verification.{verified,reason}`. Tested on one: rebase merges are `unsigned` (committer is the person who merged); squash merges and bot commits made through the API are `valid`, signed by GitHub (`web-flow`) |
| App permissions | `contents: read` (commits, trees, `CODEOWNERS`), `pull_requests: read` (commit's pulls, reviews), `metadata: read`; `members: read` only for team owners. All read-only, within ADR 0003 |

**Cost per claim.** One call reads the default branch's head SHA; if it is unchanged since
the last check, that is all. Otherwise one tree read (`git/trees/{sha}?recursive=1`) to find the files in the set and
their blob SHAs, then, for each file whose blob changed: one commits-by-path call, and per new
commit SHA one `pulls` call, one `reviews` call and one `CODEOWNERS` read (shared by every
file at the same merge commit). A base other than the default branch adds one compare call.
Steady state is 1 call; a first check on a repository is about 4 calls per distinct
commit. **Cache:** the verdict per commit SHA, with the blob SHA of the base's `CODEOWNERS` it was
judged against, in the project's state directory; and the default branch's head SHA with the blob
SHA of each file in the set, so an unchanged head skips the walk.

## Consequences

- A project that pushes to its default branch without pull requests refuses every claim once
  an agent-context file changes, until an owner signs a commit that touches the file or a
  reviewed pull request does. Rebase merges are never owner-signed, so such a project must use
  pull requests with a code-owner approval for these files.
- A project with no `CODEOWNERS` entry for a path in the set cannot pass the reviewed rule for
  it: only owner-signed commits do.
- Context outside the repository is not covered. A poisoned user-level skill or setting is
  out of reach of this check until lanes run in a sandbox.
- A claim does not fetch: a stale local base differs from the default branch and refuses.
  Run `hyp fetch` before a claim.
- The check adds GitHub calls to a claim and fails closed: a GitHub outage stops claims.
