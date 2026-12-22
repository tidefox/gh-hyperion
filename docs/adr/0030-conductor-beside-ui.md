# 30. The conductor runs beside the terminal UI

- Status: superseded by 0031
- Date: 2026-12-22

## Context

ADR 0027 left open whether a conversational front end belongs inside `hyp ui` or stays in the
operator's own session, and until then let the UI send no text but an intercept's note.

## Decision

This settles that question and extends ADR 0027, whose other rules hold.

- **It stays outside the UI.** The conductor is the operator's own Claude Code, running `/hyp`
  in a Rex pane beside the UI. The UI has no chat box and reads none of its answers.
- **The UI opens it and hands it context.** It may split or focus that one pane and type a
  line naming the selected item into it. These are `rex` commands, not `hyp` commands, and
  take no confirmation.
- **It never submits.** The UI sends no key press and no newline to the pane, and types
  nothing into a pane it has just opened or one that shows a dialog. The operator reads the
  line and decides.
- **Outside Rex there is no conductor.** The action says so and runs nothing.

## Consequences

- An item's title, which may be someone else's words, reaches the conductor's input box. It is
  cut to one line without control characters and acts only if the operator submits it.
- Dialogs are recognised by their wording, so a new or unknown one can be typed into.
