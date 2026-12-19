# 2. Repository governance: one rulebook, enforced by checks

- Status: accepted
- Date: 2026-12-11

## Context

This repository is public, worked on by one human and by agents under a bot account. Rules
written only in prose drift and get skipped, by people and by agents alike; and an agent asked
to make CI pass may change the CI rather than the code. The repository needs a small set of
rules that a check holds, a clear place for each, and a way to record the few decisions that
must outlast the conversation that made them.

## Decision

**Every rule has one home, in this order of preference:**

1. A check (CI, a git hook, a test) when a machine can decide it.
2. A GitHub setting when the platform can hold it, verified by `scripts/repo-settings.sh`.
3. Prose, only for judgment calls. `AGENTS.md` is the one rulebook, for humans and agents
   alike; `CONTRIBUTING.md` and `SECURITY.md` point to it rather than repeat it.

A rule with no check and no clear need for judgment is cut.

**Merging.** Every change reaches `main` through a pull request, merged by rebase only, with
linear history. Squash merges rewrite commit messages, so the `Assisted-by` trailers CI
checked on the pull request's commits (ADR 0001) could land on `main` in another form; a
rebase keeps each checked message as it was. Each commit therefore has to stand on its own:
`hyp commits check` holds its form, and fixup commits are squashed before review.

**Branches.** `main` is the only long-lived branch. Each change gets its own short-lived
branch from `main`, named `<type>/<slug>` with the commit types (`feat/`, `fix/`, `docs/`,
`ci/`, `chore/`...). It is rebased on `main` before review (the ruleset asks for it to be up
to date), force-pushed with `--force-with-lease` only while its pull request is open, and
deleted by GitHub on merge. The `main` ruleset is kept in `.github/rulesets/main.json`; a
test holds its required checks to the CI jobs and to `scripts/repo-settings.sh`.

**Who does what.** The bot account opens pull requests; the owner reviews and merges. The
`main` ruleset asks for one approval and the required checks, counted only when GitHub
Actions reports them; only the repository admin role may bypass it, and only through a pull
request, so the owner can merge a change nobody else can approve. The bot holds the write
role, and its credential has **no workflows permission**, so GitHub refuses any push from it
that changes `.github/workflows/`. A change to CI is pushed by the owner. Which credential
the bot uses is ADR 0003's.

**Settings in git's blind spot.** Rulesets, merge methods, Actions permissions, fork approval,
vulnerability reporting and secret scanning are checked by `scripts/repo-settings.sh`, run
by the owner. It only reads and reports; it changes nothing, so it needs no admin token near
an agent.

**Decision records.** Write an ADR in `docs/adr/` when a decision is hard to reverse, cuts
across modules, or is a rule an agent might "helpfully" undo. Anything else belongs in the
pull request description.

- One page at most: title `# N. Title`, a `- Status:` line, then Context, Decision,
  Consequences. `adr_test.go` checks the form.
- Status is `accepted` or `superseded by NNNN`. An accepted ADR is not edited beyond its
  status line; a new one supersedes it.
- An ADR lands in the same pull request as the change it decides.
- An ADR is written as `accepted` in the pull request that adds it: merging that pull request,
  which only the owner approves, is the acceptance. An ADR the owner does not accept is not
  merged.
- There is no index; the directory listing is the index.

**AI-assisted contributions from others.** Mark them with `Assisted-by`, as ADR 0001 sets
out; the contributor answers for every line. This is a stated expectation, not a check: the
attribution check binds bot accounts only.

## Consequences

- A rule added to `AGENTS.md` without a check is a smell in review: ask which check holds it.
- CI's required checks: `test`, `gitleaks`, `attribution`, `commits`, `govulncheck`,
  `zizmor`. Renaming a job means updating the ruleset and `scripts/repo-settings.sh` in the
  same pull request.
- The bot cannot change CI, so a pull request that needs a workflow change waits for the
  owner to push that commit.
- Settings can still drift between runs of `scripts/repo-settings.sh`; it is a check run by
  hand, not a lock.
- Left out until there is a need: a code of conduct (add it when issues open), issue
  templates, a CLA or DCO, a changelog (generate it from commits at the first release),
  coverage gates, signed commits (revisit when lanes exist).
