# 32. A project may name commands its headless lanes may run

- Status: accepted
- Date: 2026-12-22

## Context

A headless lane runs under `claude -p`, where nobody can approve a command, so a command with
no allow rule is refused. The rules Hyperion writes cover git, `hyp lane report`, and the
adapter's `commands.verify` and `commands.pre_pr` as they are written. A lane could therefore
not test one package: it found its mistakes only in the full verify, which costs another long
run. Which focused checks exist is the project's knowledge, not Hyperion's.

## Decision

`commands.lane_allow` is an optional list of command prefixes, empty by default. Each gives a
headless lane an allow rule for the command as written and with more arguments.

**What it may widen:** the `permissions.allow` list of a headless lane's turns, and nothing
else. With the key absent that list is unchanged.

**What it cannot:**

- lift a deny rule: every one stays in the lane's settings, and a deny wins over an allow;
- change a pane lane, or an operator-run one;
- be set by the lane: it is read from the adapter at the project's main checkout, never the
  worktree (ADR 0005), and it is not a host overlay key (ADR 0019).

**What an entry may not be.** A rule matches the start of a command and allows what follows.
So a single word is refused: `go` or `make` would allow that program with any arguments, and
`sh` or `python` any program at all. A project states at least which part of a program it
means. Empty, repeated and multi-line entries are refused, and so are shell operators,
redirects, substitutions, wildcards, parentheses and backslashes, even quoted, and `{root}`.
An entry is then the plain words of one command, which a reviewer reads as it will match.

## Consequences

- The check is on form, not on what a program does. `sh -c` or `npm exec` is two words and
  allows everything, a denied act behind it included, as `commands.verify` already runs
  whatever it names. The list is policy, reviewed like the rest of the adapter; the barriers
  that hold are still those of ADR 0003: no GitHub credential in a lane, and Hyperion pushes.
- `go test` and its like run code the lane wrote. The lane can already do that through
  `commands.verify`; this lets it happen more often and with arguments the lane chooses.
- A command that needs quoted shell syntax in its prefix cannot be listed. List a shorter
  prefix, or put it in a script the project keeps.
