# 24. Operator intercepts, what each one does, and the `[lab]` conversation switch

- Status: accepted
- Date: 2026-12-20

## Context

M3 lets the operator talk to one session and act on a running lane without killing it: say
something to it, pause it, hand it back, end it, or stop the whole project. Each act changes
what the foreman does next, so each needs one fixed meaning before any is built, or the slices
that build them will disagree about the board and the journal. The owner ruled (R8,
2026-12-20) that the conversational front end is experimental: a `[lab]` switch, default off,
and with it off `/hyp` only routes. ADR 0016 set the rule for text that reaches a lane:
operator text has the standing of a steer, and text typed into a pane is fixed, never the
operator's. ADR 0023 added the same-failure Needs you and `hyp lane report`.

## Decision

1. **Who may run an intercept.** Only the operator, from a session on a host that holds the
   project's state, outside any lane's worktree. A lane never intercepts itself or another
   lane; the one command a lane runs is `hyp lane report`. No intercept needs a GitHub
   credential beyond what its board move needs, and none merges, approves or edits a
   pull request. Text an intercept carries (a note, a reason) is scanned with `commands.scan`,
   size-capped and one line in the journal, and is data to every reader but the lane it is
   addressed to.
2. **The six acts.** None adds a board status; Status stays the board's six.

   | Act | Journal entry | Status after | The foreman next |
   |---|---|---|---|
   | `hyp lane say <item> "<msg>"` | `say` (message) | unchanged | Wakes an idle lane once with fixed text, so it reads the note in its brief; a working lane reads it at its next turn. Shown once, kept in the journal. Not a failure, so it spends no wake budget. An operator-run lane is not woken; its session reads the brief itself. Refuses an item with no lane. |
   | `hyp lane hold <item>` | `hold` (reason, optional) | unchanged | No wake, reopen, nudge, escalation, deadline failure or move to In review for that lane. The slot stays taken, the session is left alone, `hyp status` shows it held. A merged pull request still closes the lane. Idempotent. |
   | `hyp lane release <item>` | `release` | unchanged | Normal ticks resume. Deadlines and the wake budget count from the release, so held time never fails a lane. Idempotent. Does not clear a halt. |
   | `hyp lane stop <item> [--to Ready\|Inbox]` | `stop` (to, previous status) | Ready (default) or Inbox, Lane cleared | Closes the pane, frees the slot, keeps the branch, worktree and any open pull request. Closing that pull request, and clearing the leftovers (`hyp lane done`, `hyp lane sweep`), stay the operator's; a later claim of the item refuses to overwrite a kept branch and names it. |
   | `hyp lane override <item> --reason "<text>"` | `override` (reason, gate, head SHA) | back to `previous_status` (In progress), lane intact | Wakes the lane once, with the reason as an operator note; the wake budget for that kind starts over. Refuses without a reason, and for any gate not listed in point 3, changing nothing. `hyp stats` counts overrides. |
   | `hyp foreman halt [--reason]` | `foreman_halt` (reason), and `foreman_resume` at the clear | unchanged for every lane | Claims nothing and acts on no lane, as if every lane were held, until `hyp foreman resume` (which also clears a pause). Lanes' sessions are never killed. `hyp status` and `hyp brief` show it. A merged pull request still closes its lane. Release does not clear it. |

3. **What `override` may lift, and what it never lifts.** The list is closed: a gate not named
   here cannot be lifted. It may lift the same-failure Needs you (ADR 0023, point 6) and the
   Needs you a lane's own `hyp lane report` made. It never lifts the owner's approval of a
   pull request, a human gate (`gates.human` labels and the tier L gate), CI (red, never
   started or past its deadline), or the verdict at the head (`hyp push` still needs `pass` at
   the pushed head). Nor does it merge, approve or arm auto-merge.
4. **The `[lab]` switch.** The adapter gets a table `[lab]` with `conversation`, a boolean,
   default `false`. It decides only what the `/hyp` skill offers; the commands above exist
   either way, for an operator who types them. With it off, `/hyp` is a router: it names the
   one existing skill or `hyp` command that fits a request (`/hyp-goal`, `/hyp-plan`,
   `/hyp-advance`, `/hyp-brief`, the foreman) and offers no intercept. With it on, it also
   offers the six acts, each shown as the command it will run before it runs. Board changes
   still go through one yes on a diff. The key is read from the adapter at the project's main
   checkout, never a lane's worktree, and is not a host overlay key. Mention mode is M4.

## Consequences

- The journal vocabulary (ADR 0005) gains `say`, `hold`, `release`, `stop`, `override`,
  `foreman_halt` and `foreman_resume`. Each build slice changes `docs/adapter.md` in its own
  pull request, and the lane brief and `docs/lane-contract.md` for `say`.
- A lane held or halted for long keeps its slot and its pull request; there is no timeout.
  That is deliberate: the operator, not a clock, decides.
- `stop` to Ready can name a branch the next claim refuses until the operator clears it. The
  build slice must show that in `hyp next` so the item is not silently passed over.
- `override` is the only lift of a Needs you; its reason and head SHA make every use readable
  at the weekly retro, and the owner's approval of the pull request remains the backstop (R5).
- The switch can later be removed or defaulted on by superseding this record.
