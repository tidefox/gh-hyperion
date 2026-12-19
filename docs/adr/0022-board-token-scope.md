# 22. A user-owned board with private repositories needs project and repo

- Status: accepted
- Date: 2026-12-19

## Context

ADR 0004 gave the board a user's token and said it "needs the `project` scope and nothing for
the board itself". It left one thing open: turning a draft into an issue also creates an issue
in a repository, "which may need more than that", and "the first live use settles it".

The first live board test settled it. With a classic token holding only `project`,
`hyp board convert --repo owner/private-repo` fails with `Could not resolve to a Repository`:
the token cannot see the repository. Adding `repo` made it work. A user-owned Project cannot
be reached by the App (ADR 0003), so there is no App route for the Project half; the board
token has to carry the repository half as well. On a classic token that is the `repo` scope,
which reaches every private repository of the account, not only the ones the board uses.

The owner ruled on 2026-12-19 (R3): keep a classic token with `project` and `repo` for a
user-owned board, and move to an organization later only if needed.

## Decision

1. **A user-owned board with a private repository needs a classic token with `project` and
   `repo`.** `hyp board convert` and the `hyp claim` that turns a draft into an issue create an
   issue as the board's user, and the repository must be visible to that token. With `project`
   alone they fail with `Could not resolve to a Repository`. A user-owned board whose
   repositories are all public needs `project` only, as ADR 0004 says.
2. **The token stays where ADR 0004 put it.** It is read from `HYPERION_BOARD_TOKEN`, else the
   `board-token` file in the config directory (`~/.config/hyperion/`, mode 0600), else
   `gh auth token`. Where it is held, who may read it and that it is never printed or put in
   an error are unchanged. This decision changes the scope the token needs and nothing else.
3. **The organization route is the later option.** On an organization-owned Project the App
   can hold the Project permission, so the board token goes away and the App's token, scoped to
   the repositories it is installed on, replaces it. That removes the account-wide reach below.
   It is the owner's call per project and is taken only if the reach of `repo` becomes a
   problem; nothing is built for it now.
4. **This supersedes ADR 0004 on the token's scope only.** The sentence that the board needs
   `project` and nothing more, and the open question about the repository scope, are replaced
   by point 1. ADR 0004 is otherwise unchanged (the lookup order, the endpoint constant, lanes
   holding no board credential, the tracker interface) and its text is not edited.

## Consequences

- A leaked board token now reaches every private repository of the account, with write access,
  for as long as it lives, and not only the owner's Projects. This is the cost of the ruling.
  It is the one long-lived user credential beside the App key and, since ADR 0021, the Claude
  token, and it is the widest of the three. A lane never holds it (ADR 0003): the existing
  deny rule on `~/.config/hyperion/**` and the credential variables taken from a lane's
  environment stay as they are.
- `gh auth token` is still the widest choice, since it returns whatever the login holds. A
  dedicated `HYPERION_BOARD_TOKEN` or `board-token` file with exactly `project` and `repo` is
  the narrow one.
- `hyp doctor` checks for `project` only. Checking for `repo` is not done here: whether to
  warn on its absence depends on whether the project has private repositories, and doctor
  would have to know that. A follow-up slice can decide it; until then the failure shows at the
  first convert, with the message above.
- `docs/adapter.md` says which scopes apply where it describes the board token and
  `hyp board convert`, in the same pull request as this record.
