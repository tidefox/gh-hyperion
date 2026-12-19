# 9. An AI tool is never a co-author, and the push holds the rule

- Status: accepted
- Date: 2026-12-13

## Context

ADR 0001 names the assisting tool in `Assisted-by` and the supervising human in
`Co-authored-by`. Harnesses add their own `Co-authored-by` line for the model by default. A
lane turns that off at launch, but a session outside a lane, or an agent copying a project's
habit, still writes it, and nothing failed: the check counted only the trailer and sign-offs.
A project whose CI does not run `hyp attribution check` had no control at all, and
everything a bot pushes goes through `hyp push`.

## Decision

- A commit authored by a bot names no co-author but the supervising human
  (`attribution.human_coauthor`, matched by email). An AI tool appears only in the trailer.
- `hyp attribution check` holds it. Its allowed co-author is `--coauthor`, else the adapter's
  `human_coauthor`; with neither, a bot commit names no co-author.
- The `commit-msg` hook removes every `Co-authored-by` line from a bot's commit and adds back
  the human's, in a lane or not, so the harness's default never reaches a push.
- `hyp push` runs the check, with the governing adapter's policy, on every commit it would add
  (on HEAD, on no ref of origin), before any token is minted, and pushes nothing on a violation.
- Human-authored commits are not checked for co-authors.

## Consequences

- The rule holds for every project Hyperion pushes for, whether or not its CI runs the check.
- A bot commit with a co-author line other than the human's has to be amended before it can
  be pushed; an old branch pushed again is checked again.
- GitHub's squash merge keeps `Co-authored-by` lines but may drop other trailers, depending on
  the repository's squash message setting; keeping `Assisted-by` through a squash is separate.
