# 4. The board is read and written with a user's token, held by Hyperion

- Status: accepted
- Date: 2026-12-12

## Context

ADR 0003 moved every GitHub act an agent needs to a GitHub App, and left one open: an App
cannot reach a Project owned by a personal account, and the board is a Project. The board
phase needs an answer now, because `hyp board` has to authenticate to something. Moving the
work to an organization would let the App cover the board, but that is the owner's call per
project, and the board can be built and used without it.

## Decision

- **The board's token is a user's, and Hyperion holds it, not any lane.** `hyp board` reads
  it from `HYPERION_BOARD_TOKEN`; if that is unset, from the `board-token` file in the config
  directory (`~/.config/hyperion/`), which must not be readable by anyone else; and if there is
  no such file, from the output of `gh auth token`. The file comes before `gh` so a session
  with no variable set and no `gh` login (the host of ADR 0012) can reach the board, and a file
  that is there but unusable is an error, never a reason to fall through to a wider token.
  It is sent only to the GraphQL endpoint, as a bearer header, and is never printed, logged
  or put in an error. The endpoint is a constant in the binary: no environment variable
  can redirect the token.
- **It needs the `project` scope and nothing for the board itself:** a classic token with
  `project`, or a fine-grained one with read and write on Projects (organization boards).
  Turning a draft into an issue also creates an issue in the repository, which may need
  more than that (the repository scope on a classic token, or Issues write); this ADR does
  not claim otherwise, and the first live use settles it.
- **A lane's environment holds neither the variable nor a `gh` login** (ADR 0003). Lanes ask
  the foreman; they do not run `hyp board`.
- **The tracker is an interface** (`internal/board`), so an organization board reached by
  the App later changes only where the token comes from, not the commands.

## Consequences

- A leaked board token reaches the owner's Projects, and whatever else its scope allows, for
  as long as it lives. It is the one long-lived user credential Hyperion holds beside the App
  key; a classic `project`-only token keeps that to the boards.
- `gh auth token` makes the common case need no setup, but it returns the login's token with
  all the scopes that login has, which may be wider than the board needs. A dedicated
  `HYPERION_BOARD_TOKEN` is the narrow choice.
- Moving to an organization retires this ADR: the App token replaces the user's, and
  `board.Token` is the only function that changes.
