# 1. AI attribution: stamped by the lane, enforced by the project's CI

- Status: accepted
- Date: 2026-12-11

## Context

Agents write most commits here and in the projects Hyperion runs. A reader of the history
should see which commits an AI tool helped with, and which tool and model. Harnesses each
add their own trailer, in different forms, and some add more (a session link) than a public
history should hold. A line in AGENTS.md asking agents to attribute is a promise, not a
control: nothing fails when it is broken.

## Decision

- Use one trailer per assisting tool, `Assisted-by: <harness>:<model>`, the form the Linux
  kernel's guidance for AI coding assistants uses. The commit author is the bot account; the
  supervising human is `Co-authored-by`.
- An agent never writes `Signed-off-by`. A commit authored by a bot carries no sign-off at
  all, since the agent wrote the whole message; no commit carries a sign-off naming a bot.
- Hyperion supplies the mechanism: a `commit-msg` hook in each lane that stamps the trailer
  from the lane's launch environment (`scripts/commit-msg`), and
  `hyp attribution check <base> <head>`. The agent does not write the trailer itself.
- The project supplies the policy (the adapter's `[attribution]` table, on by default) and the
  enforcement (the check as a required CI status, and in its pre-push hook).
- This repository dogfoods the rule: `.github/workflows/ci.yml` runs the check on every pull
  request, and `scripts/scrub.sh` runs it before a push.

## Consequences

- A bot commit without the trailer turns its pull request red, whatever the agent was told.
- Human commits are not checked for the trailer; the rule binds the bot account only, which is
  listed in `.github/hyperion-bots.txt` (later the adapter's `bots`).
- CI checks the pull request's own commits (`base.sha..head.sha`), not the merge commit
  GitHub builds. Merge commits are skipped. Commits pushed straight to `main` are not
  checked by CI; branch protection keeps that path closed.
- Each harness's own attribution has to be turned off at launch, or commits carry two forms.
