# 27. A terminal UI over the state directory

- Status: accepted
- Date: 2026-12-20

## Context

The plan chose "Board (web, mobile), Rex panes, `hyp status`" for the UI and refused a custom
TUI, because a TUI becomes the thing to maintain. Since then the operator's day has settled
into one loop: see what needs them, look at a lane, act. That takes `hyp brief`, `hyp status`,
the board in a browser and a Rex pane per lane, four places with four ideas of "now". The
state they all read is already local: the journal and lane records (ADR 0005) and, since the
foreman began writing it each tick, `snapshot.json` (the board's items and the foreman's open
pull requests, with the time it was taken). A UI that only reads those, and only acts through
`hyp` commands, is thin enough that the old objection mostly goes away; the part of it that
stays is dependency weight and a second place for rules to drift, so this record fixes both.
It reverses the plan's "no custom TUI" and nothing else in that row.

## Decision

### Rules

1. **It keeps no state.** `hyp ui` holds nothing between runs: no cache, no config of its own
   beyond display choices (such as a collapsed group) that it may keep in a file under the
   host's config directory, which no decision reads. Kill it at any moment and nothing is lost.
2. **It reads only the state directory.** The journal, the lane records, the heartbeats, the
   usage and pace ledgers and `snapshot.json`. It makes no GitHub call, mints no token, and
   imports neither the board client nor the App (a dependency test keeps those packages out,
   as for `hyp hook` in ADR 0005 and the second opinion in ADR 0010). A GitHub fact it shows
   (an item's status, a pull request's checks) is the snapshot's, and it shows the snapshot's
   age beside it; a snapshot older than the foreman's stale limit is drawn as stale, not as
   current. With no foreman running it still works, and says so.
3. **It acts only through `hyp` commands.** Every key, click or palette entry that changes
   something runs one named command (`hyp lane say`, `hold`, `release`, `stop`, `override`,
   `hyp foreman halt`, `hyp board apply`, and the like), shows the exact command line first and
   runs it on a yes, as a subprocess. The command's own checks, journal entry and refusal are the
   whole of the act; the UI has no second path to a board move, a push or a merge, and it never
   merges, approves or arms auto-merge, which stay the owner's. Anything an intercept may
   not do (ADR 0024) the UI cannot do either. Text the operator types into it follows ADR 0016
   and ADR 0024: it reaches a lane only through `hyp lane say`.
4. **Its alarms are the checks Needs you uses.** An alarm is drawn from the code that decides
   Needs you and `hyp brief`'s "what needs you" (ADR 0023's same-failure rule, a lane's own
   `hyp lane report`, CI red or never started, a halted foreman), through one shared function
   that both call. The UI adds no alarm of its own and shows none the brief would not; a check
   that is added is added once, for both. A test compares the two on the same fixture state.
5. **It is optional.** Every act and every view has a `hyp` command that works without it
   (`hyp brief`, `hyp status`, the lane commands). The foreman, the lanes and the board never
   depend on it running. The terminal is the only requirement: no browser, server, socket or
   port.
6. **It runs on the operator's side.** Outside any lane's worktree, like an intercept
   (ADR 0024, point 1). A lane never starts it; it opens no file under a worktree except to
   display the lane's own diff, read-only.

### The first UI dependency

The UI is built on **Bubbletea** (the model-update-view loop), with **Lip Gloss** for layout
and style and **bubblezone** for mouse regions. They are the first dependencies the module takes
for a user interface; the module's only other is the TOML reader. They sit in one package,
`internal/ui`, which nothing else imports, and `cmd/gh-hyperion` reaches it through the single
`hyp ui` command, so a build of the rest of the binary, and every hook, carries none of their
types. Versions are pinned in `go.mod` and updated only by the owner's merge of a dependency PR. A
change of toolkit later replaces `internal/ui` and nothing else; this record decides the
rules above, which hold whatever draws them.

### Layout

Mouse-friendly and minimal: every control a click can reach is also a key, and the whole UI
is usable with no mouse at all, over ssh and inside a Rex pane.

- **Rail.** A narrow column on the left of the project's places: Now (what needs the operator),
  Activity, Board, and one entry per lane in flight with a mark for its state (working, idle,
  held, parked, Needs you). Alarms (rule 4) show on their entry. It is the only navigation.
- **Activity list, grouped.** The main view's default. Journal entries and snapshot changes,
  newest first, grouped by item and then by lane, each group collapsed to its last line and its
  state, expanded on a click or Enter. Groups with an alarm sort first.
- **Board view.** The snapshot's items in the board's six statuses as columns, with the lane,
  tier and age on each card. Read-only: a card's acts are the item view's.
- **Item view.** One item: its brief, its journal, its pull request and checks as the snapshot
  last saw them (with `Seen`), its verdict and gates, and the acts that apply to its state as
  buttons, each opening the command line before it runs (rule 3).
- **Context sidebar.** On the right, for whatever is selected: the item's fields, its lane's
  record, heartbeat, wake budget and deadline, the pool's pace and usage, and the same-failure
  count. It changes with the selection and holds no controls of its own.
- **Command palette.** One key opens a fuzzy list of every command the UI may run, the
  current selection filling its arguments. It is the way to the long tail without a button,
  and it lists the exact `hyp` line it will run.

The first slice is the rail, the activity list and `Now`; the board view, the item view, the
sidebar and the palette follow, each its own item.

### What waits on a spike

Each is a question the UI cannot settle on paper, and none blocks the first slice. Until its spike
is answered the UI does not do it, and this record is superseded or extended when it is.

- **Mouse in Rex.** Whether mouse events reach the UI when it runs inside a Rex pane, and
  whether a click is told from a pane-focus click. Until answered, the UI is keyboard-complete
  and the mouse is an extra that may be absent.
- **Headless lane streams.** Showing a lane's live output needs a stream the harness gives
  without a pane: a driver's (ADR 0025) headless mode, or the transcript read as it grows.
  Until a spike shows one that holds no credential and never writes to the lane, the UI
  shows the journal and the heartbeat, not the output.
- **The conductor in the UI.** Whether a conversational front end (the `[lab]` conversation of
  ADR 0024) belongs inside the UI or stays in the operator's own session. Until decided,
  there is no free-text box that talks to a model; the only text the UI sends is an
  intercept's note, through `hyp lane say`.

## Consequences

- The plan's Shape row for UI changes: Board, Rex panes and `hyp status` stay, and `hyp ui`
  joins them as the one terminal view, pointing here. The risk the plan named, a TUI to
  maintain, is held down by rules 1 to 5: the UI has no logic of its own to get wrong, and
  the checks it draws are shared.
- The snapshot's shape (`SnapshotVersion`) becomes a contract with a reader. A change to it is
  made with the UI's reader in the same PR, and a reader refuses a version it does not know.
- What the UI shows is only as fresh as the foreman's last tick. That is on screen, by rule 2,
  and a faster view is a reason to change the tick, not to add a GitHub call to the UI.
- Three dependencies enter `go.mod` and with them their own transitive ones. `scripts/scrub.sh`
  and CI stay as they are; no secret or network reaches the UI's tests, which run against
  fixture state directories.
- A UI that can run any `hyp` command is as powerful as the operator's shell. It adds no
  authority, since each command refuses what the operator's shell would refuse, and the
  confirmation step (rule 3) is for mistakes, not for a defence.
