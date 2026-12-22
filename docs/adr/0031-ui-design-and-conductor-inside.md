# 31. The terminal UI's design, with the conductor inside it

- Status: accepted
- Date: 2026-12-22

## Context

`hyp ui` was built one view at a time from ADR 0027's layout. The result shows the right data
as plain text on mostly empty screens. The owner has made the UI a main selling point and
chosen a design from full drawings of it. That design puts the conductor (the operator's own
conversation) in the same window as the lanes, which ADR 0030 ruled out.

## Decision

1. **`docs/ui-design.md` is the design.** It replaces the Layout section of ADR 0027 and rules
   where the two differ. A pull request that changes what a view shows, a colour's meaning or a
   key changes that file too, and shows the screen before and after.
2. **The conductor opens inside the UI**, as the first row of the lane list. This supersedes
   ADR 0030. It is the operator's own Claude Code on the operator's own login, run by the UI as
   a subprocess in the project's main checkout, one turn at a time, and its stream is drawn
   like a lane's. It needs no Rex. It is not a new harness: Hyperion adds no agent loop, tools
   or prompt format of its own.
3. **The full harness is one key away.** `o` opens the same session in the harness's own
   interface, beside the UI in a Rex pane or in place of it in any other terminal, for what the
   UI does not draw. There the harness's own permission prompts apply, as in any session the
   operator starts. The UI sends nothing to that session until it is closed.
4. **The conductor proposes and the UI applies.** Inside the UI its tools are limited to reading and to
   `hyp` commands that write nothing, such as `hyp board apply` without `--yes`. A proposal is
   drawn as a card with the exact command. The UI runs that command itself, only on the
   operator's yes to that card. A changed proposal is a new card and needs a new yes.
5. **Free text needs the switch.** The conductor and the box that sends a lane a note
   (`hyp lane say`) appear only with `[lab] conversation = true` (ADR 0024). Without it the UI
   has no text box except a written answer to a question a lane asked.
6. **It has no colours of its own by default.** The UI derives its shades from the terminal's
   reported background, foreground and ANSI colours. One named theme, Tidefox Blue, is built in.

ADR 0027's six rules hold. Its rule 2 gains one exception: the UI also reads the output of the
conductor it started.

## Consequences

- The UI starts a model for the first time, so it can spend quota. It does so only when the
  operator sends a message, and shows the conversation's cost.
- Board, issue and pull request text reaches the conductor as data. The tool limit and the yes
  on each card, not the prompt, are what stop such text from acting.
- ADR 0030's Rex pane conductor stays until the one inside the UI works. Its pane code then
  serves `o`; typing a line into the pane is removed.
- A coordinator, a model the foreman asks about a problem that spans lanes, is not decided here.
