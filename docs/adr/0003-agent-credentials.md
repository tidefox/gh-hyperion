# 3. Agents hold no credentials; Hyperion acts through a GitHub App

- Status: proposed
- Date: 2026-12-11

## Context

Agents push branches and open pull requests here and in the projects Hyperion runs. Today
they do it as a bot user account with a long-lived token. That token reaches every repository
the account is invited to, every branch in them and every lane, for months; a prompt
injection in one lane could act on another lane's branch or another project. ADR 0002 meant
the token to be fine-grained, but a fine-grained token cannot write to a repository where its
account is only a collaborator, which is the bot's case on a personal account.

Hosted coding agents converge on one shape: a GitHub App installed on chosen repositories,
tokens that expire within the hour, a sandbox per task, and a human merge. The stricter ones
keep write access away from the agent: Copilot's agent pushes to one branch only, GitHub's
agentic workflows run the agent read-only and apply its proposed writes in separate jobs, and
Kiro reaches GitHub through a gateway outside the sandbox. Hyperion's plan already says
deterministic code owns every act; credentials are the same rule.

## Decision

- **The agent holds no credential.** A lane's environment has no GitHub token, no `gh` login,
  no SSH key and no git credential helper. The agent edits and commits in its worktree and
  ends its turn.
- **Hyperion acts through a GitHub App** the owner registers: private, installed on chosen
  repositories, with contents, pull requests and issues write, and actions, checks, statuses
  and metadata read. Never workflows, never administration.
- **One token per act.** For each push or pull request, Hyperion mints an installation token
  narrowed to that one repository and the permissions the act needs; it expires within an
  hour and is not stored. Hyperion pushes only the lane's own branch.
- **The App's private key lives outside every worktree**, where a lane cannot read it. A key
  that the agent's own OS user can read is not yet this decision: lanes run sandboxed, or
  under another user, before the key exists on a lane host.
- **The App is the bot.** Its commits carry `Assisted-by` and the human's `Co-authored-by`
  (ADR 0001); its bot email replaces the bot user's in the bots list. The owner reviews and
  merges as before (ADR 0002).
- **Until the switch**, the bot user keeps working with a classic token holding `repo` and
  `read:org` only, so GitHub refuses its pushes to `.github/workflows/`. After the switch it
  is removed from every repository and its tokens revoked; the account is kept, dormant, so
  its history does not turn into `@ghost` and its name is not taken.
- **The board is open.** An App cannot reach a Project owned by a personal account. Either a
  classic token with the `project` scope only, held by Hyperion, or the work moves to an
  organization, where the App covers the board. Decided before the board phase.

## Consequences

- A leaked lane holds nothing to leak. A leaked App token reaches one repository for at most
  an hour; the App key is the one long-lived secret, revoked in one place.
- Lanes end at "committed", not "pushed": Hyperion pushes and opens the pull request, so the
  push step moves from the lane contract into Hyperion's code, and is tested offline.
- An interactive session on a developer's machine reads what its user reads. Until lanes run
  sandboxed, the bot user's restricted token is the boundary there, not this ADR.
- Pull requests opened by the App can be approved by the owner, so review keeps its meaning.
- Each new project installs the App on its repository; no new token and no new invite.
